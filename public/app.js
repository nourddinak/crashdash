// CrashDash client script. No framework, no inline JS (strict CSP).
(function () {
  'use strict';
  const root = document.documentElement;
  const ASSET_V = (document.currentScript && new URL(document.currentScript.src).searchParams.get('v')) || '';
  const store = {
    get: (k) => { try { return localStorage.getItem(k); } catch (_) { return null; } },
    set: (k, v) => { try { localStorage.setItem(k, v); } catch (_) { /* ignore */ } },
  };

  // ---- Local time zone for every <time> ------------------------------------
  const dtf = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' });
  const rtf = new Intl.RelativeTimeFormat(undefined, { numeric: 'auto', style: 'short' });
  function relative(date) {
    const s = (date.getTime() - Date.now()) / 1000;
    const units = [['year', 31536000], ['month', 2592000], ['week', 604800], ['day', 86400], ['hour', 3600], ['minute', 60]];
    for (const [u, sec] of units) if (Math.abs(s) >= sec) return rtf.format(Math.round(s / sec), u);
    return 'just now';
  }
  function localizeTimes(scope) {
    scope.querySelectorAll('time[datetime]').forEach((el) => {
      const d = new Date(el.getAttribute('datetime'));
      if (isNaN(d)) return;
      el.title = dtf.format(d);
      el.textContent = el.dataset.mode === 'relative' ? relative(d) : dtf.format(d);
    });
  }
  localizeTimes(document);
  setInterval(() => document.querySelectorAll('time[data-mode="relative"]').forEach((el) => {
    el.textContent = relative(new Date(el.getAttribute('datetime')));
  }), 30000);
  document.querySelectorAll('input[data-tzo]').forEach((el) => { el.value = String(-new Date().getTimezoneOffset()); });

  // ---- Icons in JS-built markup --------------------------------------------
  const SVG = 'http://www.w3.org/2000/svg';
  function icon(name, cls) {
    const s = document.createElementNS(SVG, 'svg');
    s.setAttribute('class', 'i' + (cls ? ' ' + cls : ''));
    s.setAttribute('aria-hidden', 'true');
    const u = document.createElementNS(SVG, 'use');
    u.setAttribute('href', '/static/icons.svg?v=' + ASSET_V + '#' + name);
    s.appendChild(u);
    return s;
  }

  // ---- Sidebar: collapse (desktop) and slide-in (mobile) -------------------
  const collapseBtn = document.getElementById('collapse-btn');
  if (collapseBtn) collapseBtn.addEventListener('click', () => {
    const mini = root.dataset.sidebar === 'mini';
    if (mini) delete root.dataset.sidebar; else root.dataset.sidebar = 'mini';
    store.set('sidebar', mini ? 'full' : 'mini');
  });
  const menuBtn = document.getElementById('menu-btn');
  const scrim = document.getElementById('scrim');
  if (menuBtn) menuBtn.addEventListener('click', () => document.body.classList.toggle('menu-open'));
  if (scrim) scrim.addEventListener('click', () => document.body.classList.remove('menu-open'));

  // ---- Theme toggle ---------------------------------------------------------
  const themeBtn = document.getElementById('theme-btn');
  if (themeBtn) themeBtn.addEventListener('click', () => {
    const next = root.dataset.theme === 'dark' ? 'light' : 'dark';
    root.dataset.theme = next;
    store.set('theme', next);
  });

  // ---- Keyboard: "/" focuses search -----------------------------------------
  document.addEventListener('keydown', (e) => {
    if (e.key !== '/' || /INPUT|TEXTAREA|SELECT/.test(document.activeElement.tagName)) return;
    const target = document.querySelector('[data-hotkey="/"]');
    if (target) { e.preventDefault(); target.focus(); }
  });

  // ---- Copy buttons ---------------------------------------------------------
  document.addEventListener('click', async (ev) => {
    const btn = ev.target.closest('.copy');
    if (!btn) return;
    const src = document.getElementById(btn.dataset.copy);
    if (!src) return;
    let text;
    if (src.tagName === 'TEXTAREA') text = src.value;
    else if (src.tagName === 'OL' || src.tagName === 'UL') text = [...src.children].map((li) => li.textContent).join('\n');
    else text = src.textContent;
    try {
      await navigator.clipboard.writeText(text);
    } catch (_) {
      if (src.select) { src.select(); document.execCommand('copy'); }
    }
    btn.classList.add('copied');
    const old = btn.title;
    btn.title = 'Copied!';
    const label = btn.querySelector('.btn-text') || (btn.childNodes.length > 1 ? btn.lastChild : null);
    const oldText = label ? label.textContent : null;
    if (label) label.textContent = 'Copied';
    setTimeout(() => { btn.classList.remove('copied'); btn.title = old; if (label) label.textContent = oldText; }, 1500);
  });

  // ---- Confirm dialogs for dangerous forms ---------------------------------
  document.addEventListener('submit', (ev) => {
    const msg = ev.target.dataset && ev.target.dataset.confirm;
    if (msg && !window.confirm(msg)) ev.preventDefault();
  });

  // ---- Charts: hourly counts -> daily bars in local time --------------------
  function el(name, attrs) {
    const e = document.createElementNS(SVG, name);
    for (const k in attrs) e.setAttribute(k, attrs[k]);
    return e;
  }
  function dayKey(d) { return d.getFullYear() + '-' + (d.getMonth() + 1) + '-' + d.getDate(); }
  document.querySelectorAll('.chart').forEach((box) => {
    const dataEl = box.querySelector('script[type="application/json"]');
    const svg = box.querySelector('svg');
    if (!dataEl || !svg) return;
    const data = JSON.parse(dataEl.textContent);
    const days = new Map();
    const today = new Date();
    for (let i = 29; i >= 0; i--) {
      const d = new Date(today.getFullYear(), today.getMonth(), today.getDate() - i);
      days.set(dayKey(d), { date: d, n: 0 });
    }
    data.counts.forEach((n, i) => {
      if (!n) return;
      const bucket = days.get(dayKey(new Date(data.start + i * 3600000)));
      if (bucket) bucket.n += n;
    });
    const list = [...days.values()];
    const W = 1000, H = 190, L = 34, B = 24, T = 12;
    const max = Math.max(1, ...list.map((d) => d.n));
    const nice = max <= 5 ? max : Math.ceil(max / 5) * 5;
    const bw = (W - L) / list.length;
    svg.setAttribute('viewBox', `0 0 ${W} ${H}`);
    const defs = el('defs', {});
    const grad = el('linearGradient', { id: 'bar-grad', x1: 0, y1: 0, x2: 0, y2: 1 });
    grad.append(el('stop', { offset: '0%', class: 'g0' }), el('stop', { offset: '100%', class: 'g1' }));
    defs.appendChild(grad);
    svg.appendChild(defs);
    [0, nice / 2, nice].forEach((v) => {
      const y = H - B - ((H - B - T) * v) / nice;
      const t = el('text', { x: L - 8, y: y + 4, 'text-anchor': 'end', class: 'axis' });
      t.textContent = Number.isInteger(v) ? String(v) : v.toFixed(1);
      svg.append(t, el('line', { x1: L, x2: W, y1: y, y2: y, class: 'grid' }));
    });
    const fmt = new Intl.DateTimeFormat(undefined, { month: 'short', day: 'numeric' });
    list.forEach((d, i) => {
      const h = Math.max(d.n ? 3 : 2, ((H - B - T) * d.n) / nice);
      const r = el('rect', { x: L + i * bw + bw * 0.18, y: H - B - h, width: bw * 0.64, height: h, rx: 3, class: 'bar' + (d.n ? '' : ' zero') });
      const title = el('title', {});
      title.textContent = fmt.format(d.date) + ' — ' + d.n + ' crash' + (d.n === 1 ? '' : 'es');
      r.appendChild(title);
      svg.appendChild(r);
      if (i % 7 === 1 || i === list.length - 1) {
        const t = el('text', { x: L + i * bw + bw / 2, y: H - 6, 'text-anchor': 'middle', class: 'axis' });
        t.textContent = i === list.length - 1 ? 'Today' : fmt.format(d.date);
        svg.appendChild(t);
      }
    });
  });

  // ---- Self-update progress (Settings → Updates) ----------------------------
  const prog = document.getElementById('update-progress');
  if (prog) {
    const target = prog.dataset.target;
    const msg = document.getElementById('update-msg');
    const poll = async () => {
      try {
        const r = await fetch('/settings/update/status', { headers: { Accept: 'application/json' }, cache: 'no-store' });
        if (r.ok && (r.headers.get('content-type') || '').includes('json')) {
          const j = await r.json();
          if (j.version === target) { location.href = '/settings?m=update-done#updates'; return; }
          if (j.status) {
            msg.textContent = j.status.message;
            if (j.status.state === 'failed') { location.href = '/settings#updates'; return; }
          }
        }
      } catch (_) {
        msg.textContent = 'Restarting…'; // the server is briefly down while it swaps versions
      }
      setTimeout(poll, 2000);
    };
    setTimeout(poll, 2000);
  }

  // ---- Live updates (Server-Sent Events) -----------------------------------
  if (document.body.dataset.live !== '1' || !window.EventSource) return;
  const live = document.getElementById('live');
  const notifyBtn = document.getElementById('notify-btn');
  const toasts = document.getElementById('toasts');

  if ('Notification' in window && Notification.permission === 'default' && notifyBtn) {
    notifyBtn.hidden = false;
    notifyBtn.addEventListener('click', () => {
      Notification.requestPermission().then(() => { notifyBtn.hidden = true; });
    });
  }

  function link(href, text, cls) {
    const a = document.createElement('a');
    a.href = href;
    a.textContent = text;
    if (cls) a.className = cls;
    return a;
  }
  function span(cls, text) {
    const s = document.createElement('span');
    s.className = cls;
    if (text !== undefined) s.textContent = text;
    return s;
  }
  function splitTitle(t) {
    const i = t.indexOf(': ');
    const cls = i > 0 ? t.slice(0, i) : t;
    return { short: cls.slice(cls.lastIndexOf('.') + 1), msg: i > 0 ? t.slice(i + 2) : '' };
  }

  function onCrash(e) {
    const t = splitTitle(e.title);
    const feed = document.getElementById('feed');
    if (feed) {
      const li = document.createElement('li');
      li.className = 'new';
      const avatar = span('avatar sm c0', (e.appName.trim()[0] || '?').toUpperCase());
      const main = span('feed-main');
      const a = document.createElement('a');
      a.className = 'issue-link';
      a.href = '/issues/' + e.issueId;
      a.append(span('ex', t.short), span('msg', t.msg));
      const meta = span('meta');
      meta.append(icon('phone'), e.device || '?', ' ', icon('layers'), e.version || '?');
      main.append(a, meta);
      const time = document.createElement('time');
      time.setAttribute('datetime', new Date(e.at).toISOString());
      time.dataset.mode = 'relative';
      li.append(avatar, main, time);
      feed.prepend(li);
      localizeTimes(li);
      while (feed.children.length > 30) feed.lastElementChild.remove();
    }
    const toast = document.createElement('div');
    const important = e.newIssue || e.regressed;
    toast.className = 'toast' + (important ? ' important' : '');
    const label = e.regressed ? 'Regression' : e.newIssue ? 'New issue' : 'Crash';
    const body = span('toast-body');
    body.append(span('toast-title', label + ' · ' + e.appName), link('/issues/' + e.issueId, t.short + (t.msg ? ': ' + t.msg : '')));
    toast.append(icon(e.regressed ? 'flag' : important ? 'alert' : 'zap'), body);
    toasts.prepend(toast);
    while (toasts.children.length > 4) toasts.lastElementChild.remove();
    setTimeout(() => toast.remove(), 12000);
    if (document.hidden && 'Notification' in window && Notification.permission === 'granted') {
      const n = new Notification(label + ' — ' + e.appName, { body: e.title, tag: 'issue-' + e.issueId, icon: '/static/favicon.svg' });
      n.onclick = () => { window.focus(); location.href = '/issues/' + e.issueId; };
    }
  }

  const es = new EventSource('/live');
  es.addEventListener('open', () => { live.classList.add('on'); live.title = 'Live updates connected'; });
  es.addEventListener('error', () => { live.classList.remove('on'); live.title = 'Disconnected — retrying'; });
  es.addEventListener('crash', (m) => { try { onCrash(JSON.parse(m.data)); } catch (_) { /* ignore */ } });
  es.addEventListener('logout', () => { es.close(); location.href = '/login'; });
})();
