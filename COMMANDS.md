# 🧰 CrashDash commands

Every command for running CrashDash on your server. The installer adds the `crashdash` command; run
`crashdash help` on the server to see the short list.

**Contents**

- [Info](#info) — `status` · `url` · `version` · `logs`
- [Service](#service) — `start` · `stop` · `restart`
- [Settings](#settings) — `config`
- [Updates](#updates) — `update` · `rollback`
- [Backups](#backups) — `backup` · `backups` · `restore`
- [Account](#account) — `create-admin` · `reset-password` · `reset-2fa` · `unlock`
- [Testing](#testing) — `send-test`
- [Install & uninstall](#install--uninstall) — installer options
- [The binary itself](#the-binary-itself) — for manual installs, Docker and development
- [Files & folders](#files--folders)

> [!NOTE]
> Commands marked **sudo** change the server or read private data; run them with `sudo`.
> If you forget, CrashDash tells you: `Run with sudo: sudo crashdash <command>`.

---

## Info

### `crashdash status`

Service state, health check (with the running version), dashboard URL and installed version.

```bash
crashdash status
```

### `crashdash url`

Prints the dashboard address (`PUBLIC_URL`).

```bash
crashdash url
```

### `crashdash version`

Prints the installed version, e.g. `v1.0.5`.

```bash
crashdash version
```

### `crashdash logs [N]`

Follows the live log, starting with the last `N` lines (default 100). Press `Ctrl+C` to stop.

```bash
crashdash logs
```

```bash
crashdash logs 500
```

> If it says you have no permission to read the journal, use `sudo crashdash logs`.

---

## Service

### `crashdash start` · `stop` — sudo

Starts or stops the CrashDash service.

```bash
sudo crashdash stop
```

```bash
sudo crashdash start
```

### `crashdash restart` — sudo

Restarts the service, waits, and checks it is healthy (`Restarted ✓`, or tells you to check the logs).

```bash
sudo crashdash restart
```

---

## Settings

### `crashdash config` — sudo

Opens `/etc/crashdash/crashdash.env` in your editor (`$EDITOR`, default `nano`). Restart afterwards to apply.
All options are listed in the [README](README.md#%EF%B8%8F-configuration) and in `/opt/crashdash/.env.example`.

```bash
sudo crashdash config
```

```bash
sudo crashdash restart
```

> [!WARNING]
> Never change `ENCRYPTION_KEY` — it encrypts the 2FA secrets. Keep a copy of this file with your backups.

---

## Updates

You can also update with one click in the dashboard: **Settings → Updates**.

### `crashdash update` — sudo

Installs the latest GitHub release:
download → verify SHA-256 → check the version → back up the database → swap the binary (the old one is kept)
→ restart → health check. If the new version isn't healthy within 30 seconds, it **rolls back automatically**.

```bash
sudo crashdash update
```

### `crashdash update vX.Y.Z` — sudo

Installs one specific release. Also works to go back to an older version.

```bash
sudo crashdash update v1.0.3
```

### `crashdash rollback` — sudo

Switches back to the previously installed version and restarts. Running it again switches forward again.

```bash
sudo crashdash rollback
```

<details>
<summary>Internal: <code>crashdash update --from-request</code></summary>

<br>

Used by the `crashdash-update` systemd service when you click **Update** in the dashboard. It reads the requested
version from `/var/lib/crashdash/update/request` and only installs a **newer** `vX.Y.Z`. You never need to run it
yourself.

</details>

---

## Backups

A backup runs automatically every night (after `BACKUP_HOUR`, default 3:00) and the newest 14 are kept.
One backup file contains everything, mapping files included.

### `crashdash backup` — sudo

Takes a backup now. Safe while CrashDash is running.

```bash
sudo crashdash backup
```

### `crashdash backups` — sudo

Lists the backups with size and date.

```bash
sudo crashdash backups
```

### `crashdash restore FILE` — sudo

Replaces the database with a backup. Asks for confirmation first and keeps the current database as
`crashdash.db.before-restore-<time>`.

```bash
sudo crashdash restore /var/lib/crashdash/backups/crashdash-2026-12-01_030000.db
```

Run it without a file to see the list of backups:

```bash
sudo crashdash restore
```

**Copy backups to your own computer** (run this on your computer, not the server):

```bash
rsync -avz root@YOUR_VPS_IP:/var/lib/crashdash/backups/ ./crashdash-backups/
```

---

## Account

CrashDash has one owner account. There is no sign-up page: the account is managed from the server.

### `crashdash create-admin` — sudo

Creates the owner account (username + password, 12+ characters). 2FA is set up at the first login.

```bash
sudo crashdash create-admin
```

### `crashdash reset-password` — sudo

Sets a new password and logs out all sessions.

```bash
sudo crashdash reset-password
```

### `crashdash reset-2fa` — sudo

Lost your phone **and** your recovery codes? Removes 2FA and logs out all sessions; you scan a new QR code at
the next login.

```bash
sudo crashdash reset-2fa
```

### `crashdash unlock` — sudo

Clears a lockout after too many wrong passwords (otherwise it ends by itself after 15 minutes).

```bash
sudo crashdash unlock
```

---

## Testing

### `crashdash send-test --app ID --key KEY` — sudo

Sends a fake crash report to your own server, so you can see it arrive live without a phone.
Get the App ID and ingest key from **Add app** in the dashboard.

```bash
sudo crashdash send-test --app YOUR_APP_ID --key YOUR_INGEST_KEY --package com.example.app
```

| Option | What it does |
|---|---|
| `--app ID` | App ID (required) |
| `--key KEY` | Ingest key (required) |
| `--package NAME` | Package name, must match the app (default `com.example.app`) |
| `--count N` | Send N reports (default 1) |
| `--variant 0..3` | Pick the crash type: NullPointer, RuntimeException, IndexOutOfBounds, OutOfMemory (default random) |
| `--version N` | App version code (default 42) |
| `--gzip` | Send gzip-compressed, like ACRA does |

Send 20 random crashes:

```bash
sudo crashdash send-test --app YOUR_APP_ID --key YOUR_INGEST_KEY --package com.example.app --count 20
```

---

## Install & uninstall

### Install or re-install

Re-running is safe: it installs the latest release and keeps your settings and data.

```bash
curl -fsSL https://github.com/nourddinak/crashdash/releases/latest/download/install.sh | sudo bash -s -- --domain crash.example.com
```

| Option | What it does |
|---|---|
| `--domain NAME` | Domain pointing at this server (asked if missing) |
| `--email ADDRESS` | Contact email for Let's Encrypt |
| `--port N` | Local port for CrashDash (default: a random free port) |
| `--version vX.Y.Z` | Install a specific release (default: latest) |
| `--repo OWNER/NAME` | Download releases from another repository (your fork) |
| `--binary FILE` | Install a `crashdash` binary you already have instead of downloading |
| `--no-caddy` | Don't set up Caddy (you use your own reverse proxy) |
| `--no-firewall` | Don't open ports 80/443 in `ufw` |
| `--no-admin` | Don't ask to create the owner account now |
| `-h`, `--help` | Show the installer's help |

### `crashdash uninstall`

Prints the uninstall commands below.

```bash
sudo crashdash uninstall
```

**Uninstall** — removes CrashDash, keeps your data in `/var/lib/crashdash` and settings in `/etc/crashdash`:

```bash
curl -fsSL https://github.com/nourddinak/crashdash/releases/latest/download/install.sh | sudo bash -s -- --uninstall
```

**Uninstall and delete everything** ⚠️ data, settings, backups and the `crashdash` user:

```bash
curl -fsSL https://github.com/nourddinak/crashdash/releases/latest/download/install.sh | sudo bash -s -- --uninstall --purge
```

---

## The binary itself

The `crashdash` helper above calls the binary at `/opt/crashdash/crashdash`. Use the binary directly for
manual installs, Docker or development. Settings come from environment variables or an env file
(`--env FILE`, default `./.env`).

| Command | What it does |
|---|---|
| `crashdash [--env FILE] serve` | Run the web server (the default command) |
| `crashdash [--env FILE] create-admin` | Create the owner account |
| `crashdash [--env FILE] create-admin --reset-password` | Set a new password |
| `crashdash [--env FILE] create-admin --reset-2fa` | Remove 2FA |
| `crashdash [--env FILE] create-admin --unlock` | Clear a lockout |
| `crashdash [--env FILE] backup` | Write a backup now |
| `crashdash [--env FILE] send-test --app ID --key KEY [...]` | Send fake crashes (options as above, plus `--url URL`) |
| `crashdash [--env FILE] owner-exists` | For scripts: exit code 0 if the owner account exists |
| `crashdash version` | Print the version |
| `crashdash help` | Print the usage |

Run a command on the server as the service user:

```bash
sudo runuser -u crashdash -- /opt/crashdash/crashdash --env /etc/crashdash/crashdash.env backup
```

In development (from the project folder):

```bash
go run . serve
```

In Docker Compose:

```bash
docker compose -f deploy/docker-compose.yml run --rm -it crashdash create-admin
```

---

## Files & folders

| Path | What it is |
|---|---|
| `/opt/crashdash/crashdash` | The program |
| `/opt/crashdash/crashdash.prev` | The previous version (for `rollback`) |
| `/etc/crashdash/crashdash.env` | Settings — keep a copy with your backups |
| `/var/lib/crashdash/crashdash.db` | The database (crashes, issues, mapping files, account) |
| `/var/lib/crashdash/backups/` | Nightly backups |
| `/var/lib/crashdash/update/` | One-click update request and progress |
| `/usr/local/bin/crashdash` | This management command |
| `/etc/systemd/system/crashdash.service` | The service |
| `/etc/systemd/system/crashdash-update.path` · `.service` | The one-click updater |
| `/etc/caddy/crashdash.caddy` | The Caddy site (HTTPS for your domain) |

Useful system commands:

```bash
sudo systemctl status crashdash
```

```bash
sudo journalctl -u crashdash-update -n 50 --no-pager
```

```bash
sudo journalctl -u caddy -n 50 --no-pager
```
