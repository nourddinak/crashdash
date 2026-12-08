import crypto from 'node:crypto';
import type { FastifyInstance, FastifyRequest } from 'fastify';
import { audit } from '../audit.js';
import { deleteMapping } from '../crash/mappings.js';
import { dailySeries, getApp, hourlyCounts, kpis } from '../queries.js';
import { randomToken, sha256Hex } from '../security/crypto.js';
import { requireFull, type Ctx } from '../server.js';
import { agentPrompt } from '../views/agentPrompt.js';
import { appAvatar, card, chart, csrfField, empty, icon, iconPost, pager, pctDelta, sparkline, stat, statusBadge, tip } from '../views/components.js';
import { html, qs, time, type Html } from '../views/html.js';
import { issueTitle, render } from './dashboard.js';

const PACKAGE_RE = /^[a-zA-Z][a-zA-Z0-9_]*(\.[a-zA-Z][a-zA-Z0-9_]*)+$/;
const PAGE = 50;

function validName(s: unknown): string | null {
  const v = String(s ?? '').trim();
  return v.length >= 1 && v.length <= 100 ? v : null;
}

function validPackage(s: unknown): string | null {
  const v = String(s ?? '').trim();
  return v.length <= 255 && PACKAGE_RE.test(v) ? v : null;
}

function appForm(csrf: string, action: string, values: { name?: string; package_name?: string }, submit: string, error?: string): Html {
  return html`<form method="post" action="${action}" class="stack">
    ${csrfField(csrf)}
    ${error ? html`<div class="flash error">${icon('alert')}<span>${error}</span></div>` : ''}
    <label><span>${icon('box')}Name</span><input name="name" required maxlength="100" placeholder="My App" value="${values.name ?? ''}" /></label>
    <label><span>${icon('code')}Package ${tip('The applicationId from build.gradle, e.g. com.example.myapp. Debug suffixes like .debug are accepted automatically.')}</span>
      <input name="package_name" class="mono" required maxlength="255" placeholder="com.example.myapp" value="${values.package_name ?? ''}" /></label>
    <button type="submit" class="btn primary">${icon('check')}${submit}</button>
  </form>`;
}

function secretRow(id: string, ic: string, label: string, value: string, hint: string): Html {
  return html`<div class="secret-row">
    <span class="secret-label">${icon(ic)}${label}${tip(hint)}</span>
    <code id="${id}" class="mono">${value}</code>
    <button type="button" class="icon-btn copy" data-copy="${id}" title="Copy" aria-label="Copy ${label}">${icon('copy')}</button>
  </div>`;
}

function secretsPage(ctx: Ctx, appId: string, name: string, pkg: string, ingestKey: string, uploadToken: string): Html {
  const prompt = agentPrompt({
    siteUrl: ctx.config.publicUrl,
    appName: name,
    packageName: pkg,
    appId,
    ingestKey,
    uploadToken,
    retentionDays: ctx.config.retentionDays,
  });
  return html`
    <div class="page-head">
      <div class="ph-main"><div class="ph-title">${appAvatar(appId, name, 'lg')}<div><h1>${name}</h1><span class="muted mono small">${pkg}</span></div></div></div>
      <div class="ph-actions"><a class="btn" href="/apps/${appId}">Open app${icon('chevron-right')}</a></div>
    </div>
    <div class="flash error">${icon('lock')}<span><b>Shown once.</b> Copy now — lost keys can only be rotated.</span></div>
    ${card({
      title: 'Keys',
      ic: 'key',
      body: html`${secretRow('s-app', 'box', 'App ID', appId, 'HTTP Basic login for ingest and mapping upload')}
        ${secretRow('s-ingest', 'zap', 'Ingest key', ingestKey, 'Can only SEND crash reports. Ends up inside the APK, so treat as public-ish.')}
        ${secretRow('s-upload', 'upload', 'Upload token', uploadToken, 'Uploads mapping.txt files. Secret: local.properties or a CI secret, never git.')}`,
    })}
    ${card({
      title: 'Agent setup prompt',
      ic: 'sparkle',
      tip: 'Paste into an AI coding agent (e.g. Claude Code) running inside the Android project. It adds ACRA, the settings switch, custom data, optional Crashlytics and mapping upload.',
      actions: html`<button type="button" class="btn primary copy" data-copy="agent-prompt">${icon('copy')}Copy prompt</button>`,
      body: html`<textarea id="agent-prompt" class="prompt" readonly rows="18">${prompt}</textarea>`,
    })}`;
}

function keyPair() {
  const ingestKey = randomToken(32);
  const uploadToken = randomToken(32);
  return { ingestKey, uploadToken, ingestHash: sha256Hex(ingestKey), uploadHash: sha256Hex(uploadToken) };
}

function appIdParam(req: FastifyRequest): string {
  return String((req.params as { id: string }).id);
}

export function appRoutes(ctx: Ctx) {
  const { db } = ctx;
  return async function (app: FastifyInstance) {
    app.addHook('preHandler', requireFull);

    const newAppPage = (csrf: string, values = {}, error?: string) => html`<div class="narrow">${card({
      title: 'Add app',
      ic: 'plus',
      body: html`<div class="steps">
          <span class="step on">${icon('box')}Details</span>${icon('chevron-right', 'sep')}
          <span class="step">${icon('key')}Keys</span>${icon('chevron-right', 'sep')}
          <span class="step">${icon('sparkle')}Agent prompt</span>
        </div>
        ${appForm(csrf, '/apps', values, 'Create app', error)}`,
    })}</div>`;

    app.get('/apps/new', async (req, reply) =>
      render(req, reply, { title: 'Add app', active: 'new', body: newAppPage(req.session!.csrf_token) }),
    );

    app.post('/apps', async (req, reply) => {
      const b = req.body as Record<string, string>;
      const name = validName(b.name);
      const pkg = validPackage(b.package_name);
      if (!name || !pkg) {
        return render(req, reply.code(400), {
          title: 'Add app',
          active: 'new',
          body: newAppPage(req.session!.csrf_token, b, 'Enter a name and a valid package name like com.example.app.'),
        });
      }
      const id = crypto.randomBytes(8).toString('hex');
      const k = keyPair();
      db.prepare(
        'INSERT INTO apps (id, name, package_name, ingest_key_hash, upload_token_hash, created_at) VALUES (?, ?, ?, ?, ?, ?)',
      ).run(id, name, pkg, k.ingestHash, k.uploadHash, Date.now());
      audit(db, 'app.created', req.ip, { app: id, name, package: pkg });
      return render(req, reply, { title: 'App created', active: id, body: secretsPage(ctx, id, name, pkg, k.ingestKey, k.uploadToken) });
    });

    app.get('/apps/:id', async (req, reply) => {
      const a = getApp(db, appIdParam(req));
      if (!a) return reply.callNotFound();
      const q = req.query as Record<string, string | undefined>;
      const status = ['open', 'resolved', 'ignored', 'all'].includes(q.status ?? '') ? q.status! : 'open';
      const sort = ['newest', 'events', 'users'].includes(q.sort ?? '') ? q.sort! : 'newest';
      const version = q.version && /^\d+$/.test(q.version) ? Number(q.version) : null;
      const android = q.android ? q.android.slice(0, 20) : null;
      const dev = q.device ? q.device.slice(0, 100) : null;
      const search = q.q ? q.q.trim().slice(0, 100) : '';
      const tzo = Number.isInteger(Number(q.tzo)) ? Math.max(-900, Math.min(900, Number(q.tzo))) : 0;
      const day = (s?: string) => (s && /^\d{4}-\d{2}-\d{2}$/.test(s) ? Date.parse(s + 'T00:00:00Z') - tzo * 60_000 : null);
      const from = day(q.from);
      const toStart = day(q.to);
      const to = toStart !== null ? toStart + 24 * 3600_000 : null;
      const page = Math.max(1, Number(q.page) || 1);
      const like = (s: string) => '%' + s.replace(/[\\%_]/g, (c) => '\\' + c) + '%';

      // Everything except status, so the status tabs can show counts.
      const where: string[] = ['i.app_id = ?'];
      const args: (string | number)[] = [a.id];
      if (search) {
        where.push("i.title LIKE ? ESCAPE '\\'");
        args.push(like(search));
      }
      if (version !== null) {
        where.push('EXISTS (SELECT 1 FROM issue_versions v WHERE v.issue_id = i.id AND v.version_code = ?)');
        args.push(version);
      }
      const rconds: string[] = [];
      if (android) {
        rconds.push('r.android_version = ?');
        args.push(android);
      }
      if (dev) {
        rconds.push("(COALESCE(r.brand,'') || ' ' || COALESCE(r.model,'')) LIKE ? ESCAPE '\\'");
        args.push(like(dev));
      }
      if (from !== null) {
        rconds.push('r.received_at >= ?');
        args.push(from);
      }
      if (to !== null) {
        rconds.push('r.received_at < ?');
        args.push(to);
      }
      if (rconds.length) where.push(`EXISTS (SELECT 1 FROM reports r WHERE r.issue_id = i.id AND ${rconds.join(' AND ')})`);

      const counts = db
        .prepare(`SELECT i.status AS s, count(*) AS n FROM issues i WHERE ${where.join(' AND ')} GROUP BY i.status`)
        .all(...args) as { s: string; n: number }[];
      const countOf = (s: string) => (s === 'all' ? counts.reduce((x, c) => x + c.n, 0) : (counts.find((c) => c.s === s)?.n ?? 0));

      const listWhere = status === 'all' ? where : [...where, 'i.status = ?'];
      const listArgs = status === 'all' ? args : [...args, status];
      const order = sort === 'events' ? 'i.event_count DESC' : sort === 'users' ? 'i.user_count DESC, i.event_count DESC' : 'i.last_seen DESC';
      const issues = db
        .prepare(`SELECT i.* FROM issues i WHERE ${listWhere.join(' AND ')} ORDER BY ${order}, i.id DESC LIMIT ? OFFSET ?`)
        .all(...listArgs, PAGE + 1, (page - 1) * PAGE) as {
        id: number;
        title: string;
        status: string;
        regressed: number;
        event_count: number;
        user_count: number;
        first_seen: number;
        last_seen: number;
      }[];
      const shown = issues.slice(0, PAGE);
      const sparks = dailySeries(db, 'issue_id', 14, shown.map((i) => i.id));

      const versions = db
        .prepare(
          `SELECT v.version_code, MAX(v.version_name) AS version_name FROM issue_versions v JOIN issues i ON i.id = v.issue_id
           WHERE i.app_id = ? GROUP BY v.version_code ORDER BY v.version_code DESC LIMIT 100`,
        )
        .all(a.id) as { version_code: number; version_name: string | null }[];
      const androids = db
        .prepare('SELECT DISTINCT android_version AS v FROM reports WHERE app_id = ? AND android_version IS NOT NULL ORDER BY 1 DESC LIMIT 50')
        .all(a.id) as { v: string }[];
      const devices = db
        .prepare(`SELECT DISTINCT trim(COALESCE(brand,'') || ' ' || COALESCE(model,'')) AS v FROM reports WHERE app_id = ? ORDER BY 1 LIMIT 200`)
        .all(a.id) as { v: string }[];

      const keep = { q: search, sort, version: q.version, android: q.android, device: q.device, from: q.from, to: q.to, tzo: q.tzo };
      const filterQs = qs({ ...keep, status });
      const activeFilters = [version !== null, !!android, !!dev, from !== null, to !== null].filter(Boolean).length;
      const sel = (cur: string | undefined | null, val: string) => (cur === val ? html` selected` : '');
      const k = kpis(db, a.id);
      const tabs: [string, string][] = [
        ['open', 'alert'],
        ['resolved', 'check-circle'],
        ['ignored', 'eye-off'],
        ['all', 'list'],
      ];

      return render(req, reply, {
        title: a.name,
        active: a.id,
        body: html`
          <div class="page-head">
            <div class="ph-main"><div class="ph-title">${appAvatar(a.id, a.name, 'lg')}<div>
              <h1>${a.name}${a.archived ? html` <span class="chip">${icon('archive')}archived</span>` : ''}</h1>
              <div class="chips"><span class="chip mono">${icon('code')}${a.package_name}</span>
                <span class="chip" title="Latest version seen">${icon('layers')}${a.latest_version_name ?? '—'}</span>
                <span class="chip" title="Last crash">${icon('clock')}${time(a.last_crash_at, 'relative')}</span></div>
            </div></div></div>
            <div class="ph-actions"><a class="btn" href="/apps/${a.id}/settings" title="Settings & keys">${icon('sliders')}<span class="btn-text">Settings</span></a></div>
          </div>
          <div class="stats">
            ${stat({ icon: 'activity', label: '24h', value: k.c24, delta: pctDelta(k.c24, k.prev24) })}
            ${stat({ icon: 'calendar', label: '7 days', value: k.c7, delta: pctDelta(k.c7, k.prev7) })}
            ${stat({ icon: 'alert', label: 'Open', value: k.open, tone: k.open ? 'warn' : '' })}
            ${stat({ icon: 'flag', label: 'Regressed', value: k.regressed, tone: k.regressed ? 'bad' : '' })}
            ${stat({ icon: 'users', label: 'Users 7d', value: k.users7 })}
          </div>
          ${card({ title: 'Crashes / day', ic: 'activity', tip: 'Last 30 days, your time zone', body: chart(hourlyCounts(db, 30, a.id), 'chart-app') })}
          <section class="card">
            <div class="toolbar">
              <nav class="tabs">${tabs.map(
                ([s, ic]) => html`<a href="/apps/${a.id}${qs({ ...keep, status: s })}" class="tab${status === s ? ' on' : ''}">${icon(ic)}${s}<span class="count">${countOf(s)}</span></a>`,
              )}</nav>
              <form method="get" action="/apps/${a.id}" class="search">
                ${Object.entries({ ...keep, q: undefined, status }).map(([n, v]) => (v ? html`<input type="hidden" name="${n}" value="${v}" />` : ''))}
                ${icon('search')}<input name="q" value="${search}" placeholder="Search issues…  ( / )" data-hotkey="/" />
              </form>
            </div>
            <details class="filters-box"${activeFilters ? html` open` : ''}>
              <summary class="btn ghost sm">${icon('filter')}Filters${activeFilters ? html`<span class="count">${activeFilters}</span>` : ''}</summary>
              <form method="get" action="/apps/${a.id}" class="filters">
                <input type="hidden" name="tzo" value="" data-tzo />
                <input type="hidden" name="status" value="${status}" />
                ${search ? html`<input type="hidden" name="q" value="${search}" />` : ''}
                <label><span>${icon('layers')}Version</span><select name="version"><option value="">any</option>
                  ${versions.map((v) => html`<option value="${v.version_code}"${sel(q.version, String(v.version_code))}>${v.version_name ?? ''} (${v.version_code})</option>`)}
                </select></label>
                <label><span>${icon('cpu')}Android</span><select name="android"><option value="">any</option>
                  ${androids.map((v) => html`<option value="${v.v}"${sel(q.android, v.v)}>${v.v}</option>`)}
                </select></label>
                <label><span>${icon('phone')}Device</span><input name="device" list="devices" value="${q.device ?? ''}" maxlength="100" placeholder="any" /></label>
                <datalist id="devices">${devices.map((d) => html`<option value="${d.v}"></option>`)}</datalist>
                <label><span>${icon('calendar')}From</span><input type="date" name="from" value="${q.from ?? ''}" /></label>
                <label><span>${icon('calendar')}To</span><input type="date" name="to" value="${q.to ?? ''}" /></label>
                <label><span>${icon('sort')}Sort</span><select name="sort">
                  <option value="newest"${sel(sort, 'newest')}>Newest</option>
                  <option value="events"${sel(sort, 'events')}>Most events</option>
                  <option value="users"${sel(sort, 'users')}>Most users</option>
                </select></label>
                <button type="submit" class="btn primary">${icon('check')}Apply</button>
                <a class="btn ghost" href="/apps/${a.id}${qs({ status })}">${icon('x')}Clear</a>
              </form>
            </details>
            ${shown.length
              ? html`<table class="list issues">
                  <thead><tr><th>Issue</th><th class="hide-sm">14 days</th><th class="num" title="Events">${icon('activity')}</th><th class="num" title="Users">${icon('users')}</th><th title="Last seen">${icon('clock')}</th></tr></thead>
                  <tbody>${shown.map(
                    (i) => html`<tr>
                      <td>${issueTitle(i.title, `/issues/${i.id}`)}<div class="meta">${statusBadge(i.status, i.regressed)} <span title="First seen">${icon('sparkle')}${time(i.first_seen, 'relative')}</span></div></td>
                      <td class="hide-sm spark-cell">${sparkline(sparks.get(String(i.id)) ?? [])}</td>
                      <td class="num"><b>${i.event_count}</b></td><td class="num">${i.user_count}</td>
                      <td class="nowrap">${time(i.last_seen, 'relative')}</td>
                    </tr>`,
                  )}</tbody></table>
                  ${pager(`/apps/${a.id}${filterQs}`, page, issues.length > PAGE)}`
              : empty(status === 'open' ? 'check-circle' : 'search', status === 'open' && !search && !activeFilters ? 'No open issues' : 'Nothing matches')}
          </section>`,
      });
    });

    app.get('/apps/:id/settings', async (req, reply) => {
      const a = getApp(db, appIdParam(req));
      if (!a) return reply.callNotFound();
      const csrf = req.session!.csrf_token;
      const maps = db
        .prepare('SELECT version_code, version_name, uploaded_at, size FROM mappings WHERE app_id = ? ORDER BY version_code DESC')
        .all(a.id) as { version_code: number; version_name: string | null; uploaded_at: number; size: number }[];
      const warn = 'Existing app builds will stop sending crash reports. Continue?';
      return render(req, reply, {
        title: 'Settings',
        active: a.id,
        crumbs: [{ label: a.name, href: `/apps/${a.id}` }],
        body: html`<div class="settings-grid">
          ${card({
            title: 'Details',
            ic: 'box',
            tip: `App ID: ${a.id}`,
            body: appForm(csrf, `/apps/${a.id}/rename`, a, 'Save'),
          })}
          ${card({
            title: 'Keys',
            ic: 'key',
            tip: 'Stored hashed — cannot be shown again. Rotating disables the old key immediately.',
            body: html`<div class="key-actions">
              <div class="key-row"><span>${icon('zap')}Ingest key ${tip('Used by the app to send reports. Rotating breaks existing builds.', 'alert')}</span>${iconPost(`/apps/${a.id}/rotate-ingest`, csrf, 'rotate', 'Rotate', '', warn)}</div>
              <div class="key-row"><span>${icon('upload')}Upload token</span>${iconPost(`/apps/${a.id}/rotate-upload`, csrf, 'rotate', 'Rotate')}</div>
              <div class="key-row"><span>${icon('sparkle')}Both + new agent prompt</span>${iconPost(`/apps/${a.id}/rotate-all`, csrf, 'rotate', 'Rotate all', '', warn)}</div>
            </div>`,
          })}
          ${card({
            title: 'Mappings',
            ic: 'upload',
            tip: 'R8/ProGuard mapping.txt files uploaded per version code. Used to deobfuscate traces.',
            body: maps.length
              ? html`<table class="list"><thead><tr><th>${icon('layers')}</th><th>${icon('clock')}</th><th class="num">${icon('database')}</th><th></th></tr></thead><tbody>
                ${maps.map(
                  (m) => html`<tr><td><b>${m.version_name ?? ''}</b> <span class="muted">${m.version_code}</span></td><td>${time(m.uploaded_at, 'relative')}</td>
                    <td class="num">${(m.size / 1024 / 1024).toFixed(1)} MB</td>
                    <td class="r">${iconPost(`/apps/${a.id}/mappings/${m.version_code}/delete`, csrf, 'trash', 'Delete', 'ghost danger icon-only', 'Delete this mapping?')}</td></tr>`,
                )}</tbody></table>`
              : empty('upload', 'No mappings yet', 'The Gradle task uploads them on release builds.'),
          })}
          ${card({
            title: 'Danger zone',
            ic: 'alert',
            cls: 'danger-card',
            body: html`<div class="key-row"><span>${icon('archive')}${a.archived ? 'Archived — new reports rejected' : 'Archive'} ${tip('Archived apps reject new reports but keep all data.')}</span>
                ${a.archived ? iconPost(`/apps/${a.id}/unarchive`, csrf, 'rotate', 'Unarchive') : iconPost(`/apps/${a.id}/archive`, csrf, 'archive', 'Archive')}</div>
              <form method="post" action="/apps/${a.id}/delete" class="stack" data-confirm="Delete ${a.name} and ALL its data forever?">
                ${csrfField(csrf)}
                <label><span>${icon('trash')}Delete forever ${tip('Removes the app with all issues, reports and mappings. Type the app name to confirm.', 'alert')}</span>
                  <input name="confirm" required autocomplete="off" placeholder="${a.name}" /></label>
                <button type="submit" class="btn danger">${icon('trash')}Delete app</button>
              </form>`,
          })}
        </div>`,
      });
    });

    app.post('/apps/:id/rename', async (req, reply) => {
      const a = getApp(db, appIdParam(req));
      if (!a) return reply.callNotFound();
      const b = req.body as Record<string, string>;
      const name = validName(b.name);
      const pkg = validPackage(b.package_name);
      if (!name || !pkg) return reply.code(400).send('Invalid name or package name');
      db.prepare('UPDATE apps SET name = ?, package_name = ? WHERE id = ?').run(name, pkg, a.id);
      audit(db, 'app.renamed', req.ip, { app: a.id, from: a.name, to: name, package: pkg });
      return reply.redirect(`/apps/${a.id}/settings`, 303);
    });

    for (const [action, archived] of [
      ['archive', 1],
      ['unarchive', 0],
    ] as const) {
      app.post(`/apps/:id/${action}`, async (req, reply) => {
        const a = getApp(db, appIdParam(req));
        if (!a) return reply.callNotFound();
        db.prepare('UPDATE apps SET archived = ? WHERE id = ?').run(archived, a.id);
        audit(db, `app.${action}d`, req.ip, { app: a.id });
        return reply.redirect(`/apps/${a.id}/settings`, 303);
      });
    }

    app.post('/apps/:id/delete', async (req, reply) => {
      const a = getApp(db, appIdParam(req));
      if (!a) return reply.callNotFound();
      if (String((req.body as Record<string, string>).confirm ?? '').trim() !== a.name) {
        return render(req, reply.code(400), {
          title: 'Not deleted',
          active: a.id,
          body: empty('alert', 'Name did not match — nothing deleted', html`<a class="btn" href="/apps/${a.id}/settings">${icon('chevron-left')}Back</a>`),
        });
      }
      db.prepare('DELETE FROM apps WHERE id = ?').run(a.id); // cascades to issues, reports, mappings
      audit(db, 'app.deleted', req.ip, { app: a.id, name: a.name });
      return reply.redirect('/', 303);
    });

    const oneSecret = (a: { id: string; name: string }, label: string, ic: string, value: string, hint: string) =>
      html`<div class="narrow">
        <div class="flash error">${icon('lock')}<span><b>Shown once.</b> The old one no longer works.</span></div>
        ${card({ title: `New ${label}`, ic, body: html`${secretRow('k', ic, label, value, hint)}<p><a class="btn ghost" href="/apps/${a.id}/settings">${icon('chevron-left')}Back</a></p>` })}
      </div>`;

    app.post('/apps/:id/rotate-ingest', async (req, reply) => {
      const a = getApp(db, appIdParam(req));
      if (!a) return reply.callNotFound();
      const key = randomToken(32);
      db.prepare('UPDATE apps SET ingest_key_hash = ? WHERE id = ?').run(sha256Hex(key), a.id);
      audit(db, 'app.ingest_key_rotated', req.ip, { app: a.id });
      return render(req, reply, {
        title: 'New ingest key',
        active: a.id,
        crumbs: [{ label: a.name, href: `/apps/${a.id}` }],
        body: oneSecret(a, 'ingest key', 'zap', key, 'Replace basicAuthPassword in the ACRA config and ship a new build.'),
      });
    });

    app.post('/apps/:id/rotate-upload', async (req, reply) => {
      const a = getApp(db, appIdParam(req));
      if (!a) return reply.callNotFound();
      const token = randomToken(32);
      db.prepare('UPDATE apps SET upload_token_hash = ? WHERE id = ?').run(sha256Hex(token), a.id);
      audit(db, 'app.upload_token_rotated', req.ip, { app: a.id });
      return render(req, reply, {
        title: 'New upload token',
        active: a.id,
        crumbs: [{ label: a.name, href: `/apps/${a.id}` }],
        body: oneSecret(a, 'upload token', 'upload', token, 'Update crash.uploadToken in local.properties (or the CRASH_UPLOAD_TOKEN CI secret).'),
      });
    });

    app.post('/apps/:id/rotate-all', async (req, reply) => {
      const a = getApp(db, appIdParam(req));
      if (!a) return reply.callNotFound();
      const k = keyPair();
      db.prepare('UPDATE apps SET ingest_key_hash = ?, upload_token_hash = ? WHERE id = ?').run(k.ingestHash, k.uploadHash, a.id);
      audit(db, 'app.ingest_key_rotated', req.ip, { app: a.id });
      audit(db, 'app.upload_token_rotated', req.ip, { app: a.id });
      return render(req, reply, { title: 'New keys', active: a.id, body: secretsPage(ctx, a.id, a.name, a.package_name, k.ingestKey, k.uploadToken) });
    });

    app.post('/apps/:id/mappings/:vc/delete', async (req, reply) => {
      const a = getApp(db, appIdParam(req));
      const vc = Number((req.params as { vc: string }).vc);
      if (!a || !Number.isInteger(vc)) return reply.callNotFound();
      deleteMapping(db, a.id, vc);
      audit(db, 'mapping.deleted', req.ip, { app: a.id, versionCode: vc });
      return reply.redirect(`/apps/${a.id}/settings`, 303);
    });
  };
}
