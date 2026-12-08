import type { FastifyInstance, FastifyReply, FastifyRequest } from 'fastify';
import { deobfuscate } from '../crash/mappings.js';
import { setIssueStatus, type IssueRow } from '../crash/store.js';
import {
  appsWithStats,
  dailySeries,
  dailyTotals,
  getApp,
  hourlyCounts,
  kpis,
  latestCrashes,
  sidebarApps,
  topIssues,
  type FeedRow,
} from '../queries.js';
import { requireFull, type Ctx } from '../server.js';
import {
  appAvatar,
  breakdown,
  card,
  chart,
  csrfField,
  device,
  empty,
  icon,
  iconPost,
  pager,
  pctDelta,
  sparkline,
  stat,
  statusBadge,
  tip,
} from '../views/components.js';
import { html, time, type Html } from '../views/html.js';
import { layout, type LayoutOpts } from '../views/layout.js';

export function render(req: FastifyRequest, reply: FastifyReply, o: Omit<LayoutOpts, 'csrf' | 'sidebar'>) {
  return reply.type('text/html').send(layout({ ...o, csrf: req.session!.csrf_token, sidebar: sidebarApps(req.server.db) }));
}

export interface ReportRow {
  id: number;
  app_id: string;
  issue_id: number;
  report_id: string | null;
  received_at: number;
  crash_at: number | null;
  version_code: number | null;
  version_name: string | null;
  android_version: string | null;
  brand: string | null;
  model: string | null;
  thread: string | null;
  foreground: number | null;
  install_hash: string | null;
  is_silent: number | null;
  stack_trace: string;
  custom_data: string;
}

/** Splits "pkg.SomeException: message" into class + message for nicer titles. */
export function splitTitle(title: string): { cls: string; short: string; msg: string } {
  const i = title.indexOf(': ');
  const cls = i > 0 ? title.slice(0, i) : title;
  return { cls, short: cls.slice(cls.lastIndexOf('.') + 1), msg: i > 0 ? title.slice(i + 2) : '' };
}

export function issueTitle(title: string, href?: string): Html {
  const t = splitTitle(title);
  const inner = html`<span class="ex" title="${t.cls}">${t.short}</span>${t.msg ? html`<span class="msg">${t.msg}</span>` : ''}`;
  return href ? html`<a class="issue-link" href="${href}">${inner}</a>` : html`<span class="issue-link">${inner}</span>`;
}

function traceBlock(ctx: Ctx, r: ReportRow): Html {
  const deob = deobfuscate(ctx.db, r.app_id, r.version_code, r.stack_trace);
  const id = `trace-${r.id}`;
  const tools = html`<div class="trace-tools">
    ${deob
      ? html`<span class="chip ok">${icon('check')}Deobfuscated</span>`
      : html`<span class="chip">${icon('code')}Raw ${tip(`No mapping uploaded for version code ${r.version_code ?? '?'}`)}</span>`}
    <button type="button" class="btn ghost sm copy" data-copy="${id}" title="Copy stack trace">${icon('copy')}<span class="btn-text">Copy</span></button>
  </div>`;
  return html`${tools}<pre class="trace" id="${id}">${highlightTrace(deob ?? r.stack_trace)}</pre>
    ${deob ? html`<details class="orig"><summary>${icon('eye-off')}Original (obfuscated)</summary><pre class="trace">${r.stack_trace}</pre></details>` : ''}`;
}

/** Light highlighting: exception headers and "at" frames get classes. Text stays escaped. */
function highlightTrace(text: string): Html {
  return html`${text.split('\n').map((line) => {
    if (/^\s*at /.test(line)) {
      const m = /^(\s*at )([^(]+)(\(.*\))?$/.exec(line);
      if (m) return html`<span class="fr">${m[1]}<b>${m[2]}</b><i>${m[3] ?? ''}</i></span>\n`;
    }
    if (/^\s*\.\.\. \d+ more/.test(line)) return html`<span class="more">${line}</span>\n`;
    return html`<span class="hd">${line}</span>\n`;
  })}`;
}

export function feedList(rows: FeedRow[]): Html {
  if (!rows.length) return empty('zap', 'No crashes yet', 'New crashes appear here instantly.');
  return html`<ul class="feed" id="feed">${rows.map(
    (r) => html`<li>
      ${appAvatar(r.app_id, r.app_name, 'sm')}
      <div class="feed-main">
        ${issueTitle(r.title, `/issues/${r.issue_id}`)}
        <div class="meta">${icon('phone')}${device(r.brand, r.model) || '?'} ${icon('cpu')}${r.android_version ?? '?'} ${icon('layers')}${r.version_name ?? '?'}</div>
      </div>
      ${time(r.received_at, 'relative')}
    </li>`,
  )}</ul>`;
}

const PAGE = 50;

export function dashboardRoutes(ctx: Ctx) {
  const { db } = ctx;
  return async function (app: FastifyInstance) {
    app.addHook('preHandler', requireFull);

    app.get('/', async (req, reply) => {
      const k = kpis(db);
      const apps = appsWithStats(db);
      const series = dailySeries(db, 'app_id', 14, apps.map((a) => a.id));
      const top = topIssues(db, 7, 8);
      const appCards = apps.length
        ? html`<div class="app-grid">${apps.map(
            (a) => html`<a class="app-card${a.archived ? ' dim' : ''}" href="/apps/${a.id}">
              <div class="app-card-head">${appAvatar(a.id, a.name)}<div><strong>${a.name}</strong><span class="muted small mono">${a.package_name}</span></div>
                ${a.archived ? html`<span class="chip">${icon('archive')}</span>` : ''}</div>
              ${sparkline(series.get(a.id) ?? [])}
              <div class="app-card-stats">
                <span title="Crashes 24h">${icon('activity')}<b>${a.c24}</b></span>
                <span title="Crashes 7 days">${icon('calendar')}<b>${a.c7}</b></span>
                <span title="Open issues" class="${a.open_issues ? 'hot' : ''}">${icon('alert')}<b>${a.open_issues}</b></span>
                <span title="Latest version">${icon('layers')}${a.latest_version_name ?? '—'}</span>
              </div>
              <div class="muted small">${icon('clock')} ${time(a.last_crash_at, 'relative')}</div>
            </a>`,
          )}<a class="app-card add" href="/apps/new">${icon('plus', 'big')}<span>Add app</span></a></div>`
        : empty('box', 'No apps yet', html`<a class="btn primary" href="/apps/new">${icon('plus')}Add your first app</a>`);

      return render(req, reply, {
        title: 'Overview',
        active: 'overview',
        body: html`
          <div class="stats">
            ${stat({ icon: 'activity', label: 'Crashes 24h', value: k.c24, delta: pctDelta(k.c24, k.prev24), spark: dailyTotals(db, 14), hint: 'Change vs the 24 hours before' })}
            ${stat({ icon: 'calendar', label: 'Crashes 7d', value: k.c7, delta: pctDelta(k.c7, k.prev7), hint: 'Change vs the 7 days before' })}
            ${stat({ icon: 'alert', label: 'Open issues', value: k.open, tone: k.open ? 'warn' : '' })}
            ${stat({ icon: 'flag', label: 'Regressed', value: k.regressed, tone: k.regressed ? 'bad' : '', hint: 'Resolved issues that came back in a newer version' })}
            ${stat({ icon: 'sparkle', label: 'New issues 7d', value: k.new7 })}
            ${stat({ icon: 'users', label: 'Users hit 7d', value: k.users7, hint: 'Distinct installations that crashed' })}
          </div>
          ${card({ title: 'Crashes / day', ic: 'activity', tip: 'Last 30 days, in your time zone', body: chart(hourlyCounts(db, 30)) })}
          <div class="cols">
            <div>${card({ title: 'Apps', ic: 'grid', actions: html`<a class="btn ghost sm" href="/apps/new">${icon('plus')}<span class="btn-text">Add</span></a>`, body: appCards })}</div>
            <div>
              ${card({
                title: 'Top issues',
                ic: 'trend-up',
                tip: 'Most events in the last 7 days',
                body: top.length
                  ? html`<ol class="top-list">${top.map(
                      (t) => html`<li>${appAvatar(t.app_id, t.app_name, 'sm')}<div class="feed-main">${issueTitle(t.title, `/issues/${t.id}`)}
                        <div class="meta">${statusBadge(t.status, t.regressed)} ${icon('users')}${t.user_count}</div></div><span class="pill">${t.recent}</span></li>`,
                    )}</ol>`
                  : empty('check-circle', 'Nothing this week'),
              })}
              ${card({ title: 'Live feed', ic: 'zap', tip: 'Updates instantly as crashes arrive', body: feedList(latestCrashes(db, 20)) })}
            </div>
          </div>`,
      });
    });

    app.get('/issues/:id', async (req, reply) => {
      const id = Number((req.params as { id: string }).id);
      const issue = db.prepare('SELECT * FROM issues WHERE id = ?').get(id) as IssueRow | undefined;
      if (!issue) return reply.callNotFound();
      const a = getApp(db, issue.app_id)!;
      const page = Math.max(1, Number((req.query as Record<string, string>).page) || 1);
      const latest = db.prepare('SELECT * FROM reports WHERE issue_id = ? ORDER BY received_at DESC, id DESC LIMIT 1').get(id) as
        | ReportRow
        | undefined;
      const events = db
        .prepare('SELECT * FROM reports WHERE issue_id = ? ORDER BY received_at DESC, id DESC LIMIT ? OFFSET ?')
        .all(id, PAGE + 1, (page - 1) * PAGE) as ReportRow[];
      const stored = (db.prepare('SELECT count(*) AS n FROM reports WHERE issue_id = ?').get(id) as { n: number }).n;
      const versions = db
        .prepare('SELECT version_code, version_name, count, last_seen FROM issue_versions WHERE issue_id = ? ORDER BY version_code DESC')
        .all(id) as { version_code: number; version_name: string | null; count: number; last_seen: number }[];
      const group = (col: string) =>
        db
          .prepare(`SELECT ${col} AS label, count(*) AS count FROM reports WHERE issue_id = ? GROUP BY label ORDER BY count DESC LIMIT 6`)
          .all(id) as { label: string; count: number }[];
      const custom = db
        .prepare(
          `SELECT j.key AS k, j.value AS label, count(*) AS count FROM reports r, json_each(r.custom_data) j
           WHERE r.issue_id = ? GROUP BY j.key, j.value ORDER BY j.key, count DESC`,
        )
        .all(id) as { k: string; label: string; count: number }[];
      const customByKey = new Map<string, { label: string; count: number }[]>();
      for (const c of custom) {
        if (['foreground', 'app_in_foreground', 'is_foreground'].includes(c.k)) continue; // shown as "Foreground"
        const list = customByKey.get(c.k) ?? [];
        if (list.length < 6) list.push({ label: String(c.label), count: c.count });
        customByKey.set(c.k, list);
      }
      const csrf = req.session!.csrf_token;
      const spark = dailySeries(db, 'issue_id', 30, [id]).get(String(id))!;
      const t = splitTitle(issue.title);
      const act = (s: string, ic: string, label: string, cls = '') =>
        issue.status === s ? '' : iconPost(`/issues/${id}/status`, csrf, ic, label, cls, '', { status: s });

      return render(req, reply, {
        title: t.short,
        active: a.id,
        crumbs: [{ label: a.name, href: `/apps/${a.id}` }],
        body: html`
          <div class="page-head">
            <div class="ph-main">
              <div class="ph-badges">${statusBadge(issue.status, issue.regressed)}<span class="chip mono" title="Exception class">${t.cls}</span></div>
              <h1 class="issue-h1">${t.msg || t.short}</h1>
            </div>
            <div class="ph-actions">
              ${act('resolved', 'check', 'Resolve', 'primary')}${act('open', 'rotate', 'Reopen')}${act('ignored', 'eye-off', 'Ignore', 'ghost')}
            </div>
          </div>
          <div class="stats">
            ${stat({ icon: 'activity', label: 'Events', value: issue.event_count, spark })}
            ${stat({ icon: 'users', label: 'Users', value: issue.user_count, hint: 'Distinct installations' })}
            ${stat({ icon: 'layers', label: 'Versions', value: versions.length, hint: versions.map((v) => v.version_name ?? v.version_code).join(', ') })}
            <div class="stat"><div class="stat-top"><span class="stat-icon">${icon('sparkle')}</span><span class="stat-label">First seen</span></div><div class="stat-value sm">${time(issue.first_seen, 'relative')}</div></div>
            <div class="stat"><div class="stat-top"><span class="stat-icon">${icon('clock')}</span><span class="stat-label">Last seen</span></div><div class="stat-value sm">${time(issue.last_seen, 'relative')}</div></div>
          </div>
          ${issue.status === 'resolved' && issue.resolved_version_code !== null
            ? html`<div class="flash ok">${icon('check-circle')}<span>Resolved at version code ${issue.resolved_version_code} — reopens on a crash from a newer version.</span></div>`
            : ''}
          ${card({ title: 'Stack trace', ic: 'terminal', tip: 'From the latest event', body: latest ? traceBlock(ctx, latest) : empty('database', 'Reports expired', 'Removed by retention; counts are kept.') })}
          ${card({
            title: 'Breakdown',
            ic: 'filter',
            tip: `Based on ${stored} stored reports (app versions: all time)`,
            body: html`<div class="bd-grid">
              ${breakdown('Devices', 'phone', group("COALESCE(NULLIF(trim(COALESCE(brand,'') || ' ' || COALESCE(model,'')), ''), '?')"), stored)}
              ${breakdown('Android', 'cpu', group("COALESCE(android_version, '?')"), stored)}
              ${breakdown('App version', 'layers', versions.slice(0, 6).map((v) => ({ label: `${v.version_name ?? '?'} (${v.version_code})`, count: v.count })), issue.event_count)}
              ${breakdown('State', 'monitor', group("CASE foreground WHEN 1 THEN 'foreground' WHEN 0 THEN 'background' ELSE 'unknown' END"), stored)}
              ${[...customByKey].map(([k, rows]) => breakdown(k, 'box', rows, stored))}
            </div>`,
          })}
          <div class="cols wide-left">
            ${card({
              title: 'Events',
              ic: 'list',
              tip: `${stored} stored — older ones removed by retention`,
              body: html`<table class="list">
                <thead><tr><th>${icon('clock')}</th><th>${icon('phone')}</th><th>${icon('cpu')}</th><th>${icon('layers')}</th><th></th></tr></thead>
                <tbody>${events.slice(0, PAGE).map(
                  (r) => html`<tr class="rowlink">
                    <td>${time(r.received_at)}</td><td>${device(r.brand, r.model)}</td><td>${r.android_version ?? ''}</td>
                    <td>${r.version_name ?? ''} <span class="muted">${r.version_code ?? ''}</span></td>
                    <td class="r"><a class="icon-btn sm" href="/reports/${r.id}" title="Open report">${icon('chevron-right')}</a></td>
                  </tr>`,
                )}</tbody></table>${pager(`/issues/${id}`, page, events.length > PAGE)}`,
            })}
            ${card({
              title: 'Notes',
              ic: 'pencil',
              body: html`<form method="post" action="/issues/${id}/notes" class="stack">
                ${csrfField(csrf)}
                <textarea name="notes" rows="6" maxlength="20000" placeholder="Cause, fix, links…">${issue.notes}</textarea>
                <button type="submit" class="btn">${icon('check')}Save</button>
              </form>`,
            })}
          </div>`,
      });
    });

    app.post('/issues/:id/status', async (req, reply) => {
      const id = Number((req.params as { id: string }).id);
      const status = String((req.body as Record<string, string>).status);
      if (!['open', 'resolved', 'ignored'].includes(status)) return reply.code(400).send('Bad status');
      if (!db.prepare('SELECT 1 FROM issues WHERE id = ?').get(id)) return reply.callNotFound();
      setIssueStatus(db, id, status as IssueRow['status']);
      return reply.redirect(`/issues/${id}`, 303);
    });

    app.post('/issues/:id/notes', async (req, reply) => {
      const id = Number((req.params as { id: string }).id);
      const notes = String((req.body as Record<string, string>).notes ?? '').slice(0, 20000);
      db.prepare('UPDATE issues SET notes = ? WHERE id = ?').run(notes, id);
      return reply.redirect(`/issues/${id}`, 303);
    });

    app.get('/reports/:id', async (req, reply) => {
      const id = Number((req.params as { id: string }).id);
      const r = db.prepare('SELECT * FROM reports WHERE id = ?').get(id) as ReportRow | undefined;
      if (!r) return reply.callNotFound();
      const a = getApp(db, r.app_id)!;
      const issue = db.prepare('SELECT title FROM issues WHERE id = ?').get(r.issue_id) as { title: string };
      let custom: Record<string, string> = {};
      try {
        custom = JSON.parse(r.custom_data);
      } catch {
        /* keep empty */
      }
      const fact = (ic: string, label: string, v: Html | string | number | null) =>
        html`<div class="fact">${icon(ic)}<span class="fact-label">${label}</span><span class="fact-value">${v ?? '—'}</span></div>`;
      return render(req, reply, {
        title: `Report #${r.id}`,
        active: a.id,
        crumbs: [
          { label: a.name, href: `/apps/${a.id}` },
          { label: splitTitle(issue.title).short, href: `/issues/${r.issue_id}` },
        ],
        body: html`
          <div class="cols">
            ${card({
              title: 'Details',
              ic: 'file',
              body: html`<div class="facts">
                ${fact('clock', 'Received', time(r.received_at))}
                ${fact('calendar', 'Crashed', time(r.crash_at))}
                ${fact('layers', 'Version', `${r.version_name ?? '?'} (${r.version_code ?? '?'})`)}
                ${fact('cpu', 'Android', r.android_version)}
                ${fact('phone', 'Device', device(r.brand, r.model))}
                ${fact('list', 'Thread', r.thread)}
                ${fact('monitor', 'State', r.foreground === null ? null : r.foreground ? 'foreground' : 'background')}
                ${fact('info', 'Handled', r.is_silent === null ? null : r.is_silent ? 'yes (silent)' : 'no (crash)')}
              </div>`,
            })}
            ${card({
              title: 'Custom data',
              ic: 'box',
              body: Object.keys(custom).length
                ? html`<div class="facts">${Object.entries(custom).map(([k, v]) => fact('chevron-right', k, v))}</div>`
                : empty('box', 'None'),
            })}
          </div>
          ${card({ title: 'Stack trace', ic: 'terminal', body: traceBlock(ctx, r) })}`,
      });
    });

    app.get('/audit', async (req, reply) => {
      const page = Math.max(1, Number((req.query as Record<string, string>).page) || 1);
      const rows = db
        .prepare('SELECT * FROM audit_log ORDER BY id DESC LIMIT ? OFFSET ?')
        .all(101, (page - 1) * 100) as { id: number; at: number; event: string; ip: string | null; detail: string | null }[];
      const evIcon = (e: string) =>
        e.includes('fail') || e.includes('locked') || e.includes('rate_limited')
          ? 'alert'
          : e.startsWith('login') || e === 'logout'
            ? 'user'
            : e.startsWith('2fa') || e.startsWith('password') || e.startsWith('sessions')
              ? 'lock'
              : e.includes('key') || e.includes('token')
                ? 'key'
                : e.startsWith('mapping')
                  ? 'upload'
                  : e.startsWith('app')
                    ? 'box'
                    : 'info';
      return render(req, reply, {
        title: 'Audit log',
        active: 'audit',
        body: card({
          title: 'Audit log',
          ic: 'shield',
          tip: 'Logins, 2FA, password, app and key changes. Kept 1 year.',
          body: html`<table class="list audit">
            <thead><tr><th></th><th>Event</th><th>When</th><th>IP</th><th>Details</th></tr></thead>
            <tbody>${rows.slice(0, 100).map((r) => {
              const ic = evIcon(r.event);
              return html`<tr class="${ic === 'alert' ? 'warn' : ''}">
                <td class="ev-ic">${icon(ic)}</td><td class="mono">${r.event}</td><td>${time(r.at)}</td>
                <td class="mono muted">${r.ip ?? ''}</td><td class="small mono muted">${r.detail ?? ''}</td></tr>`;
            })}</tbody></table>${pager('/audit', page, rows.length > 100)}`,
        }),
      });
    });
  };
}
