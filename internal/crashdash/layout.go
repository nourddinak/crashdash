package crashdash

// Crumb is one breadcrumb link.
type Crumb struct{ Label, Href string }

// Flash is a message box at the top of the page.
type Flash struct{ Kind, Text string } // Kind: "ok" | "error"

// LayoutOpts describes a page. With CSRF set the full app shell (sidebar, top bar) is used.
type LayoutOpts struct {
	Title   string
	Body    HTML
	CSRF    string
	Active  string // "overview" | "audit" | "settings" | "new" | app ID
	Crumbs  []Crumb
	Flash   *Flash
	Sidebar []SidebarApp
	Update  *ReleaseInfo // newer release available
	Version string
}

func head(title string) HTML {
	v := AssetVersion
	return H(`<head>
    <meta charset="utf-8" />
    <meta name="viewport" content="width=device-width, initial-scale=1" />
    <meta name="robots" content="noindex, nofollow" />
    <meta name="color-scheme" content="light dark" />
    <title>%s · CrashDash</title>
    <link rel="icon" href="/static/favicon.svg?v=%s" type="image/svg+xml" />
    <link rel="stylesheet" href="/static/style.css?v=%s" />
    <script src="/static/theme.js?v=%s"></script>
    <script src="/static/app.js?v=%s" defer></script>
  </head>`, title, v, v, v, v)
}

func navLink(href, ic, label string, on bool, extra HTML) HTML {
	cls := "nav-item"
	if on {
		cls += " on"
	}
	return H(`<a href="%s" class="%s" title="%s">%s<span class="nav-text">%s</span>%s</a>`, href, cls, label, Icon(ic), label, extra)
}

func sidebar(o LayoutOpts) HTML {
	var live, archived []SidebarApp
	for _, a := range o.Sidebar {
		if a.Archived {
			archived = append(archived, a)
		} else {
			live = append(live, a)
		}
	}
	appLink := func(a SidebarApp) HTML {
		cls := "nav-item app"
		if o.Active == a.ID {
			cls += " on"
		}
		if a.Archived {
			cls += " dim"
		}
		var cnt HTML
		if a.OpenIssues > 0 {
			hot := ""
			if a.C24 > 0 {
				hot = " hot"
			}
			cnt = H(`<span class="count%s" title="%s open issues">%s</span>`, hot, a.OpenIssues, a.OpenIssues)
		}
		return H(`<a href="/apps/%s" class="%s" title="%s">%s<span class="nav-text">%s</span>%s</a>`, a.ID, cls, a.Name, AppAvatar(a.ID, a.Name, ""), a.Name, cnt)
	}
	var first, arch, update HTML
	if len(live) == 0 {
		first = navLink("/apps/new", "plus", "Add your first app", o.Active == "new", "")
	}
	if len(archived) > 0 {
		arch = H(`<details class="nav-archived"><summary class="nav-item" title="Archived">%s<span class="nav-text">Archived (%s)</span></summary>%s</details>`,
			Icon("archive"), len(archived), Each(archived, appLink))
	}
	if o.Update != nil {
		update = H(`<a href="/settings#updates" class="nav-item update-nav" title="Update to %s">%s<span class="nav-text">Update to %s</span><span class="count hot">new</span></a>`,
			o.Update.Tag, o.Update.Tag, Icon("sparkle"), o.Update.Tag)
	}
	return H(`<aside class="sidebar" id="sidebar">
    <div class="side-head">
      <a href="/" class="logo" title="CrashDash">%s<span class="nav-text">Crash<b>Dash</b></span></a>
      <button type="button" class="icon-btn collapse" id="collapse-btn" title="Collapse sidebar" aria-label="Collapse sidebar">%s</button>
    </div>
    <nav class="side-nav">
      %s
      <div class="nav-label"><span class="nav-text">Apps</span><a href="/apps/new" class="icon-btn sm" title="Add app" aria-label="Add app">%s</a></div>
      %s%s%s
    </nav>
    <div class="side-foot">
      %s%s%s
      <form method="post" action="/logout" class="inline">
        %s
        <button class="nav-item" type="submit" title="Log out">%s<span class="nav-text">Log out</span></button>
      </form>
    </div>
  </aside>`, Icon("bug"), Icon("sidebar"), navLink("/", "home", "Overview", o.Active == "overview", ""), Icon("plus"),
		Each(live, appLink), first, arch,
		update, navLink("/audit", "shield", "Audit log", o.Active == "audit", ""), navLink("/settings", "sliders", "Settings", o.Active == "settings", ""),
		CSRFField(o.CSRF), Icon("logout"))
}

func topbar(o LayoutOpts) HTML {
	crumbs := Each(o.Crumbs, func(c Crumb) HTML {
		if c.Href != "" {
			return H(`<a href="%s">%s</a>%s`, c.Href, c.Label, Icon("chevron-right", "sep"))
		}
		return H(`<span>%s</span>%s`, c.Label, Icon("chevron-right", "sep"))
	})
	return H(`<header class="topbar">
    <button type="button" class="icon-btn mobile-only" id="menu-btn" aria-label="Menu">%s</button>
    <nav class="crumbs" aria-label="Breadcrumb">%s<span class="here">%s</span></nav>
    <span class="grow"></span>
    <span id="live" class="live-pill" title="Live updates">%s<span class="live-text">Live</span></span>
    <button type="button" class="icon-btn" id="notify-btn" title="Desktop notifications" aria-label="Desktop notifications" hidden>%s</button>
    <button type="button" class="icon-btn" id="theme-btn" title="Toggle theme" aria-label="Toggle theme">%s%s</button>
  </header>`, Icon("menu"), crumbs, o.Title, Icon("zap"), Icon("bell"), Icon("sun", "when-dark"), Icon("moon", "when-light"))
}

// Layout renders a full page.
func Layout(o LayoutOpts) string {
	var flash HTML
	if o.Flash != nil {
		ic := "alert"
		if o.Flash.Kind == "ok" {
			ic = "check-circle"
		}
		flash = H(`<div class="flash %s">%s<span>%s</span></div>`, o.Flash.Kind, Icon(ic), o.Flash.Text)
	}
	if o.CSRF == "" {
		return string(H(`<!doctype html>
<html lang="en">
  %s
  <body class="auth-body">
    <main class="auth-main">
      <a href="/" class="logo big">%s<span>Crash<b>Dash</b></span></a>
      %s%s
    </main>
  </body>
</html>`, head(o.Title), Icon("bug"), flash, o.Body))
	}
	return string(H(`<!doctype html>
<html lang="en">
  %s
  <body data-live="1">
    <div class="shell">
      %s
      <div class="scrim" id="scrim"></div>
      <div class="main-col">
        %s
        <main>%s%s</main>
      </div>
    </div>
    <div id="toasts" aria-live="polite"></div>
  </body>
</html>`, head(o.Title), sidebar(o), topbar(o), flash, o.Body))
}
