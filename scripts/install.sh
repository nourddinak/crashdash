#!/usr/bin/env bash
# CrashDash installer — one command on a fresh Ubuntu/Debian VPS:
#
#   curl -fsSL https://github.com/nourddinak/crashdash/releases/latest/download/install.sh | sudo bash -s -- --domain crash.example.com
#
# It downloads the prebuilt CrashDash binary from the latest GitHub release (checksum-verified;
# nothing is compiled on your server), installs a hardened systemd service, Caddy with automatic
# HTTPS for your domain, one-click updates from the dashboard, the `crashdash` admin command,
# and asks you to create the owner account. Re-running it is safe: data and settings are kept.
#
# Options:
#   --domain NAME     domain pointing at this server (required unless --no-caddy)
#   --email ADDRESS   email for Let's Encrypt expiry notices (optional)
#   --no-caddy        don't install/configure Caddy (you run your own reverse proxy)
#   --port N          local port for CrashDash (default: a random free port, only reachable from this machine)
#   --version TAG     install this release, e.g. v1.0.12 (default: the latest release)
#   --repo OWNER/NAME GitHub repository to download releases from (default below, or CRASHDASH_REPO)
#   --binary FILE     install this crashdash binary instead of downloading one
#   --no-admin        don't ask to create the owner account now
#   --no-firewall     don't open ports 80/443 in ufw
#   --uninstall       remove CrashDash (keeps data in /var/lib/crashdash and /etc/crashdash)
#   --purge           with --uninstall: also delete all data, settings and the system user
#   -h, --help        show this help
#
# The whole script is wrapped in main() so a partial download never runs half a script.

set -Eeuo pipefail

DEFAULT_REPO="nourddinak/crashdash"

APP_USER="crashdash"
APP_DIR="/opt/crashdash"
BIN="$APP_DIR/crashdash"
DATA_DIR="/var/lib/crashdash"
UPDATE_DIR="$DATA_DIR/update"
CONF_DIR="/etc/crashdash"
ENV_FILE="$CONF_DIR/crashdash.env"
SERVICE_FILE="/etc/systemd/system/crashdash.service"
UPDATE_SERVICE="/etc/systemd/system/crashdash-update.service"
UPDATE_PATH="/etc/systemd/system/crashdash-update.path"
HELPER="/usr/local/bin/crashdash"
CADDY_SITE="/etc/caddy/crashdash.caddy"
CADDYFILE="/etc/caddy/Caddyfile"

DOMAIN=""
EMAIL=""
USE_CADDY=1
PORT=""
REPO="${CRASHDASH_REPO:-$DEFAULT_REPO}"
VERSION="latest"
BINARY=""
ASK_ADMIN=1
FIREWALL=1
UNINSTALL=0
PURGE=0

# ---- output helpers -----------------------------------------------------------
if [ -t 1 ]; then
  B=$'\e[1m'; DIM=$'\e[2m'; RED=$'\e[31m'; GRN=$'\e[32m'; YLW=$'\e[33m'; BLU=$'\e[34m'; MAG=$'\e[35m'; RST=$'\e[0m'
else
  B=""; DIM=""; RED=""; GRN=""; YLW=""; BLU=""; MAG=""; RST=""
fi
step() { printf '\n%s==>%s %s%s%s\n' "$MAG" "$RST" "$B" "$*" "$RST"; }
ok()   { printf '  %s✓%s %s\n' "$GRN" "$RST" "$*"; }
info() { printf '  %s•%s %s\n' "$BLU" "$RST" "$*"; }
warn() { printf '  %s!%s %s\n' "$YLW" "$RST" "$*" >&2; }
die()  { printf '\n%s✗ %s%s\n' "$RED" "$*" "$RST" >&2; exit 1; }
trap 'die "Install failed on line $LINENO. Fix the problem above and run the same command again (it is safe to re-run)."' ERR

have() { command -v "$1" >/dev/null 2>&1; }
has_tty() { [ -r /dev/tty ] && [ -w /dev/tty ] && (exec </dev/tty) 2>/dev/null; }
# Read from the terminal even when the script itself arrives on stdin (curl | bash).
ask() { local prompt="$1" var; printf '%s' "$prompt" >/dev/tty; IFS= read -r var </dev/tty || true; printf '%s' "$var"; }

usage() { sed -n '2,26p' "${BASH_SOURCE[0]:-/dev/null}" 2>/dev/null | sed 's/^# \{0,1\}//' || true; }

parse_args() {
  while [ $# -gt 0 ]; do
    case "$1" in
      --domain) DOMAIN="${2:-}"; shift 2 ;;
      --email) EMAIL="${2:-}"; shift 2 ;;
      --no-caddy) USE_CADDY=0; shift ;;
      --port) PORT="${2:-}"; shift 2 ;;
      --version) VERSION="${2:-}"; shift 2 ;;
      --repo) REPO="${2:-}"; shift 2 ;;
      --binary) BINARY="${2:-}"; shift 2 ;;
      --no-admin) ASK_ADMIN=0; shift ;;
      --no-firewall) FIREWALL=0; shift ;;
      --uninstall) UNINSTALL=1; shift ;;
      --purge) PURGE=1; shift ;;
      -h|--help) usage; echo "See README.md for details."; exit 0 ;;
      *) die "Unknown option: $1 (see --help)" ;;
    esac
  done
  if [ -n "$PORT" ]; then [[ "$PORT" =~ ^[0-9]+$ ]] && [ "$PORT" -ge 1 ] && [ "$PORT" -le 65535 ] || die "--port must be a number between 1 and 65535"; fi
  DOMAIN="${DOMAIN#http://}"; DOMAIN="${DOMAIN#https://}"; DOMAIN="${DOMAIN%%/*}"
  if [ -n "$DOMAIN" ] && ! [[ "$DOMAIN" =~ ^[A-Za-z0-9.-]+\.[A-Za-z]{2,}$ ]]; then die "Invalid domain: $DOMAIN"; fi
  REPO="${REPO#https://github.com/}"; REPO="${REPO%.git}"; REPO="${REPO%/}"
  [[ "$REPO" =~ ^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$ ]] || die "--repo must look like owner/name"
  [ "$VERSION" = latest ] || [[ "$VERSION" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "--version must look like v1.0.12"
  if [ -n "$BINARY" ]; then [ -f "$BINARY" ] || die "--binary $BINARY: file not found"; fi
}

preflight() {
  [ "$(id -u)" -eq 0 ] || die "Run as root (use sudo)."
  have systemctl || die "systemd is required."
  have apt-get || die "This installer supports Ubuntu/Debian (apt). On other systems follow the manual steps in README.md."
  case "$(uname -m)" in
    x86_64|amd64) ARCH=amd64 ;;
    aarch64|arm64) ARCH=arm64 ;;
    *) die "Unsupported CPU architecture: $(uname -m) (releases are built for amd64 and arm64)" ;;
  esac
}

# ---- uninstall ----------------------------------------------------------------
uninstall() {
  step "Removing CrashDash"
  systemctl disable --now crashdash-update.path 2>/dev/null || true
  systemctl disable --now crashdash 2>/dev/null || true
  rm -f "$SERVICE_FILE" "$UPDATE_SERVICE" "$UPDATE_PATH"; systemctl daemon-reload
  systemctl reset-failed 'crashdash*' 2>/dev/null || true
  rm -f "$HELPER"
  rm -rf "$APP_DIR"
  if [ -f "$CADDY_SITE" ]; then
    rm -f "$CADDY_SITE"
    if [ -f "$CADDYFILE" ]; then sed -i '\#^import /etc/caddy/crashdash.caddy$#d' "$CADDYFILE"; fi
    systemctl reload caddy 2>/dev/null || true
    ok "Removed the Caddy site (Caddy itself is left installed)"
  fi
  if [ "$PURGE" -eq 1 ]; then
    rm -rf "$DATA_DIR" "$CONF_DIR"
    userdel "$APP_USER" 2>/dev/null || true
    ok "Deleted all data, settings and the $APP_USER user"
  else
    info "Kept your data in $DATA_DIR and settings in $CONF_DIR (add --purge to delete them)"
  fi
  ok "CrashDash removed"
}

# ---- install steps ------------------------------------------------------------
ask_domain() {
  if [ "$USE_CADDY" -eq 1 ] && [ -z "$DOMAIN" ]; then
    if [ -f "$ENV_FILE" ] && grep -q '^PUBLIC_URL=https://' "$ENV_FILE"; then
      DOMAIN="$(sed -n 's#^PUBLIC_URL=https://##p' "$ENV_FILE" | head -n1)"
      info "Using existing domain $DOMAIN"
    elif has_tty; then
      printf '\n%sWhich domain should CrashDash use?%s %s(its DNS A/AAAA record must point to this server)%s\n' "$B" "$RST" "$DIM" "$RST" >/dev/tty
      DOMAIN="$(ask '  Domain, e.g. crash.example.com: ')"
      DOMAIN="${DOMAIN#https://}"; DOMAIN="${DOMAIN%%/*}"
    fi
    [ -n "$DOMAIN" ] || die "A domain is required: add --domain crash.example.com (or --no-caddy to use your own proxy)."
  fi
}

install_packages() {
  step "Installing system packages"
  export DEBIAN_FRONTEND=noninteractive
  local need=()
  for p in curl ca-certificates openssl tar; do dpkg -s "$p" >/dev/null 2>&1 || need+=("$p"); done
  if [ "$USE_CADDY" -eq 1 ] && ! have caddy; then need+=(gnupg debian-keyring debian-archive-keyring apt-transport-https); fi
  if [ "${#need[@]}" -gt 0 ]; then
    apt-get update -qq
    apt-get install -y -qq "${need[@]}" >/dev/null 2>&1 || apt-get install -y -qq curl ca-certificates openssl tar gnupg >/dev/null
  fi
  ok "Base packages ready (no compilers or runtimes needed)"
}

install_caddy() {
  [ "$USE_CADDY" -eq 1 ] || return 0
  step "Setting up Caddy (automatic HTTPS)"
  if ! have caddy; then
    info "Installing Caddy (official apt repository)"
    curl -fsSL 'https://dl.cloudsmith.io/public/caddy/stable/gpg.key' | gpg --dearmor --yes -o /usr/share/keyrings/caddy-stable-archive-keyring.gpg
    curl -fsSL 'https://dl.cloudsmith.io/public/caddy/stable/debian.deb.txt' >/etc/apt/sources.list.d/caddy-stable.list
    apt-get update -qq
    apt-get install -y -qq caddy >/dev/null
  fi
  ok "Caddy $(caddy version 2>/dev/null | awk '{print $1}')"
}

create_user_and_dirs() {
  step "Creating service user and folders"
  if ! id "$APP_USER" >/dev/null 2>&1; then
    useradd --system --home-dir "$DATA_DIR" --shell /usr/sbin/nologin "$APP_USER"
  fi
  install -d -m 0700 -o "$APP_USER" -g "$APP_USER" "$DATA_DIR" "$DATA_DIR/backups"
  install -d -m 0700 -o "$APP_USER" -g "$APP_USER" "$UPDATE_DIR"
  install -d -m 0750 -o root -g "$APP_USER" "$CONF_DIR"
  install -d -m 0755 -o root -g root "$APP_DIR"
  # Leftovers from the old Node.js version (CrashDash is a single binary now).
  find "$APP_DIR" -mindepth 1 -maxdepth 1 ! -name 'crashdash' ! -name 'crashdash.prev' ! -name '.env.example' -exec rm -rf {} + 2>/dev/null || true
  ok "User $APP_USER, data in $DATA_DIR, settings in $CONF_DIR"
}

install_binary() {
  step "Getting CrashDash"
  local tmp; tmp="$(mktemp -d)"
  if [ -n "$BINARY" ]; then
    install -m 0755 "$BINARY" "$tmp/crashdash"
  else
    local base asset="crashdash_linux_${ARCH}.tar.gz"
    if [ "$VERSION" = latest ]; then base="https://github.com/$REPO/releases/latest/download"
    else base="https://github.com/$REPO/releases/download/$VERSION"; fi
    info "Downloading $asset ($VERSION) from github.com/$REPO"
    curl -fsSL --retry 3 -o "$tmp/$asset" "$base/$asset" \
      || die "Could not download $base/$asset. Has a release been published yet? (GitHub → Actions → Release)"
    curl -fsSL --retry 3 -o "$tmp/checksums.txt" "$base/checksums.txt" || die "Could not download checksums.txt"
    (cd "$tmp" && grep -E "^[0-9a-f]{64} [ *]$asset$" checksums.txt | sha256sum -c --status) || die "Checksum mismatch for $asset — download corrupted or tampered with."
    ok "Checksum verified"
    tar -C "$tmp" -xzf "$tmp/$asset" ./crashdash ./.env.example 2>/dev/null || tar -C "$tmp" -xzf "$tmp/$asset"
    [ -f "$tmp/.env.example" ] && install -m 0644 "$tmp/.env.example" "$APP_DIR/.env.example"
  fi
  chmod 0755 "$tmp/crashdash" 2>/dev/null || die "The release has no crashdash binary."
  local v; v="$("$tmp/crashdash" version 2>/dev/null)" || die "The downloaded binary does not run on this machine."
  if [ -f "$BIN" ] && ! cmp -s "$BIN" "$tmp/crashdash"; then cp -p "$BIN" "$BIN.prev"; fi
  install -m 0755 -o root -g root "$tmp/crashdash" "$BIN.new" && mv -f "$BIN.new" "$BIN"
  rm -rf "$tmp"
  INSTALLED_VERSION="$v"
  ok "CrashDash $v installed in $BIN"
}

# True when something is already listening on 127.0.0.1/0.0.0.0/:: at that TCP port.
port_in_use() {
  local p="$1"
  if have ss; then
    ss -Hltn "sport = :$p" 2>/dev/null | grep -q .
  else
    (exec 3<>"/dev/tcp/127.0.0.1/$p") 2>/dev/null
  fi
}

port_owner() { have ss && ss -Hltnp "sport = :$1" 2>/dev/null | grep -o 'users:(("[^"]*"' | head -n1 | cut -d'"' -f2; }

# Picks the port: --port if given (must be free), else the one already in the settings if it is
# still free, else a random free port between 20000 and 39999.
choose_port() {
  # Our own service may hold the old port; stop it so it doesn't count as "taken".
  systemctl stop crashdash >/dev/null 2>&1 || true
  local current="" p i
  [ -f "$ENV_FILE" ] && current="$(sed -n 's/^PORT=//p' "$ENV_FILE" | head -n1)"
  if [ -n "$PORT" ]; then
    if port_in_use "$PORT"; then
      die "Port $PORT is already used by another program ($(port_owner "$PORT" || echo unknown)). Pick another with --port, or leave --port out to get a free one automatically."
    fi
    return 0
  fi
  if [ -n "$current" ] && ! port_in_use "$current"; then PORT="$current"; return 0; fi
  for i in $(seq 1 100); do
    p=$(( 20000 + (RANDOM * 32768 + RANDOM) % 20000 ))
    if ! port_in_use "$p"; then
      [ -n "$current" ] && info "Port $current is taken by another program ($(port_owner "$current" || echo unknown)) — moving CrashDash to $p"
      PORT="$p"; return 0
    fi
  done
  die "Could not find a free port. Pass one with --port N."
}

# set_env KEY VALUE — update or append a line in the env file.
set_env() {
  if grep -q "^$1=" "$ENV_FILE"; then sed -i "s#^$1=.*#$1=$2#" "$ENV_FILE"; else printf '%s=%s\n' "$1" "$2" >>"$ENV_FILE"; fi
}

write_env() {
  step "Writing settings"
  local url
  choose_port
  if [ -n "$DOMAIN" ]; then url="https://$DOMAIN"; else url="http://127.0.0.1:$PORT"; fi
  if [ ! -f "$ENV_FILE" ]; then
    # (umask only inside this subshell: files written later, like Caddy's site file, must stay world-readable)
    (umask 027; cat >"$ENV_FILE") <<EOF
# CrashDash settings. Edit with: sudo crashdash config   (then: sudo crashdash restart)
# Every option is documented in $APP_DIR/.env.example
PUBLIC_URL=$url
HOST=127.0.0.1
PORT=$PORT
DATA_DIR=$DATA_DIR
BACKUP_DIR=$DATA_DIR/backups
# Encrypts 2FA secrets. Keep a copy somewhere safe (with your backups). Never change it.
ENCRYPTION_KEY=$(openssl rand -base64 32)
TRUST_PROXY=loopback
COOKIE_SECURE=true
RETENTION_DAYS=90
BACKUP_KEEP=14
BACKUP_HOUR=3
LOG_LEVEL=info
# Updates: the dashboard checks this GitHub repository for new releases and installs them on request.
UPDATE_REPO=$REPO
UPDATE_CHECK=true
UPDATER=systemd
EOF
    chown root:"$APP_USER" "$ENV_FILE"; chmod 0640 "$ENV_FILE"
    ok "Created $ENV_FILE (new encryption key generated)"
  else
    # Keep the existing file (and its encryption key); only update the address, port and updater.
    if [ -n "$DOMAIN" ]; then set_env PUBLIC_URL "$url"; fi
    set_env PORT "$PORT"
    set_env UPDATE_REPO "$REPO"
    set_env UPDATER systemd
    grep -q '^UPDATE_CHECK=' "$ENV_FILE" || set_env UPDATE_CHECK true
    ok "Kept existing settings in $ENV_FILE"
  fi
  PORT="$(sed -n 's/^PORT=//p' "$ENV_FILE" | head -n1)"
  ok "CrashDash will listen on 127.0.0.1:$PORT"
}

write_services() {
  step "Installing the systemd services"
  cat >"$SERVICE_FILE" <<EOF
[Unit]
Description=CrashDash crash dashboard
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=$APP_USER
Group=$APP_USER
WorkingDirectory=$DATA_DIR
EnvironmentFile=$ENV_FILE
ExecStart=$BIN --env $ENV_FILE serve
Restart=always
RestartSec=3

# Hardening
NoNewPrivileges=true
PrivateTmp=true
PrivateDevices=true
ProtectSystem=strict
ProtectHome=true
ReadWritePaths=$DATA_DIR
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectControlGroups=true
RestrictSUIDSGID=true
LockPersonality=true
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX
CapabilityBoundingSet=
UMask=0077

[Install]
WantedBy=multi-user.target
EOF
  # One-click updates: the dashboard drops the wanted version into $UPDATE_DIR/request;
  # this watcher runs the updater (as root) which only installs a newer, checksum-verified release.
  cat >"$UPDATE_PATH" <<EOF
[Unit]
Description=Watch for CrashDash update requests from the dashboard

[Path]
PathExists=$UPDATE_DIR/request
Unit=crashdash-update.service

[Install]
WantedBy=multi-user.target
EOF
  cat >"$UPDATE_SERVICE" <<EOF
[Unit]
Description=Update CrashDash to a newer release
After=network-online.target

[Service]
Type=oneshot
ExecStart=$HELPER update --from-request
TimeoutStartSec=15min
EOF
  systemctl daemon-reload
  systemctl enable --quiet crashdash
  systemctl enable --quiet --now crashdash-update.path
  systemctl restart crashdash
  local i
  for i in $(seq 1 30); do
    if curl -fsS "http://127.0.0.1:$PORT/healthz" >/dev/null 2>&1; then ok "CrashDash is running on 127.0.0.1:$PORT"; return 0; fi
    sleep 1
  done
  journalctl -u crashdash -n 30 --no-pager || true
  die "CrashDash did not start. See the log above (sudo crashdash logs)."
}

# caddy_as_service_user CMD... runs a caddy command as the user the Caddy service runs as,
# so files it can't read are caught here (validating as root would pass and the reload would fail).
caddy_as_service_user() {
  if id caddy >/dev/null 2>&1; then
    runuser -u caddy -- env HOME="$(getent passwd caddy | cut -d: -f6)" "$@"
  else
    "$@"
  fi
}

configure_caddy() {
  [ "$USE_CADDY" -eq 1 ] || return 0
  step "Connecting Caddy to CrashDash"
  touch "$CADDYFILE"
  local backup had_site=0
  backup="$(mktemp)"; cp -p "$CADDYFILE" "$backup"
  [ -f "$CADDY_SITE" ] && had_site=1
  # Puts the Caddyfile back exactly as it was, so the other sites on this server are never affected.
  undo_caddy() {
    cp -p "$backup" "$CADDYFILE"
    if [ "$had_site" -eq 0 ]; then rm -f "$CADDY_SITE"; fi
  }
  {
    echo "# Managed by the CrashDash installer. Re-run it to regenerate."
    if [ -n "$EMAIL" ]; then echo "# Let's Encrypt contact: $EMAIL"; fi
    echo "$DOMAIN {"
    if [ -n "$EMAIL" ]; then echo "	tls $EMAIL"; fi
    echo "	request_body {"
    echo "		max_size 160MB"
    echo "	}"
    echo "	reverse_proxy 127.0.0.1:$PORT"
    echo "}"
  } >"$CADDY_SITE"
  chmod 0644 "$CADDY_SITE"
  # A fresh Caddy install ships a placeholder site on :80 — replace it; otherwise just add one import line.
  if grep -q 'root \* /usr/share/caddy' "$CADDYFILE" && ! grep -q '^import ' "$CADDYFILE"; then
    cp "$CADDYFILE" "$CADDYFILE.bak.$(date +%s)"
    echo "import $CADDY_SITE" >"$CADDYFILE"
    info "Replaced Caddy's default placeholder site (backup saved next to it)"
  elif ! grep -qxF "import $CADDY_SITE" "$CADDYFILE"; then
    printf '\nimport %s\n' "$CADDY_SITE" >>"$CADDYFILE"
    info "Added 'import $CADDY_SITE' to $CADDYFILE (your other sites are untouched)"
  fi
  if ! caddy_as_service_user caddy validate --config "$CADDYFILE" --adapter caddyfile >/tmp/crashdash-caddy.log 2>&1; then
    tail -n 5 /tmp/crashdash-caddy.log >&2
    undo_caddy
    die "Caddy rejected the config, so I put $CADDYFILE back as it was — nothing changed for your other sites. CrashDash itself is running on 127.0.0.1:$PORT."
  fi
  systemctl enable --quiet caddy
  if systemctl is-active --quiet caddy; then
    # Caddy is serving other sites: only ever reload it. (A failed restart would take all of them down.)
    if ! systemctl reload caddy 2>/dev/null; then
      journalctl -u caddy -n 10 --no-pager -o cat >&2 || true
      undo_caddy
      systemctl reload caddy 2>/dev/null || true
      die "Caddy refused to reload, so I put $CADDYFILE back as it was — your other sites keep running. CrashDash itself is running on 127.0.0.1:$PORT."
    fi
  elif ! systemctl start caddy 2>/dev/null; then
    printf '\n%sCaddy log:%s\n' "$B" "$RST" >&2
    journalctl -u caddy -n 15 --no-pager -o cat >&2 || true
    local p o
    for p in 80 443; do
      o="$(port_owner "$p" || true)"
      if [ -n "$o" ] && [ "$o" != caddy ]; then warn "Port $p is already used by: $o"; fi
    done
    undo_caddy
    die "Caddy could not start (see above), so I put $CADDYFILE back as it was. CrashDash itself is running on 127.0.0.1:$PORT."
  fi
  rm -f "$backup"
  ok "Caddy serves https://$DOMAIN → 127.0.0.1:$PORT"
}

open_firewall() {
  [ "$USE_CADDY" -eq 1 ] && [ "$FIREWALL" -eq 1 ] || return 0
  if have ufw && ufw status 2>/dev/null | grep -q '^Status: active'; then
    ufw allow 80/tcp >/dev/null; ufw allow 443/tcp >/dev/null; ufw allow 443/udp >/dev/null
    ok "ufw: opened ports 80 and 443"
  else
    info "No active ufw firewall found. Make sure ports 80 and 443 are open (also in your VPS provider's panel)."
  fi
}

check_dns() {
  [ "$USE_CADDY" -eq 1 ] || return 0
  local ips mine
  ips="$(getent ahosts "$DOMAIN" 2>/dev/null | awk '{print $1}' | sort -u | tr '\n' ' ' || true)"
  mine="$(curl -fsS --max-time 5 https://api.ipify.org 2>/dev/null || true)"
  if [ -z "$ips" ]; then
    warn "$DOMAIN does not resolve yet. Create an A record pointing to ${mine:-this server}; Caddy gets the certificate as soon as it does."
  elif [ -n "$mine" ] && [[ " $ips " != *" $mine "* ]]; then
    warn "$DOMAIN points to $ips but this server is $mine. HTTPS will not work until DNS points here."
  else
    ok "DNS for $DOMAIN points to this server"
  fi
}

install_helper() {
  step "Installing the 'crashdash' command"
  cat >"$HELPER" <<'HELPER_EOF'
#!/usr/bin/env bash
# crashdash — manage your CrashDash install. Run `crashdash help`.
set -euo pipefail
APP_DIR=/opt/crashdash; BIN=/opt/crashdash/crashdash; DATA_DIR=/var/lib/crashdash
UPDATE_DIR=/var/lib/crashdash/update; ENV_FILE=/etc/crashdash/crashdash.env; APP_USER=crashdash
need_root() { [ "$(id -u)" -eq 0 ] || { echo "Run with sudo: sudo crashdash $*"; exit 1; }; }
run_cli() { (cd "$DATA_DIR" && runuser -u "$APP_USER" -- "$BIN" --env "$ENV_FILE" "$@"); }
setting() { sed -n "s/^$1=//p" "$ENV_FILE" 2>/dev/null | head -n1; }
port() { setting PORT; }
url() { setting PUBLIC_URL; }
health() { curl -fsS --max-time 3 "http://127.0.0.1:$(port)/healthz" 2>/dev/null; }

# ---- updates ------------------------------------------------------------------
# Status for the dashboard's progress bar (messages are plain text without quotes).
status() {
  [ -d "$UPDATE_DIR" ] || return 0
  local tmp; tmp="$(mktemp "$UPDATE_DIR/.status.XXXXXX")"
  printf '{"state":"%s","from":"%s","to":"%s","message":"%s","at":%s}\n' "$1" "$FROM" "$TO" "$2" "$(date +%s)" >"$tmp"
  chown -h "$APP_USER:$APP_USER" "$tmp"; chmod 0640 "$tmp"
  mv -f "$tmp" "$UPDATE_DIR/status.json"
}
say() { echo "$*"; [ -n "${TO:-}" ] && status running "$*" || true; }
fail_update() { echo "Update failed: $*" >&2; status failed "$*"; exit 1; }
# newer A B: true when version A > version B (vX.Y.Z)
newer() { [ "$1" != "$2" ] && [ "$(printf '%s\n%s\n' "${1#v}" "${2#v}" | sort -V | tail -n1)" = "${1#v}" ]; }
valid_tag() { [[ "$1" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]; }
arch() { case "$(uname -m)" in x86_64|amd64) echo amd64 ;; aarch64|arm64) echo arm64 ;; *) echo unknown ;; esac; }
latest_tag() {
  curl -fsSL --max-time 15 -H 'Accept: application/vnd.github+json' "https://api.github.com/repos/$1/releases/latest" \
    | grep -o '"tag_name": *"[^"]*"' | head -n1 | sed 's/.*"\(v[^"]*\)"$/\1/'
}

do_update() {
  local from_request=0 tag="" repo cur
  if [ "${1:-}" = "--from-request" ]; then
    from_request=1
    local req="$UPDATE_DIR/request"
    [ -e "$req" ] || exit 0
    # The request is written by the (unprivileged) web app: read a few bytes of a regular file only.
    if [ -f "$req" ] && [ ! -L "$req" ]; then tag="$(head -c 64 -- "$req" | tr -d '[:space:]')"; fi
    rm -f -- "$req"
  else
    tag="${1:-latest}"
  fi
  repo="$(setting UPDATE_REPO)"; repo="${repo:-nourddinak/crashdash}"
  [[ "$repo" =~ ^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$ ]] || { echo "Bad UPDATE_REPO in $ENV_FILE"; exit 1; }
  cur="$("$BIN" version 2>/dev/null || echo unknown)"
  FROM="$cur"; TO=""
  if [ "$tag" = latest ]; then
    echo "Checking github.com/$repo for the latest release…"
    tag="$(latest_tag "$repo")" || true
    valid_tag "$tag" || { echo "Could not find the latest release of $repo."; exit 1; }
  fi
  if ! valid_tag "$tag"; then FROM="$cur"; TO="?"; fail_update "invalid version requested"; fi
  TO="$tag"
  if [ "$tag" = "$cur" ]; then echo "Already up to date ($cur)."; status done "Already up to date"; exit 0; fi
  # Requests from the dashboard may only move forward; from the command line you can pick any release.
  if [ "$from_request" -eq 1 ] && valid_tag "$cur" && ! newer "$tag" "$cur"; then fail_update "$tag is not newer than $cur"; fi
  if [ "$from_request" -eq 0 ] && valid_tag "$cur" && ! newer "$tag" "$cur"; then echo "Note: $tag is older than $cur (downgrade)."; fi

  local a asset base tmp
  a="$(arch)"; [ "$a" != unknown ] || fail_update "unsupported CPU $(uname -m)"
  asset="crashdash_linux_${a}.tar.gz"; base="https://github.com/$repo/releases/download/$tag"
  tmp="$(mktemp -d)"; trap 'rm -rf "$tmp"' EXIT
  say "Downloading $tag"
  curl -fsSL --retry 3 --max-time 300 -o "$tmp/$asset" "$base/$asset" || fail_update "download failed"
  curl -fsSL --retry 3 --max-time 60 -o "$tmp/checksums.txt" "$base/checksums.txt" || fail_update "checksums.txt download failed"
  say "Verifying checksum"
  (cd "$tmp" && grep -E "^[0-9a-f]{64} [ *]$asset$" checksums.txt | sha256sum -c --status) || fail_update "checksum mismatch"
  mkdir "$tmp/x" && tar -C "$tmp/x" -xzf "$tmp/$asset" || fail_update "could not unpack the release"
  chmod 0755 "$tmp/x/crashdash" 2>/dev/null || fail_update "the release has no crashdash binary"
  [ "$("$tmp/x/crashdash" version 2>/dev/null)" = "$tag" ] || fail_update "the downloaded binary is not $tag"

  say "Backing up the database"
  run_cli backup >/dev/null || fail_update "backup failed, nothing was changed"

  say "Installing $tag"
  cp -p "$BIN" "$BIN.prev"
  install -m 0755 -o root -g root "$tmp/x/crashdash" "$BIN.new" && mv -f "$BIN.new" "$BIN"
  [ -f "$tmp/x/.env.example" ] && install -m 0644 "$tmp/x/.env.example" "$APP_DIR/.env.example"
  say "Restarting"
  systemctl restart crashdash || true
  local i
  for i in $(seq 1 30); do
    if health | grep -q "\"version\":\"$tag\""; then
      echo "Updated ✓ $cur → $tag (previous binary kept as $BIN.prev)"
      status done "Updated to $tag"
      exit 0
    fi
    sleep 1
  done
  echo "The new version did not become healthy — rolling back to $cur" >&2
  mv -f "$BIN.prev" "$BIN"
  systemctl restart crashdash || true
  fail_update "$tag did not start, rolled back to $cur (see: crashdash logs)"
}

cmd="${1:-help}"; shift || true
case "$cmd" in
  status)
    systemctl --no-pager status crashdash | head -n 5 || true
    if h="$(health)"; then echo "Health:  OK $h"; else echo "Health:  NOT responding"; fi
    echo "URL:     $(url)"
    echo "Version: $("$BIN" version)" ;;
  logs) journalctl -u crashdash -f -n "${1:-100}" ;;
  restart) need_root restart; systemctl restart crashdash; sleep 2; health >/dev/null && echo "Restarted ✓" || echo "Not healthy — check: crashdash logs" ;;
  stop|start) need_root "$cmd"; systemctl "$cmd" crashdash ;;
  url) url ;;
  config) need_root config; "${EDITOR:-nano}" "$ENV_FILE"; echo "Apply changes with: sudo crashdash restart" ;;
  create-admin) need_root create-admin; run_cli create-admin ;;
  reset-password) need_root reset-password; run_cli create-admin --reset-password ;;
  reset-2fa) need_root reset-2fa; run_cli create-admin --reset-2fa ;;
  unlock) need_root unlock; run_cli create-admin --unlock ;;
  backup) need_root backup; run_cli backup ;;
  backups) ls -lh "$DATA_DIR/backups" ;;
  restore)
    need_root restore
    f="${1:-}"; [ -f "$f" ] || { echo "Usage: sudo crashdash restore $DATA_DIR/backups/crashdash-....db"; ls -1 "$DATA_DIR/backups"; exit 1; }
    read -r -p "Replace the current database with $(basename "$f")? A copy of the current one is kept. [y/N] " a
    [ "$a" = y ] || [ "$a" = Y ] || exit 0
    systemctl stop crashdash
    ts=$(date +%s)
    [ -f "$DATA_DIR/crashdash.db" ] && mv "$DATA_DIR/crashdash.db" "$DATA_DIR/crashdash.db.before-restore-$ts"
    rm -f "$DATA_DIR/crashdash.db-wal" "$DATA_DIR/crashdash.db-shm"
    install -m 0600 -o "$APP_USER" -g "$APP_USER" "$f" "$DATA_DIR/crashdash.db"
    systemctl start crashdash; sleep 2
    health >/dev/null && echo "Restored ✓ (previous DB saved as crashdash.db.before-restore-$ts)" || echo "Started but not healthy — check: crashdash logs" ;;
  update) need_root update; do_update "$@" ;;
  rollback)
    need_root rollback
    [ -f "$BIN.prev" ] || { echo "No previous version to roll back to."; exit 1; }
    cur="$("$BIN" version)"; mv -f "$BIN" "$BIN.rollback"; mv -f "$BIN.prev" "$BIN"; mv -f "$BIN.rollback" "$BIN.prev"
    systemctl restart crashdash; sleep 2
    echo "Rolled back $cur → $("$BIN" version)" ;;
  send-test) run_cli send-test --url "http://127.0.0.1:$(port)" "$@" ;;
  version) "$BIN" version ;;
  uninstall)
    need_root uninstall
    echo "Run the installer with --uninstall (add --purge to delete data):"
    echo "  curl -fsSL https://github.com/$(setting UPDATE_REPO)/releases/latest/download/install.sh | sudo bash -s -- --uninstall" ;;
  help|*)
    cat <<'EOF'
crashdash — manage CrashDash

  crashdash status            service state, health, URL and version
  crashdash logs [N]          follow the log (last N lines first)
  crashdash url               print the dashboard address
  crashdash version           print the installed version
  sudo crashdash restart      restart the service (also: start, stop)
  sudo crashdash config       edit settings (/etc/crashdash/crashdash.env)

  sudo crashdash update [vX.Y.Z]  back up, install the latest (or given) release, restart; auto-rollback on failure
  sudo crashdash rollback         go back to the previously installed version
  (You can also update with one click in the dashboard: Settings → Updates.)

  sudo crashdash create-admin     create the owner account
  sudo crashdash reset-password   set a new password
  sudo crashdash reset-2fa        lost phone: set up 2FA again at next login
  sudo crashdash unlock           clear a login lockout

  sudo crashdash backup           back up now (nightly backups run automatically)
  sudo crashdash backups          list backups
  sudo crashdash restore FILE     restore a backup
  sudo crashdash send-test --app ID --key KEY [--package com.x.y]   send a fake crash

Every command with examples: https://github.com/nourddinak/crashdash/blob/main/COMMANDS.md
EOF
    ;;
esac
HELPER_EOF
  chmod 0755 "$HELPER"
  ok "Run 'crashdash help' to see what it can do"
}

maybe_create_admin() {
  if (cd "$DATA_DIR" && runuser -u "$APP_USER" -- "$BIN" --env "$ENV_FILE" owner-exists >/dev/null 2>&1); then ADMIN_STATE="exists"; return 0; fi
  if [ "$ASK_ADMIN" -eq 1 ] && has_tty; then
    step "Create your owner account"
    info "Pick a username and a strong password (12+ characters). 2FA is set up at your first login."
    (cd "$DATA_DIR" && runuser -u "$APP_USER" -- "$BIN" --env "$ENV_FILE" create-admin </dev/tty >/dev/tty 2>&1) && ADMIN_STATE="created" || ADMIN_STATE="todo"
  else
    ADMIN_STATE="todo"
  fi
}

summary() {
  local url; url="$(sed -n 's/^PUBLIC_URL=//p' "$ENV_FILE" | head -n1)"
  printf '\n%s┌──────────────────────────────────────────────────────────┐%s\n' "$GRN" "$RST"
  printf '%s│%s  %sCrashDash %s is installed ✓%s\n' "$GRN" "$RST" "$B" "${INSTALLED_VERSION:-}" "$RST"
  printf '%s└──────────────────────────────────────────────────────────┘%s\n' "$GRN" "$RST"
  printf '\n  Dashboard:   %s%s%s\n' "$B" "$url" "$RST"
  if [ "$USE_CADDY" -eq 1 ]; then
    printf '  HTTPS:       Caddy gets the certificate automatically (can take a minute)\n'
  else
    printf '  Proxy:       point your reverse proxy (HTTPS) at 127.0.0.1:%s and set PUBLIC_URL\n' "$PORT"
  fi
  case "${ADMIN_STATE:-todo}" in
    created) printf '  Account:     created — open the dashboard and set up 2FA\n' ;;
    exists)  printf '  Account:     already set up\n' ;;
    *)       printf '  Account:     %ssudo crashdash create-admin%s   ← do this next\n' "$YLW" "$RST" ;;
  esac
  printf '  Updates:     one click in Settings → Updates (or: sudo crashdash update)\n'
  printf '  Settings:    %s\n' "$ENV_FILE"
  printf '  Data:        %s (nightly backups in %s/backups)\n' "$DATA_DIR" "$DATA_DIR"
  printf '  Manage:      crashdash help   (status, logs, update, backup, restore…)\n'
  printf '\n  %sKeep a copy of ENCRYPTION_KEY from %s with your backups.%s\n\n' "$DIM" "$ENV_FILE" "$RST"
}

main() {
  parse_args "$@"
  preflight
  if [ "$UNINSTALL" -eq 1 ]; then uninstall; exit 0; fi
  printf '%s%sCrashDash installer%s\n' "$B" "$MAG" "$RST"
  ask_domain
  install_packages
  install_caddy
  create_user_and_dirs
  install_binary
  write_env
  install_helper
  write_services
  configure_caddy
  open_firewall
  check_dns
  maybe_create_admin
  summary
}

main "$@"
