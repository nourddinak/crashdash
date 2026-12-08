<div align="center">

# 🐞 CrashDash

**Your own private crash dashboard for Android apps.**<br>
Self-hosted · one command to install · automatic HTTPS · 2FA by default

![Node 22+](https://img.shields.io/badge/node-22%2B-3c873a?logo=node.js&logoColor=white)
![TypeScript](https://img.shields.io/badge/TypeScript-strict-3178c6?logo=typescript&logoColor=white)
![SQLite](https://img.shields.io/badge/SQLite-WAL-003b57?logo=sqlite&logoColor=white)
![Caddy](https://img.shields.io/badge/HTTPS-Caddy-1f88c0?logo=caddy&logoColor=white)
![ACRA](https://img.shields.io/badge/Android-ACRA-3ddc84?logo=android&logoColor=white)
![License: MIT](https://img.shields.io/badge/license-MIT-blue)

[Quick start](#-quick-start) ·
[Manage](#%EF%B8%8F-manage-your-server) ·
[Connect an app](#-connect-an-android-app) ·
[Configuration](#%EF%B8%8F-configuration) ·
[API](#-api) ·
[Backups](#-backups--restore) ·
[Troubleshooting](#-troubleshooting)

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
| 💾 **Simple ops** | One process, one SQLite file, nightly backups, data retention, health check |
| 🌗 **Light & dark** | Light by default, one click for dark |

---

## 🚀 Quick start

You need a **Ubuntu / Debian VPS** (x86_64 or arm64) and a **domain**.

### 1 · Point your domain at the server

At your DNS provider, add an **A record** — e.g. `crash.example.com → your VPS IP`. Make sure ports **80** and **443** are open.

### 2 · Run the installer on the VPS

```bash
curl -fsSL https://raw.githubusercontent.com/nourddinak/crashdash/main/scripts/install.sh | sudo bash -s -- --domain crash.example.com
```

It asks you for an owner username and password at the end.

### 3 · Open the dashboard

Go to `https://crash.example.com`, sign in, and scan the QR code with an authenticator app
(Aegis, Google Authenticator, 1Password, …). **Save the 10 recovery codes** it shows you.

**Done.** 🎉 Now [connect your first app](#-connect-an-android-app).

> [!IMPORTANT]
> **Forking it?** Replace `nourddinak` with your GitHub username in the command above
> **and** in `DEFAULT_REPO` at the top of [`scripts/install.sh`](scripts/install.sh).

<details>
<summary><b>What the installer does</b></summary>

<br>

| Step | Details |
|---|---|
| 1. Packages | Installs Node 22, Caddy, git and build tools — skips anything already installed |
| 2. Code | Downloads CrashDash to `/opt/crashdash` and builds it |
| 3. User | Creates a locked-down `crashdash` system user |
| 4. Config | Writes `/etc/crashdash/crashdash.env` with a fresh random `ENCRYPTION_KEY` |
| 5. Service | Installs a hardened systemd service on a free random port, reachable from `127.0.0.1` only |
| 6. HTTPS | Adds `/etc/caddy/crashdash.caddy` — Caddy gets the certificate automatically |
| 7. Firewall | Opens 80/443 if `ufw` is active, then checks that your DNS points here |
| 8. Account | Creates the owner account and prints your URL |

Running it again is safe: it updates the code and keeps your config and data.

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
| `--branch v1.2.0` | Install a specific branch or tag |
| `--repo <git url>` | Install from another repository |
| `--source <folder>` | Install from a local folder instead of git |
| `--uninstall` | Remove CrashDash (keeps data) — add `--purge` to delete everything |

Example with options:

```bash
curl -fsSL https://raw.githubusercontent.com/nourddinak/crashdash/main/scripts/install.sh | sudo bash -s -- --domain crash.example.com --email you@example.com
```

</details>

<details>
<summary><b>No GitHub? Install from a folder</b></summary>

<br>

Copy the project to the server:

```bash
scp -r crashdash root@YOUR_VPS_IP:/root/
```

Then on the server:

```bash
sudo bash /root/crashdash/scripts/install.sh --domain crash.example.com
```

</details>

---

## 🛠️ Manage your server

The installer adds one command, `crashdash`, for everything:

| Command | What it does |
|---|---|
| `crashdash status` | Service status + health check |
| `crashdash logs` | Follow the live logs |
| `crashdash restart` · `start` · `stop` | Control the service |
| `crashdash url` · `version` | Show the dashboard URL / installed version |
| `sudo crashdash update` | Backup → pull → rebuild → restart, **auto-rollback** if the new version is unhealthy |
| `sudo crashdash config` | Edit settings, then restart |
| `sudo crashdash backup` | Take a backup now |
| `sudo crashdash backups` | List backups |
| `sudo crashdash restore FILE` | Restore a backup (keeps a copy of the current DB) |
| `sudo crashdash create-admin` | Create the owner account |
| `sudo crashdash reset-password` | Set a new password |
| `sudo crashdash reset-2fa` | Lost your phone *and* recovery codes |
| `sudo crashdash unlock` | Clear a login lockout |
| `sudo crashdash send-test` | Send a fake crash to see it arrive live |

**Update to the latest version**

```bash
sudo crashdash update
```

**Uninstall** (keeps your data in `/var/lib/crashdash`)

```bash
sudo bash /opt/crashdash/scripts/install.sh --uninstall
```

**Uninstall and delete everything** ⚠️

```bash
sudo bash /opt/crashdash/scripts/install.sh --uninstall --purge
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

---

## 🔌 API

| Endpoint | Auth (HTTP Basic) | Body |
|---|---|---|
| `POST /api/ingest/acra` | App ID : ingest key | ACRA `ReportFormat.JSON`, optional `Content-Encoding: gzip` |
| `POST /api/mapping?versionCode=N&versionName=X` | App ID : upload token | Raw `mapping.txt`, optional gzip |
| `GET /healthz` | — | Returns `{"ok":true}` |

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
docker compose -f deploy/docker-compose.yml run --rm -it crashdash node dist/cli/create-admin.js
```

Data is stored in `./data` on the host. To update, `git pull` and run step 3 again.

</details>

<details>
<summary><b>🔧 Manual install (systemd + Caddy)</b></summary>

<br>

Requires Node 22+ and [Caddy](https://caddyserver.com/docs/install).

```bash
sudo useradd --system --home /opt/crashdash --shell /usr/sbin/nologin crashdash
sudo git clone https://github.com/nourddinak/crashdash.git /opt/crashdash
cd /opt/crashdash
sudo npm ci && sudo npm run build
sudo cp .env.example .env && sudo chmod 600 .env
sudo mkdir -p data && sudo chown -R crashdash:crashdash data .env
```

Edit `.env`: set `PUBLIC_URL` and paste the output of `openssl rand -base64 32` into `ENCRYPTION_KEY`.

```bash
sudo nano .env
```

Create the owner account:

```bash
sudo -u crashdash npm run create-admin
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

Account recovery in a manual install: `npm run create-admin -- --reset-password` · `--reset-2fa` · `--unlock`.

</details>

---

## 👩‍💻 Development

```bash
npm install
```

```bash
cp .env.example .env
```

In `.env` set `ENCRYPTION_KEY`, `PUBLIC_URL=http://localhost:3000` and `COOKIE_SECURE=false`, then:

```bash
npm run dev
```

| Script | What it does |
|---|---|
| `npm run dev` | Start with auto-reload on http://localhost:3000 |
| `npm test` | Run the test suite (auth/2FA, CSRF, ingest, grouping, regressions, retrace) |
| `npm run typecheck` | Type-check without building |
| `npm run build` | Compile to `dist/` |
| `npm run create-admin` | Create / reset the owner account |
| `npm run send-test-report -- --app ID --key KEY --package com.example.app` | Send fake crashes (`--count`, `--gzip`, `--version`, `--variant 0..3`, `--url`) |
| `npm run backup` | Take a backup |

<details>
<summary><b>Project layout</b></summary>

<br>

```
src/
  index.ts          start-up: config, DB, server, nightly jobs
  server.ts         Fastify app, security headers, CSRF, sessions
  routes/           api (ingest/mapping), auth, dashboard, apps, settings, live (SSE)
  crash/            ACRA parsing, fingerprinting, R8 retrace, storage
  security/         crypto, TOTP, rate limits, auth
  views/            server-rendered HTML + components
  cli/              create-admin, backup, send-test-report
public/             CSS, JS, SVG icons (no framework, strict CSP)
deploy/             systemd unit, Caddyfiles, Docker Compose
scripts/install.sh  one-command VPS installer + `crashdash` helper
test/               node:test suite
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
- **Logging**: only method / URL / status. Report bodies, headers and credentials are never logged.
- **Gzip bombs**: the size limit also applies after decompression.
- **Privacy**: the ACRA installation ID is stored only as a hash (used to count distinct users).
- **systemd hardening** (installer): `NoNewPrivileges`, `ProtectSystem=strict`, `PrivateTmp`, and the app can only write its data folder.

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
