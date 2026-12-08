<div align="center">

# 🐞 CrashDash

**Your own private crash dashboard for Android apps.**<br>
Self-hosted · one command to install · one-click updates · automatic HTTPS · 2FA by default

[![Release](https://img.shields.io/github/v/release/nourddinak/crashdash?color=7c3aed)](https://github.com/nourddinak/crashdash/releases/latest)
[![Build](https://img.shields.io/github/actions/workflow/status/nourddinak/crashdash/release.yml?label=build)](https://github.com/nourddinak/crashdash/actions/workflows/release.yml)
![Go](https://img.shields.io/badge/Go-single%20binary-00add8?logo=go&logoColor=white)
![SQLite](https://img.shields.io/badge/SQLite-WAL-003b57?logo=sqlite&logoColor=white)
![Caddy](https://img.shields.io/badge/HTTPS-Caddy-1f88c0?logo=caddy&logoColor=white)
![ACRA](https://img.shields.io/badge/Android-ACRA-3ddc84?logo=android&logoColor=white)
![License: MIT](https://img.shields.io/badge/license-MIT-blue)

[Quick start](#-quick-start) ·
[Manage](#%EF%B8%8F-manage-your-server) ·
[Connect an app](#-connect-an-android-app) ·
[Updates](#-updates) ·
[Configuration](#%EF%B8%8F-configuration) ·
[API](#-api) ·
[Backups](#-backups--restore) ·
[Troubleshooting](#-troubleshooting) ·
[All commands](COMMANDS.md)

</div>

---

## ✨ Features

| | |
|---|---|
| 📥 **Crash ingest** | Apps send reports with [ACRA](https://github.com/ACRA/acra) — JSON, gzip, deduplicated by report ID |
| 🧩 **Smart grouping** | Crashes are grouped into issues by root cause + top app frames. Resolved issues **reopen as regressions** when a newer version crashes |
| 🔍 **Readable traces** | Upload R8/ProGuard `mapping.txt` and every trace is deobfuscated, inlined frames included |
| ⚡ **Live** | New crashes appear instantly (Server-Sent Events), with toasts and optional desktop notifications |
| 📊 **Dashboard** | Crash trends, top issues, devices, Android versions, app versions, affected users |
| 🤖 **AI setup prompt** | "Add app" gives you a ready prompt to paste into your coding agent — it wires up ACRA, the mapping upload and a test crash |
| 🔐 **Locked down** | One owner account · argon2id · TOTP 2FA + recovery codes · CSRF · rate limits & lockout · strict CSP · audit log |
| 🔄 **One-click updates** | Every push builds a release. Your dashboard shows **"Update available"** — one click installs it, with backup and **automatic rollback** |
| 💾 **Simple ops** | One small binary (no Node, no runtime), one SQLite file, nightly backups, data retention, health check |
| 🌗 **Light & dark** | Light by default, one click for dark |

---

## 🚀 Quick start

You need a **Ubuntu / Debian VPS** (x86_64 or arm64) and a **domain**.

### 1 · Point your domain at the server

At your DNS provider, add an **A record** — e.g. `crash.example.com → your VPS IP`. Make sure ports **80** and **443** are open.

### 2 · Run the installer on the VPS

```bash
curl -fsSL https://github.com/nourddinak/crashdash/releases/latest/download/install.sh | sudo bash -s -- --domain crash.example.com
```

It asks you for an owner username and password at the end.

### 3 · Open the dashboard

Go to `https://crash.example.com`, sign in, and scan the QR code with an authenticator app
(Aegis, Google Authenticator, 1Password, …). **Save the 10 recovery codes** it shows you.

**Done.** 🎉 Now [connect your first app](#-connect-an-android-app).

> [!IMPORTANT]
> **Forking it?** Push to your fork's `main` once so GitHub Actions publishes a release, then replace `nourddinak`
> with your GitHub username in the command above **and** in `DEFAULT_REPO` at the top of [`scripts/install.sh`](scripts/install.sh)
> (or pass `--repo you/crashdash`). Your servers then get updates from your fork.

<details>
<summary><b>What the installer does</b></summary>

<br>

| Step | Details |
|---|---|
| 1. Packages | Installs Caddy and a few basics (curl, tar, openssl) — no compilers, no runtimes |
| 2. Binary | Downloads the prebuilt binary for your CPU from the latest GitHub release, **verifies its SHA-256**, puts it in `/opt/crashdash` |
| 3. User | Creates a locked-down `crashdash` system user |
| 4. Config | Writes `/etc/crashdash/crashdash.env` with a fresh random `ENCRYPTION_KEY` |
| 5. Service | Installs a hardened systemd service on a free random port, reachable from `127.0.0.1` only, plus the one-click updater |
| 6. HTTPS | Adds `/etc/caddy/crashdash.caddy` — Caddy gets the certificate automatically |
| 7. Firewall | Opens 80/443 if `ufw` is active, then checks that your DNS points here |
| 8. Account | Creates the owner account and prints your URL |

Running it again is safe: it installs the latest release and keeps your config and data. It also upgrades old (Node.js) installs in place.

</details>

<details>
<summary><b>Installer options</b></summary>

<br>

| Flag | What it does |
|---|---|
| `--domain crash.example.com` | Domain to serve on (asked interactively if missing) |
| `--email you@example.com` | Contact email for Let's Encrypt |
| `--port 4000` | Local port for the app (default: a random free port — never clashes with your other apps) |
| `--no-caddy` | Skip Caddy — use your own reverse proxy (nginx, Traefik, …) |
| `--no-firewall` | Don't touch `ufw` |
| `--no-admin` | Don't create the owner account now |
| `--version v1.0.12` | Install a specific release (default: latest) |
| `--repo you/crashdash` | Download releases from another repository (your fork) |
| `--binary ./crashdash` | Install a binary you already have instead of downloading |
| `--uninstall` | Remove CrashDash (keeps data) — add `--purge` to delete everything |

Example with options:

```bash
curl -fsSL https://github.com/nourddinak/crashdash/releases/latest/download/install.sh | sudo bash -s -- --domain crash.example.com --email you@example.com
```

</details>

<details>
<summary><b>Server can't reach GitHub? Install a binary you copied</b></summary>

<br>

Download `crashdash_linux_amd64.tar.gz` (or `arm64`) from the [releases page](https://github.com/nourddinak/crashdash/releases/latest) and copy it with `scripts/install.sh` to the server:

```bash
scp crashdash_linux_amd64.tar.gz scripts/install.sh root@YOUR_VPS_IP:/root/
```

Then on the server:

```bash
cd /root && tar -xzf crashdash_linux_amd64.tar.gz && sudo bash install.sh --binary ./crashdash --domain crash.example.com
```

</details>

---

## 🛠️ Manage your server

The installer adds one command, `crashdash`, for everything. **Every command with examples: [COMMANDS.md](COMMANDS.md).**

| Command | What it does |
|---|---|
| `crashdash status` | Service status + health check |
| `crashdash logs` | Follow the live logs |
| `crashdash restart` · `start` · `stop` | Control the service |
| `crashdash url` · `version` | Show the dashboard URL / installed version |
| `sudo crashdash update` | Install the latest release: download → verify → backup → swap → restart, **auto-rollback** if unhealthy |
| `sudo crashdash update v1.0.12` | Install a specific release (also to go back) |
| `sudo crashdash rollback` | Go back to the previously installed version |
| `sudo crashdash config` | Edit settings, then restart |
| `sudo crashdash backup` | Take a backup now |
| `sudo crashdash backups` | List backups |
| `sudo crashdash restore FILE` | Restore a backup (keeps a copy of the current DB) |
| `sudo crashdash create-admin` | Create the owner account |
| `sudo crashdash reset-password` | Set a new password |
| `sudo crashdash reset-2fa` | Lost your phone *and* recovery codes |
| `sudo crashdash unlock` | Clear a login lockout |
| `sudo crashdash send-test` | Send a fake crash to see it arrive live |

**Update to the latest version** (or click *Update* in the dashboard — see [Updates](#-updates))

```bash
sudo crashdash update
```

**Uninstall** (keeps your data in `/var/lib/crashdash`)

```bash
curl -fsSL https://github.com/nourddinak/crashdash/releases/latest/download/install.sh | sudo bash -s -- --uninstall
```

**Uninstall and delete everything** ⚠️

```bash
curl -fsSL https://github.com/nourddinak/crashdash/releases/latest/download/install.sh | sudo bash -s -- --uninstall --purge
```

---

## 📱 Connect an Android app

1. In the dashboard click **➕ Add app** and enter the name + package name (e.g. `com.example.app`).
2. The next page shows your **App ID**, **ingest key** and **upload token** — *only once*, so copy them now.
3. Copy the **AI agent prompt** on that page and paste it into your coding agent inside the Android project.
   It adds ACRA, a "Send crash reports" switch, useful custom data, the mapping upload Gradle task, and sends a test crash.
4. Watch the test crash pop up live on the dashboard. ⚡

| Key | Can do | Keep it… |
|---|---|---|
| 🔑 **Ingest key** | Only *send* crash reports | Inside the APK — it's public-ish, protected by rate & size limits. Rotate any time |
| 🔒 **Upload token** | Only upload mapping files | **Secret** — `local.properties` or a CI secret |

> [!TIP]
> Keys are stored hashed and can't be shown again. Lost one? Rotate it on the app's **Settings** page.

**Test without a phone** — on the server:

```bash
sudo crashdash send-test
```

---

## 🔄 Updates

Every push to `main` runs the [Release workflow](.github/workflows/release.yml): it runs the tests, builds
Linux binaries for **amd64** and **arm64**, and publishes them as a GitHub release (`v1.0.<build number>`)
with a `checksums.txt`. Nothing is ever compiled on your server.

**In the dashboard**

1. CrashDash checks GitHub for a new release every 6 hours (or click ↻ in **Settings → Updates**).
2. When there is one, the sidebar shows **Update to vX.Y.Z** and Settings shows the release notes.
3. Click **Update** — the page shows the progress and reloads on the new version.

**What happens when you click it**

| Step | |
|---|---|
| 1 | The web app writes the wanted version to `/var/lib/crashdash/update/request` — that's all it can do |
| 2 | A systemd path unit sees the file and runs `crashdash update` as root |
| 3 | The updater only accepts a **newer** `vX.Y.Z` release from your configured repository |
| 4 | Downloads it, **verifies the SHA-256**, checks the binary reports the right version |
| 5 | Backs up the database, swaps the binary (keeps the old one), restarts |
| 6 | If the new version isn't healthy within 30 s, it **rolls back automatically** |

> [!TIP]
> Bump the `VERSION` file (e.g. `1.0` → `1.1`) to start a new version series. Pushes that only change Markdown files don't make a release.
> Run the workflow by hand from the **Actions** tab ("Release" → *Run workflow*).

Prefer manual updates? Set `UPDATE_CHECK=false` to stop the checks, or leave `UPDATER` empty to hide the button
and show the `sudo crashdash update` command instead.

---

## ⚙️ Configuration

Settings live in `/etc/crashdash/crashdash.env` (or `.env` for manual/Docker installs). Edit with:

```bash
sudo crashdash config
```

| Variable | Default | Description |
|---|---|---|
| `PUBLIC_URL` | — | Public HTTPS address, e.g. `https://crash.example.com` |
| `ENCRYPTION_KEY` | — | 32 random bytes (base64). Encrypts 2FA secrets. **Back it up!** |
| `HOST` / `PORT` | `127.0.0.1` / `3000` | Where the app listens (the installer picks a free random port) |
| `DATA_DIR` | `./data` | Database location (installer: `/var/lib/crashdash`) |
| `BACKUP_DIR` | `$DATA_DIR/backups` | Backup location |
| `TRUST_PROXY` | `loopback` | Proxies allowed to set `X-Forwarded-For` (`uniquelocal` in Docker) |
| `COOKIE_SECURE` | `true` | Set `false` only for local `http://localhost` development |
| `SESSION_IDLE_MINUTES` | `30` | Log out after inactivity |
| `SESSION_MAX_HOURS` | `24` | Absolute session lifetime |
| `LOGIN_MAX_PER_IP` | `10` | Login attempts per IP per 15 min |
| `LOCKOUT_THRESHOLD` / `LOCKOUT_MINUTES` | `5` / `15` | Account lockout after failed logins |
| `INGEST_PER_MINUTE_PER_APP` | `120` | Report rate limit per app |
| `INGEST_PER_MINUTE_PER_IP` | `30` | Report rate limit per device IP |
| `MAX_REPORT_BYTES` | `1048576` | Max report size (1 MiB, after decompression) |
| `MAX_MAPPING_BYTES` | `157286400` | Max mapping file size (150 MiB) |
| `RETENTION_DAYS` | `90` | Delete reports older than this (issues are kept) |
| `BACKUP_KEEP` | `14` | Number of nightly backups to keep |
| `BACKUP_HOUR` | `3` | Hour (0–23, server time) for the nightly backup |
| `LOG_LEVEL` | `info` | `debug` · `info` · `warn` · `error` |
| `UPDATE_REPO` | `nourddinak/crashdash` | GitHub repository whose releases are offered as updates |
| `UPDATE_CHECK` | `true` | Check GitHub for new releases every 6 hours |
| `UPDATER` | — | `systemd` enables the one-click update button (set by the installer) |

---

## 🔌 API

| Endpoint | Auth (HTTP Basic) | Body |
|---|---|---|
| `POST /api/ingest/acra` | App ID : ingest key | ACRA `ReportFormat.JSON`, optional `Content-Encoding: gzip` |
| `POST /api/mapping?versionCode=N&versionName=X` | App ID : upload token | Raw `mapping.txt`, optional gzip |
| `GET /healthz` | — | Returns `{"ok":true,"version":"v1.0.12"}` |

**Upload a mapping file manually**

```bash
curl -u "$APP_ID:$UPLOAD_TOKEN" -H "Content-Type: text/plain" --data-binary @app/build/outputs/mapping/release/mapping.txt "https://crash.example.com/api/mapping?versionCode=42&versionName=1.4.2"
```

<details>
<summary><b>Ingest response codes</b></summary>

<br>

| Code | Meaning |
|---|---|
| `200` | Stored (also for a report ID already received) |
| `400` | Invalid JSON or fields |
| `401` | Wrong App ID or key |
| `403` | App is archived |
| `413` | Report too large |
| `415` | Wrong content type or encoding |
| `422` | Package name doesn't match the app |
| `429` | Rate limited — see `Retry-After` |

</details>

---

## 💾 Backups & restore

- A backup runs **every night** (after `BACKUP_HOUR`) and the newest **14** are kept.
- Mapping files are inside the database, so **one file = complete backup**.
- Backups are safe to take while running (SQLite online backup).

> [!WARNING]
> Also keep a copy of **`/etc/crashdash/crashdash.env`** somewhere safe. Without the same `ENCRYPTION_KEY`,
> 2FA can't be decrypted and you'll need `sudo crashdash reset-2fa`.

**Back up now**

```bash
sudo crashdash backup
```

**List backups**

```bash
sudo crashdash backups
```

**Restore one**

```bash
sudo crashdash restore /var/lib/crashdash/backups/crashdash-2026-12-01_030000.db
```

**Copy backups off the server** (run on your own computer)

```bash
rsync -avz root@YOUR_VPS_IP:/var/lib/crashdash/backups/ ./crashdash-backups/
```

---

## 🩺 Troubleshooting

<details>
<summary><b>The site doesn't load / no HTTPS certificate</b></summary>

<br>

Your DNS must point at the server and ports 80 + 443 must be reachable. Check Caddy's logs:

```bash
sudo journalctl -u caddy -n 50 --no-pager
```

DNS changes can take a few minutes. Once they work, Caddy retries automatically.

</details>

<details>
<summary><b>502 Bad Gateway</b></summary>

<br>

The app isn't running. Check its status and logs:

```bash
crashdash status
```

```bash
crashdash logs
```

</details>

<details>
<summary><b>"Account locked"</b></summary>

<br>

Too many failed logins. Wait 15 minutes, or:

```bash
sudo crashdash unlock
```

</details>

<details>
<summary><b>Lost my phone</b></summary>

<br>

Sign in with one of your **recovery codes**. No codes left? Reset 2FA on the server, then scan a new QR code at next login:

```bash
sudo crashdash reset-2fa
```

</details>

<details>
<summary><b>Forgot my password</b></summary>

<br>

```bash
sudo crashdash reset-password
```

</details>

<details>
<summary><b>Crashes aren't arriving</b></summary>

<br>

1. Send a fake one from the server to confirm the server side works: `sudo crashdash send-test`
2. Check the app's `ACRA` config uses the right URL, App ID and ingest key.
3. ACRA only sends on the **next app start** after a crash.
4. Look for `401` / `422` / `429` responses in `crashdash logs`.

</details>

---

## 📦 Other ways to install

<details>
<summary><b>🐳 Docker Compose</b></summary>

<br>

1. Create your env file:

```bash
cp .env.example .env
```

2. Fill in `ENCRYPTION_KEY` (generate below) and `PUBLIC_URL`, and set your domain in `deploy/Caddyfile.docker`:

```bash
openssl rand -base64 32
```

3. Start it:

```bash
docker compose -f deploy/docker-compose.yml up -d --build
```

4. Create the owner account:

```bash
docker compose -f deploy/docker-compose.yml run --rm -it crashdash create-admin
```

Data is stored in `./data` on the host. To update, `git pull` and run step 3 again (the one-click updater is for the systemd install).

</details>

<details>
<summary><b>🔧 Manual install (systemd + Caddy)</b></summary>

<br>

Requires [Caddy](https://caddyserver.com/docs/install). Use `arm64` instead of `amd64` on ARM servers.

```bash
sudo useradd --system --home /var/lib/crashdash --shell /usr/sbin/nologin crashdash
sudo mkdir -p /opt/crashdash /etc/crashdash && sudo install -d -o crashdash -g crashdash -m 700 /var/lib/crashdash
curl -fsSL https://github.com/nourddinak/crashdash/releases/latest/download/crashdash_linux_amd64.tar.gz | sudo tar -xz -C /opt/crashdash
sudo cp /opt/crashdash/.env.example /etc/crashdash/crashdash.env
sudo chown root:crashdash /etc/crashdash/crashdash.env && sudo chmod 640 /etc/crashdash/crashdash.env
```

Edit the settings: set `PUBLIC_URL`, `DATA_DIR=/var/lib/crashdash`, and paste the output of `openssl rand -base64 32` into `ENCRYPTION_KEY`.

```bash
sudo nano /etc/crashdash/crashdash.env
```

Create the owner account:

```bash
sudo -u crashdash /opt/crashdash/crashdash --env /etc/crashdash/crashdash.env create-admin
```

Install the service and Caddy config (edit the domain in `deploy/Caddyfile` first):

```bash
sudo cp deploy/crashdash.service /etc/systemd/system/
sudo systemctl daemon-reload && sudo systemctl enable --now crashdash
sudo cp deploy/Caddyfile /etc/caddy/Caddyfile && sudo systemctl reload caddy
```

Check it:

```bash
curl https://crash.example.com/healthz
```

Account recovery in a manual install: `crashdash --env FILE create-admin --reset-password` · `--reset-2fa` · `--unlock`.

</details>

---

## 👩‍💻 Development

Needs [Go 1.26+](https://go.dev/dl/). No other tools: SQLite is pure Go (no cgo), and the web assets are embedded in the binary.

```bash
cp .env.example .env
```

In `.env` set `ENCRYPTION_KEY` (`openssl rand -base64 32`), `PUBLIC_URL=http://localhost:3000` and `COOKIE_SECURE=false`, then:

```bash
go run . serve
```

| Command | What it does |
|---|---|
| `go run . serve` | Start on http://localhost:3000 |
| `go test ./...` | Run the tests (auth/2FA, CSRF, ingest, grouping, regressions, retrace, updates) |
| `go run . create-admin` | Create / reset the owner account (`--reset-password`, `--reset-2fa`, `--unlock`) |
| `go run . send-test --app ID --key KEY --package com.example.app` | Send fake crashes (`--count`, `--gzip`, `--version`, `--variant 0..3`, `--url`) |
| `go run . backup` | Take a backup |
| `go build -o crashdash .` | Build a binary (`GOOS=linux GOARCH=arm64` to cross-compile) |

<details>
<summary><b>Project layout</b></summary>

<br>

```
main.go, cli.go         commands: serve, create-admin, backup, send-test, version
internal/crashdash/
  server.go             HTTP server, security headers, CSRF, sessions
  routes_*.go           api (ingest/mapping/live), auth, dashboard, apps, settings
  acra.go, stacktrace.go, retrace.go, store.go   ACRA parsing, fingerprinting, R8 retrace, storage
  auth.go, crypto.go, totp.go, ratelimit.go      security
  updater.go            release checks + update requests
  html.go, layout.go, components.go              server-rendered HTML
  *_test.go             tests
public/                 CSS, JS, SVG icons (embedded; no framework, strict CSP)
deploy/                 systemd unit, Caddyfiles, Docker Compose
scripts/install.sh      one-command VPS installer + `crashdash` helper + updater
.github/workflows/      test → build → release on every push
```

</details>

---

## 🔐 Security & design notes

<details>
<summary><b>Security</b></summary>

<br>

- **Passwords** use argon2id (64 MiB, t=3). There is no sign-up page; the single owner is created on the server.
- **Ingest keys, upload tokens and recovery codes** are random (≥80-bit) and stored as SHA-256 hashes — slow hashing adds nothing for random secrets and keeps ingest fast. Comparison is constant-time, and unknown app IDs are checked against a dummy hash so timing doesn't reveal which IDs exist.
- **TOTP** (RFC 6238) is implemented directly and tested against the RFC vectors. ±1 step for clock drift, and **a used code can't be reused**. The secret is AES-256-GCM-encrypted with `ENCRYPTION_KEY`.
- **Sessions** store only the SHA-256 of the cookie, so a leaked DB can't hijack them. Cookie `__Host-sid`, new ID at each login step, 30 min idle / 24 h absolute limit, 10 min for half-finished logins. The live stream doesn't keep a session alive.
- **CSRF**: per-session token in every form + double-submit cookie on login + `Sec-Fetch-Site`/`Origin` check + `SameSite=Strict`.
- **Lockout**: 5 failures lock the account for 15 min, plus 10 attempts / 15 min per IP. Locked accounts get the same answer whether the password is right or not.
- **Headers**: strict CSP (`script-src 'self'`, no inline scripts or styles), HSTS on https, `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer`.
- **Logging**: start-up, jobs and errors only. Requests, report bodies, headers and credentials are never logged; security events go to the audit log.
- **Gzip bombs**: the size limit also applies after decompression.
- **Privacy**: the ACRA installation ID is stored only as a hash (used to count distinct users).
- **systemd hardening** (installer): `NoNewPrivileges`, `ProtectSystem=strict`, `PrivateTmp`, and the app can only write its data folder.
- **Updates**: the web app never runs anything as root — it can only drop a version number in a file. The root-side updater accepts only a newer `vX.Y.Z` from the configured repository, verifies the release's SHA-256 checksum, backs up first and rolls back if the new version fails its health check.

</details>

<details>
<summary><b>Crash handling</b></summary>

<br>

- **Fingerprint** = root-cause exception class (innermost "Caused by") + top 3 frames from the app's own package (class + method, no line numbers). Lambda / anonymous-class suffixes (`$1`, `$$ExternalSyntheticLambda3`) are normalized.
- **Obfuscated builds**: when the mapping for a version is already uploaded, the trace is deobfuscated *before* fingerprinting, so one bug stays one issue across builds. The original trace is always kept.
- **Regressions**: resolving an issue remembers the newest known version. A crash from a *newer* version reopens it as "regressed"; old versions still in use don't.
- **Duplicates**: a resent report with a known `REPORT_ID` is acknowledged but not stored twice.
- **Package suffixes** like `com.example.app.debug` are accepted for `com.example.app`.
- **Retention** deletes old reports but keeps issue counts, user counts and version lists. The audit log is kept for 1 year.
- **Times** are stored in UTC and shown in your browser's time zone.

</details>

---

## 📄 License

[MIT](LICENSE) — free to use, modify and self-host.
