#!/usr/bin/env bash
# CrashDash installer — one command on a fresh Ubuntu/Debian VPS:
#
#   curl -fsSL https://raw.githubusercontent.com/nourddinak/crashdash/main/scripts/install.sh | sudo bash -s -- --domain crash.example.com
#
# or from a copy of the project on the server:
#
#   sudo ./scripts/install.sh --domain crash.example.com
#
# It installs Node.js 22, CrashDash (in /opt/crashdash), a hardened systemd service, Caddy with
# automatic HTTPS for your domain, the `crashdash` admin command, and asks you to create the owner account.
# Re-running it updates CrashDash and keeps all data and settings.
#
# Options:
#   --domain NAME     domain pointing at this server (required unless --no-caddy)
#   --email ADDRESS   email for Let's Encrypt expiry notices (optional)
#   --no-caddy        don't install/configure Caddy (you run your own reverse proxy)
#   --port N          local port for CrashDash (default: a random free port, only reachable from this machine)
#   --repo URL        git repository to install from (default below, or CRASHDASH_REPO)
#   --branch NAME     git branch or tag (default main)
#   --source DIR      install from a local directory instead of git
#   --no-admin        don't ask to create the owner account now
#   --no-firewall     don't open ports 80/443 in ufw
#   --uninstall       remove CrashDash (keeps data in /var/lib/crashdash and /etc/crashdash)
#   --purge           with --uninstall: also delete all data, settings and the system user
#   -h, --help        show this help
#
# The whole script is wrapped in main() so a partial download never runs half a script.

set -Eeuo pipefail

# >>> Change this to your repository after you push the project to GitHub <<<
DEFAULT_REPO="https://github.com/nourddinak/crashdash.git"

APP_NAME="crashdash"
APP_USER="crashdash"
APP_DIR="/opt/crashdash"
DATA_DIR="/var/lib/crashdash"
CONF_DIR="/etc/crashdash"
ENV_FILE="$CONF_DIR/crashdash.env"
SERVICE_FILE="/etc/systemd/system/crashdash.service"
HELPER="/usr/local/bin/crashdash"
CADDY_SITE="/etc/caddy/crashdash.caddy"
CADDYFILE="/etc/caddy/Caddyfile"
NODE_MAJOR=22

DOMAIN=""
EMAIL=""
USE_CADDY=1
PORT=""
REPO="${CRASHDASH_REPO:-$DEFAULT_REPO}"
BRANCH="main"
SOURCE=""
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

usage() { sed -n '2,32p' "${BASH_SOURCE[0]:-/dev/null}" 2>/dev/null | sed 's/^# \{0,1\}//' || true; }

parse_args() {
  while [ $# -gt 0 ]; do
    case "$1" in
      --domain) DOMAIN="${2:-}"; shift 2 ;;
      --email) EMAIL="${2:-}"; shift 2 ;;
      --no-caddy) USE_CADDY=0; shift ;;
      --port) PORT="${2:-}"; shift 2 ;;
      --repo) REPO="${2:-}"; shift 2 ;;
      --branch|--version) BRANCH="${2:-}"; shift 2 ;;
      --source) SOURCE="${2:-}"; shift 2 ;;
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
  # Running from a checkout? Use it as the source automatically.
  if [ -z "$SOURCE" ] && [ -n "${BASH_SOURCE[0]:-}" ] && [ -f "${BASH_SOURCE[0]}" ]; then
    local here; here="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
    if [ -f "$here/package.json" ] && grep -q '"name": "crashdash"' "$here/package.json"; then SOURCE="$here"; fi
  fi
}

preflight() {
  [ "$(id -u)" -eq 0 ] || die "Run as root (use sudo)."
  have systemctl || die "systemd is required."
  have apt-get || die "This installer supports Ubuntu/Debian (apt). On other systems follow the manual steps in README.md."
  case "$(uname -m)" in x86_64|amd64|aarch64|arm64) ;; *) die "Unsupported CPU architecture: $(uname -m)" ;; esac
}

# ---- uninstall ----------------------------------------------------------------
uninstall() {
  step "Removing CrashDash"
  systemctl disable --now crashdash 2>/dev/null || true
  rm -f "$SERVICE_FILE"; systemctl daemon-reload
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
  apt-get update -qq
  apt-get install -y -qq ca-certificates curl gnupg git openssl tar >/dev/null
  ok "Base packages ready"
  local cur=0
  if have node; then cur="$(node -p 'process.versions.node.split(".")[0]' 2>/dev/null || echo 0)"; fi
  if [ "$cur" -lt "$NODE_MAJOR" ]; then
    info "Installing Node.js $NODE_MAJOR (NodeSource apt repository)"
    install -d -m 0755 /etc/apt/keyrings
    curl -fsSL https://deb.nodesource.com/gpgkey/nodesource-repo.gpg.key | gpg --dearmor --yes -o /etc/apt/keyrings/nodesource.gpg
    echo "deb [signed-by=/etc/apt/keyrings/nodesource.gpg] https://deb.nodesource.com/node_${NODE_MAJOR}.x nodistro main" >/etc/apt/sources.list.d/nodesource.list
    apt-get update -qq
    apt-get install -y -qq nodejs >/dev/null
  fi
  ok "Node.js $(node -v)"
}

install_caddy() {
  [ "$USE_CADDY" -eq 1 ] || return 0
  step "Setting up Caddy (automatic HTTPS)"
  if ! have caddy; then
    info "Installing Caddy (official apt repository)"
    apt-get install -y -qq debian-keyring debian-archive-keyring apt-transport-https >/dev/null 2>&1 || true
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
  install -d -m 0750 -o root -g "$APP_USER" "$CONF_DIR"
  install -d -m 0755 "$APP_DIR"
  ok "User $APP_USER, data in $DATA_DIR, settings in $CONF_DIR"
}

fetch_code() {
  step "Getting CrashDash"
  if [ -n "$SOURCE" ]; then
    [ -f "$SOURCE/package.json" ] || die "--source $SOURCE does not look like the CrashDash project"
    if [ "$(cd "$SOURCE" && pwd)" != "$APP_DIR" ]; then
      find "$APP_DIR" -mindepth 1 -maxdepth 1 ! -name node_modules -exec rm -rf {} +
      tar -C "$SOURCE" --exclude=./node_modules --exclude=./data --exclude=./dist --exclude=./.env --exclude=./.git --exclude=./.claude -cf - . | tar -C "$APP_DIR" -xf -
    fi
    ok "Copied from $SOURCE"
  else
    [[ "$REPO" != *YOUR_GITHUB_USER* ]] || die "No repository set. Push CrashDash to GitHub and set DEFAULT_REPO in scripts/install.sh, or pass --repo URL / --source DIR."
    if [ -d "$APP_DIR/.git" ]; then
      git -C "$APP_DIR" fetch --quiet --tags origin
      git -C "$APP_DIR" checkout --quiet "$BRANCH"
      git -C "$APP_DIR" reset --quiet --hard "origin/$BRANCH" 2>/dev/null || git -C "$APP_DIR" reset --quiet --hard "$BRANCH"
    else
      rm -rf "$APP_DIR"
      git clone --quiet --depth 1 --branch "$BRANCH" "$REPO" "$APP_DIR"
    fi
    ok "Checked out $BRANCH ($(git -C "$APP_DIR" rev-parse --short HEAD))"
  fi
}

build_app() {
  step "Building (this takes a minute)"
  cd "$APP_DIR"
  if ! npm ci --no-audit --no-fund --loglevel=error >/tmp/crashdash-npm.log 2>&1; then
    info "Prebuilt native modules not available — installing build tools and retrying"
    apt-get install -y -qq build-essential python3 >/dev/null
    npm ci --no-audit --no-fund --loglevel=error >/tmp/crashdash-npm.log 2>&1 || { cat /tmp/crashdash-npm.log; die "npm install failed"; }
  fi
  npm run build --silent >/tmp/crashdash-build.log 2>&1 || { cat /tmp/crashdash-build.log; die "Build failed"; }
  npm prune --omit=dev --no-audit --no-fund --loglevel=error >/dev/null 2>&1 || true
  chown -R root:root "$APP_DIR"
  ok "Built"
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

write_env() {
  step "Writing settings"
  local url
  choose_port
  if [ -n "$DOMAIN" ]; then url="https://$DOMAIN"; else url="http://127.0.0.1:$PORT"; fi
  if [ ! -f "$ENV_FILE" ]; then
    umask 027
    cat >"$ENV_FILE" <<EOF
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
EOF
    chown root:"$APP_USER" "$ENV_FILE"; chmod 0640 "$ENV_FILE"
    ok "Created $ENV_FILE (new encryption key generated)"
  else
    # Keep the existing file (and its encryption key); only update the address and port.
    if [ -n "$DOMAIN" ]; then sed -i "s#^PUBLIC_URL=.*#PUBLIC_URL=$url#" "$ENV_FILE"; fi
    sed -i "s#^PORT=.*#PORT=$PORT#" "$ENV_FILE"
    ok "Kept existing settings in $ENV_FILE"
  fi
  PORT="$(sed -n 's/^PORT=//p' "$ENV_FILE" | head -n1)"
  ok "CrashDash will listen on 127.0.0.1:$PORT"
}

write_service() {
  step "Installing the systemd service"
  cat >"$SERVICE_FILE" <<EOF
[Unit]
Description=CrashDash crash dashboard
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=$APP_USER
Group=$APP_USER
WorkingDirectory=$APP_DIR
EnvironmentFile=$ENV_FILE
Environment=NODE_ENV=production
ExecStart=$(command -v node) $APP_DIR/dist/index.js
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
  systemctl daemon-reload
  systemctl enable --quiet crashdash
  systemctl restart crashdash
  local i
  for i in $(seq 1 30); do
    if curl -fsS "http://127.0.0.1:$PORT/healthz" >/dev/null 2>&1; then ok "CrashDash is running on 127.0.0.1:$PORT"; return 0; fi
    sleep 1
  done
  journalctl -u crashdash -n 30 --no-pager || true
  die "CrashDash did not start. See the log above (sudo crashdash logs)."
}

configure_caddy() {
  [ "$USE_CADDY" -eq 1 ] || return 0
  step "Connecting Caddy to CrashDash"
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
  touch "$CADDYFILE"
  # A fresh Caddy install ships a placeholder site on :80 — replace it; otherwise just add one import line.
  if grep -q 'root \* /usr/share/caddy' "$CADDYFILE" && ! grep -q '^import ' "$CADDYFILE"; then
    cp "$CADDYFILE" "$CADDYFILE.bak.$(date +%s)"
    echo "import $CADDY_SITE" >"$CADDYFILE"
    info "Replaced Caddy's default placeholder site (backup saved next to it)"
  elif ! grep -qxF "import $CADDY_SITE" "$CADDYFILE"; then
    printf '\nimport %s\n' "$CADDY_SITE" >>"$CADDYFILE"
    info "Added 'import $CADDY_SITE' to $CADDYFILE (your other sites are untouched)"
  fi
  caddy validate --config "$CADDYFILE" --adapter caddyfile >/tmp/crashdash-caddy.log 2>&1 || { cat /tmp/crashdash-caddy.log; die "Caddy config is invalid"; }
  systemctl enable --quiet caddy
  systemctl reload caddy 2>/dev/null || systemctl restart caddy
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
APP_DIR=/opt/crashdash; DATA_DIR=/var/lib/crashdash; ENV_FILE=/etc/crashdash/crashdash.env; APP_USER=crashdash
need_root() { [ "$(id -u)" -eq 0 ] || { echo "Run with sudo: sudo crashdash $*"; exit 1; }; }
run_cli() { cd "$APP_DIR" && runuser -u "$APP_USER" -- node --env-file="$ENV_FILE" "$APP_DIR/dist/cli/$1.js" "${@:2}"; }
port() { sed -n 's/^PORT=//p' "$ENV_FILE" | head -n1; }
url() { sed -n 's/^PUBLIC_URL=//p' "$ENV_FILE" | head -n1; }
health() { curl -fsS "http://127.0.0.1:$(port)/healthz" >/dev/null 2>&1; }
cmd="${1:-help}"; shift || true
case "$cmd" in
  status)
    systemctl --no-pager status crashdash | head -n 5
    if health; then echo "Health: OK"; else echo "Health: NOT responding"; fi
    echo "URL:    $(url)" ;;
  logs) journalctl -u crashdash -f -n "${1:-100}" ;;
  restart) need_root restart; systemctl restart crashdash; sleep 2; health && echo "Restarted ✓" || echo "Not healthy — check: crashdash logs" ;;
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
    health && echo "Restored ✓ (previous DB saved as crashdash.db.before-restore-$ts)" || echo "Started but not healthy — check: crashdash logs" ;;
  update)
    need_root update
    if [ ! -d "$APP_DIR/.git" ]; then echo "Installed from a local copy: copy the new version to the server and run  sudo ./scripts/install.sh  again."; exit 1; fi
    echo "Backing up first…"; run_cli backup
    old=$(git -C "$APP_DIR" rev-parse HEAD)
    branch=$(git -C "$APP_DIR" rev-parse --abbrev-ref HEAD)
    git -C "$APP_DIR" fetch --quiet origin "$branch"
    new=$(git -C "$APP_DIR" rev-parse "origin/$branch")
    if [ "$old" = "$new" ]; then echo "Already up to date ($(git -C "$APP_DIR" rev-parse --short HEAD))."; exit 0; fi
    rebuild() { cd "$APP_DIR" && npm ci --no-audit --no-fund --loglevel=error >/dev/null && npm run build --silent >/dev/null && npm prune --omit=dev --loglevel=error >/dev/null; }
    git -C "$APP_DIR" reset --quiet --hard "$new"
    if rebuild && systemctl restart crashdash && sleep 3 && health; then
      echo "Updated ✓ $(git -C "$APP_DIR" rev-parse --short "$old") → $(git -C "$APP_DIR" rev-parse --short "$new")"
    else
      echo "Update failed — rolling back to $(git -C "$APP_DIR" rev-parse --short "$old")"
      git -C "$APP_DIR" reset --quiet --hard "$old"; rebuild; systemctl restart crashdash
      exit 1
    fi ;;
  send-test) run_cli send-test-report --url "http://127.0.0.1:$(port)" "$@" ;;
  version) git -C "$APP_DIR" log -1 --format='%h %cd' --date=short 2>/dev/null || echo "local copy"; node -v ;;
  uninstall)
    need_root uninstall
    echo "Run the installer with --uninstall (add --purge to delete data):"
    echo "  sudo bash /opt/crashdash/scripts/install.sh --uninstall" ;;
  help|*)
    cat <<'EOF'
crashdash — manage CrashDash

  crashdash status            service state, health and URL
  crashdash logs [N]          follow the log (last N lines first)
  crashdash url               print the dashboard address
  sudo crashdash restart      restart the service (also: start, stop)
  sudo crashdash config       edit settings (/etc/crashdash/crashdash.env)
  sudo crashdash update       back up, pull the latest version, rebuild, restart (auto-rollback on failure)

  sudo crashdash create-admin     create the owner account
  sudo crashdash reset-password   set a new password
  sudo crashdash reset-2fa        lost phone: set up 2FA again at next login
  sudo crashdash unlock           clear a login lockout

  sudo crashdash backup           back up now (nightly backups run automatically)
  crashdash backups               list backups
  sudo crashdash restore FILE     restore a backup
  crashdash send-test --app ID --key KEY [--package com.x.y]   send a fake crash
EOF
    ;;
esac
HELPER_EOF
  chmod 0755 "$HELPER"
  ok "Run 'crashdash help' to see what it can do"
}

maybe_create_admin() {
  local has_owner
  has_owner="$(cd "$APP_DIR" && runuser -u "$APP_USER" -- node --env-file="$ENV_FILE" -e "
    import('./dist/db.js').then(m => { const db = m.openDb(process.env.DATA_DIR + '/crashdash.db');
      console.log(db.prepare('SELECT count(*) AS n FROM users').get().n); db.close(); })" 2>/dev/null || echo 0)"
  if [ "$has_owner" != "0" ]; then ADMIN_STATE="exists"; return 0; fi
  if [ "$ASK_ADMIN" -eq 1 ] && has_tty; then
    step "Create your owner account"
    info "Pick a username and a strong password (12+ characters). 2FA is set up at your first login."
    (cd "$APP_DIR" && runuser -u "$APP_USER" -- node --env-file="$ENV_FILE" "$APP_DIR/dist/cli/create-admin.js" </dev/tty >/dev/tty 2>&1) && ADMIN_STATE="created" || ADMIN_STATE="todo"
  else
    ADMIN_STATE="todo"
  fi
}

summary() {
  local url; url="$(sed -n 's/^PUBLIC_URL=//p' "$ENV_FILE" | head -n1)"
  printf '\n%s┌──────────────────────────────────────────────────────────┐%s\n' "$GRN" "$RST"
  printf '%s│%s  %sCrashDash is installed ✓%s\n' "$GRN" "$RST" "$B" "$RST"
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
  fetch_code
  build_app
  write_env
  write_service
  install_helper
  configure_caddy
  open_firewall
  check_dns
  maybe_create_admin
  summary
}

main "$@"
