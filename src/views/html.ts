/**
 * Tiny auto-escaping HTML templating:  html`<p>${userText}</p>`
 * Interpolated values are escaped unless they are themselves `Html` (from another html`` call)
 * or explicitly marked with raw(). Arrays are joined.
 */
export class Html {
  constructor(public readonly value: string) {}
  toString(): string {
    return this.value;
  }
}

export function escapeHtml(s: string): string {
  return s.replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[c]!);
}

type Value = Html | string | number | boolean | null | undefined | Value[];

function render(v: Value): string {
  if (v === null || v === undefined || v === false) return '';
  if (v instanceof Html) return v.value;
  if (Array.isArray(v)) return v.map(render).join('');
  return escapeHtml(String(v));
}

export function html(strings: TemplateStringsArray, ...values: Value[]): Html {
  let out = strings[0];
  for (let i = 0; i < values.length; i++) out += render(values[i]) + strings[i + 1];
  return new Html(out);
}

/** Only for trusted, already-safe markup. */
export function raw(s: string): Html {
  return new Html(s);
}

/** A <time> element; app.js rewrites it into the browser's local time zone. */
export function time(ms: number | null | undefined, mode: 'datetime' | 'relative' = 'datetime'): Html {
  if (!ms) return html`<span class="muted">—</span>`;
  const iso = new Date(ms).toISOString();
  return html`<time datetime="${iso}" data-mode="${mode}">${iso.replace('T', ' ').slice(0, 16)} UTC</time>`;
}

export function qs(params: Record<string, string | number | undefined | null>): string {
  const p = new URLSearchParams();
  for (const [k, v] of Object.entries(params)) if (v !== undefined && v !== null && v !== '') p.set(k, String(v));
  const s = p.toString();
  return s ? '?' + s : '';
}
