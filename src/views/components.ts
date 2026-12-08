import crypto from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { html, raw, type Html } from './html.js';

/** Hash of the files in public/, appended to asset URLs so browsers fetch new versions after a deploy. */
export const ASSET_VERSION = (() => {
  const dir = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../../public');
  const h = crypto.createHash('sha256');
  try {
    for (const f of fs.readdirSync(dir).sort()) h.update(f).update(fs.readFileSync(path.join(dir, f)));
  } catch {
    h.update(String(Date.now()));
  }
  return h.digest('hex').slice(0, 10);
})();

/** Inline icon from the SVG sprite (public/icons.svg). */
export function icon(name: string, cls = ''): Html {
  return html`<svg class="i ${cls}" aria-hidden="true"><use href="/static/icons.svg?v=${ASSET_VERSION}#${name}"></use></svg>`;
}

/** Small ⓘ that shows `text` on hover/focus (CSS-only tooltip, CSP-safe). */
export function tip(text: string, kind: 'info' | 'alert' = 'info'): Html {
  return html`<span class="tip ${kind}" tabindex="0" role="note" aria-label="${text}" data-tip="${text}">${icon(kind)}</span>`;
}

const STATUS_ICON: Record<string, string> = { open: 'alert', resolved: 'check-circle', ignored: 'eye-off' };

export function statusBadge(status: string, regressed = 0): Html {
  return html`<span class="badge ${status}">${icon(STATUS_ICON[status] ?? 'info')}${status}</span>${
    regressed ? html` <span class="badge regressed" title="Came back in a newer version">${icon('flag')}regressed</span>` : ''
  }`;
}

/** KPI card. `delta` = change vs previous period (positive = more crashes = bad). */
export function stat(o: { icon: string; label: string; value: number | string; delta?: number | null; hint?: string; tone?: string; spark?: number[] }): Html {
  let trend: Html | string = '';
  if (o.delta !== undefined && o.delta !== null) {
    const dir = o.delta > 0 ? 'up' : o.delta < 0 ? 'down' : 'flat';
    const ic = dir === 'up' ? 'trend-up' : dir === 'down' ? 'trend-down' : 'minus';
    trend = html`<span class="trend ${dir}" title="vs previous period">${icon(ic)}${Math.abs(o.delta)}%</span>`;
  }
  return html`<div class="stat ${o.tone ?? ''}">
    <div class="stat-top"><span class="stat-icon">${icon(o.icon)}</span><span class="stat-label">${o.label}</span>${o.hint ? tip(o.hint) : ''}</div>
    <div class="stat-value">${o.value}${trend}</div>
    ${o.spark ? sparkline(o.spark, 'stat-spark') : ''}
  </div>`;
}

export function pctDelta(now: number, prev: number): number | null {
  if (prev === 0) return now === 0 ? 0 : null;
  return Math.round(((now - prev) / prev) * 100);
}

/** Server-rendered sparkline (no JS). */
export function sparkline(values: number[], cls = ''): Html {
  const w = 120;
  const h = 32;
  const max = Math.max(1, ...values);
  const step = values.length > 1 ? w / (values.length - 1) : w;
  const pts = values.map((v, i) => `${(i * step).toFixed(1)},${(h - 2 - (v / max) * (h - 4)).toFixed(1)}`);
  const total = values.reduce((a, b) => a + b, 0);
  return html`<svg class="spark ${cls}" viewBox="0 0 ${w} ${h}" preserveAspectRatio="none" role="img" aria-label="${total} in period">
    <path class="spark-area" d="M0,${h} L${raw(pts.join(' L'))} L${w},${h} Z"></path>
    <polyline class="spark-line" points="${pts.join(' ')}"></polyline>
  </svg>`;
}

export function breakdown(title: string, ic: string, rows: { label: string; count: number }[], total: number): Html {
  return html`<div class="breakdown">
    <h3>${icon(ic)}${title}</h3>
    ${rows.length
      ? rows.map(
          (r) => html`<div class="bd-row" title="${r.label} — ${r.count}">
            <span class="bd-label">${r.label || '(unknown)'}</span>
            <span class="bd-num">${r.count}<small>${total ? Math.round((r.count / total) * 100) : 0}%</small></span>
            <progress max="${total || 1}" value="${r.count}"></progress>
          </div>`,
        )
      : html`<p class="muted small">No data</p>`}
  </div>`;
}

/** Hourly counts for the last N days; app.js draws them as daily bars in local time. */
export function chart(counts: { start: number; counts: number[] }, id = 'chart'): Html {
  const json = JSON.stringify(counts).replace(/</g, '\\u003c');
  return html`<div class="chart" data-chart="${id}">
    <script type="application/json" id="${id}">${raw(json)}</script>
    <svg class="chart-svg" role="img" aria-label="Crashes per day"></svg>
  </div>`;
}

export function pager(base: string, page: number, hasMore: boolean): Html {
  if (page <= 1 && !hasMore) return html``;
  const sep = base.includes('?') ? '&' : '?';
  return html`<nav class="pager">
    ${page > 1 ? html`<a class="btn ghost" href="${base}${sep}page=${page - 1}">${icon('chevron-left')}Newer</a>` : html`<span></span>`}
    <span class="muted small">Page ${page}</span>
    ${hasMore ? html`<a class="btn ghost" href="${base}${sep}page=${page + 1}">Older${icon('chevron-right')}</a>` : html`<span></span>`}
  </nav>`;
}

export function csrfField(token: string): Html {
  return html`<input type="hidden" name="_csrf" value="${token}" />`;
}

export function device(brand: string | null, model: string | null): string {
  if (!brand && !model) return '';
  if (brand && model && model.toLowerCase().startsWith(brand.toLowerCase())) return model;
  return [brand, model].filter(Boolean).join(' ');
}

/** Coloured initial "avatar" for an app (colour derived from the ID). */
export function appAvatar(id: string, name: string, cls = ''): Html {
  let h = 0;
  for (const c of id) h = (h * 31 + c.charCodeAt(0)) % 8;
  return html`<span class="avatar c${h} ${cls}" aria-hidden="true">${(name.trim()[0] ?? '?').toUpperCase()}</span>`;
}

export function empty(ic: string, title: string, body?: Html | string): Html {
  return html`<div class="empty">${icon(ic, 'big')}<strong>${title}</strong>${body ? html`<div class="muted">${body}</div>` : ''}</div>`;
}

/** A card with an icon title and optional right-side actions. */
export function card(o: { title?: string; ic?: string; tip?: string; actions?: Html; cls?: string; body: Html }): Html {
  return html`<section class="card ${o.cls ?? ''}">
    ${o.title
      ? html`<header class="card-head"><h2>${o.ic ? icon(o.ic) : ''}${o.title}${o.tip ? tip(o.tip) : ''}</h2>${o.actions ?? ''}</header>`
      : ''}
    ${o.body}
  </section>`;
}

/** Icon-only POST button (with CSRF) — label shown as tooltip. */
export function iconPost(action: string, csrf: string, ic: string, label: string, cls = '', confirm = '', hidden: Record<string, string> = {}): Html {
  return html`<form method="post" action="${action}" class="inline"${confirm ? html` data-confirm="${confirm}"` : ''}>
    ${csrfField(csrf)}${Object.entries(hidden).map(([k, v]) => html`<input type="hidden" name="${k}" value="${v}" />`)}
    <button type="submit" class="btn ${cls}" title="${label}" aria-label="${label}">${icon(ic)}<span class="btn-text">${label}</span></button>
  </form>`;
}
