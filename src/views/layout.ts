import { appAvatar, ASSET_VERSION, icon } from './components.js';
import { html, type Html } from './html.js';

export interface SidebarApp {
  id: string;
  name: string;
  archived: number;
  open_issues: number;
  c24: number;
}

export interface LayoutOpts {
  title: string;
  body: Html;
  csrf?: string; // present when fully logged in -> full app shell
  active?: string; // 'overview' | 'audit' | 'settings' | 'new' | app id
  crumbs?: { label: string; href?: string }[];
  flash?: { kind: 'ok' | 'error'; text: string } | null;
  sidebar?: SidebarApp[];
}

function head(title: string): Html {
  return html`<head>
    <meta charset="utf-8" />
    <meta name="viewport" content="width=device-width, initial-scale=1" />
    <meta name="robots" content="noindex, nofollow" />
    <meta name="color-scheme" content="light dark" />
    <title>${title} · CrashDash</title>
    <link rel="icon" href="/static/favicon.svg?v=${ASSET_VERSION}" type="image/svg+xml" />
    <link rel="stylesheet" href="/static/style.css?v=${ASSET_VERSION}" />
    <script src="/static/theme.js?v=${ASSET_VERSION}"></script>
    <script src="/static/app.js?v=${ASSET_VERSION}" defer></script>
  </head>`;
}

function navLink(href: string, ic: string, label: string, on: boolean, extra: Html | string = ''): Html {
  return html`<a href="${href}" class="nav-item${on ? ' on' : ''}" title="${label}">${icon(ic)}<span class="nav-text">${label}</span>${extra}</a>`;
}

function sidebar(o: LayoutOpts): Html {
  const apps = o.sidebar ?? [];
  const live = apps.filter((a) => !a.archived);
  const archived = apps.filter((a) => a.archived);
  const appLink = (a: SidebarApp) =>
    html`<a href="/apps/${a.id}" class="nav-item app${o.active === a.id ? ' on' : ''}${a.archived ? ' dim' : ''}" title="${a.name}">
      ${appAvatar(a.id, a.name)}<span class="nav-text">${a.name}</span>
      ${a.open_issues ? html`<span class="count${a.c24 ? ' hot' : ''}" title="${a.open_issues} open issues">${a.open_issues}</span>` : ''}
    </a>`;
  return html`<aside class="sidebar" id="sidebar">
    <div class="side-head">
      <a href="/" class="logo" title="CrashDash">${icon('bug')}<span class="nav-text">Crash<b>Dash</b></span></a>
      <button type="button" class="icon-btn collapse" id="collapse-btn" title="Collapse sidebar" aria-label="Collapse sidebar">${icon('sidebar')}</button>
    </div>
    <nav class="side-nav">
      ${navLink('/', 'home', 'Overview', o.active === 'overview')}
      <div class="nav-label"><span class="nav-text">Apps</span><a href="/apps/new" class="icon-btn sm" title="Add app" aria-label="Add app">${icon('plus')}</a></div>
      ${live.map(appLink)}
      ${live.length ? '' : navLink('/apps/new', 'plus', 'Add your first app', o.active === 'new')}
      ${archived.length
        ? html`<details class="nav-archived"><summary class="nav-item" title="Archived">${icon('archive')}<span class="nav-text">Archived (${archived.length})</span></summary>${archived.map(appLink)}</details>`
        : ''}
    </nav>
    <div class="side-foot">
      ${navLink('/audit', 'shield', 'Audit log', o.active === 'audit')}
      ${navLink('/settings', 'sliders', 'Settings', o.active === 'settings')}
      <form method="post" action="/logout" class="inline">
        <input type="hidden" name="_csrf" value="${o.csrf ?? ''}" />
        <button class="nav-item" type="submit" title="Log out">${icon('logout')}<span class="nav-text">Log out</span></button>
      </form>
    </div>
  </aside>`;
}

function topbar(o: LayoutOpts): Html {
  return html`<header class="topbar">
    <button type="button" class="icon-btn mobile-only" id="menu-btn" aria-label="Menu">${icon('menu')}</button>
    <nav class="crumbs" aria-label="Breadcrumb">
      ${(o.crumbs ?? []).map((c) => html`${c.href ? html`<a href="${c.href}">${c.label}</a>` : html`<span>${c.label}</span>`}${icon('chevron-right', 'sep')}`)}
      <span class="here">${o.title}</span>
    </nav>
    <span class="grow"></span>
    <span id="live" class="live-pill" title="Live updates">${icon('zap')}<span class="live-text">Live</span></span>
    <button type="button" class="icon-btn" id="notify-btn" title="Desktop notifications" aria-label="Desktop notifications" hidden>${icon('bell')}</button>
    <button type="button" class="icon-btn" id="theme-btn" title="Toggle theme" aria-label="Toggle theme">${icon('sun', 'when-dark')}${icon('moon', 'when-light')}</button>
  </header>`;
}

export function layout(o: LayoutOpts): string {
  const flash = o.flash
    ? html`<div class="flash ${o.flash.kind}">${icon(o.flash.kind === 'ok' ? 'check-circle' : 'alert')}<span>${o.flash.text}</span></div>`
    : '';
  if (!o.csrf) {
    return html`<!doctype html>
<html lang="en">
  ${head(o.title)}
  <body class="auth-body">
    <main class="auth-main">
      <a href="/" class="logo big">${icon('bug')}<span>Crash<b>Dash</b></span></a>
      ${flash}${o.body}
    </main>
  </body>
</html>`.value;
  }
  return html`<!doctype html>
<html lang="en">
  ${head(o.title)}
  <body data-live="1">
    <div class="shell">
      ${sidebar(o)}
      <div class="scrim" id="scrim"></div>
      <div class="main-col">
        ${topbar(o)}
        <main>${flash}${o.body}</main>
      </div>
    </div>
    <div id="toasts" aria-live="polite"></div>
  </body>
</html>`.value;
}
