package crashdash

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"math"
	"sort"
	"strings"
)

// AssetVersion is a hash of the static files, appended to asset URLs (?v=...) so
// browsers fetch new versions after an update.
var AssetVersion = "dev"

// SetAssets computes AssetVersion from the embedded public/ files.
func SetAssets(files fs.FS) {
	h := sha256.New()
	var names []string
	fs.WalkDir(files, ".", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			names = append(names, p)
		}
		return nil
	})
	sort.Strings(names)
	for _, n := range names {
		b, _ := fs.ReadFile(files, n)
		h.Write([]byte(n))
		h.Write(b)
	}
	AssetVersion = hex.EncodeToString(h.Sum(nil))[:10]
}

// Icon is an inline icon from the SVG sprite (public/icons.svg).
func Icon(name string, cls ...string) HTML {
	return H(`<svg class="i %s" aria-hidden="true"><use href="/static/icons.svg?v=%s#%s"></use></svg>`, strings.Join(cls, " "), AssetVersion, name)
}

// Tip is a small ⓘ that shows text on hover/focus (CSS-only tooltip, CSP-safe). kind: "info" | "alert".
func Tip(text string, kind ...string) HTML {
	k := "info"
	if len(kind) > 0 {
		k = kind[0]
	}
	return H(`<span class="tip %s" tabindex="0" role="note" aria-label="%s" data-tip="%s">%s</span>`, k, text, text, Icon(k))
}

var statusIcon = map[string]string{"open": "alert", "resolved": "check-circle", "ignored": "eye-off"}

func StatusBadge(status string, regressed bool) HTML {
	ic := statusIcon[status]
	if ic == "" {
		ic = "info"
	}
	return H(`<span class="badge %s">%s%s</span>%s`, status, Icon(ic), status,
		If(regressed, H(` <span class="badge regressed" title="Came back in a newer version">%sregressed</span>`, Icon("flag"))))
}

// StatOpts describes a KPI card. Delta = change vs previous period in % (positive = more crashes = bad).
type StatOpts struct {
	Icon, Label string
	Value       any
	Delta       *int64
	Hint, Tone  string
	Spark       []int64
}

func Stat(o StatOpts) HTML {
	var trend HTML
	if o.Delta != nil {
		dir, ic := "flat", "minus"
		if *o.Delta > 0 {
			dir, ic = "up", "trend-up"
		} else if *o.Delta < 0 {
			dir, ic = "down", "trend-down"
		}
		abs := *o.Delta
		if abs < 0 {
			abs = -abs
		}
		trend = H(`<span class="trend %s" title="vs previous period">%s%s%%</span>`, dir, Icon(ic), abs)
	}
	var hint, spark HTML
	if o.Hint != "" {
		hint = Tip(o.Hint)
	}
	if o.Spark != nil {
		spark = Sparkline(o.Spark, "stat-spark")
	}
	return H(`<div class="stat %s">
    <div class="stat-top"><span class="stat-icon">%s</span><span class="stat-label">%s</span>%s</div>
    <div class="stat-value">%s%s</div>
    %s
  </div>`, o.Tone, Icon(o.Icon), o.Label, hint, o.Value, trend, spark)
}

// PctDelta is the % change from prev to now, or nil when prev was 0 and now isn't.
func PctDelta(now, prev int64) *int64 {
	var d int64
	if prev == 0 {
		if now != 0 {
			return nil
		}
		return &d
	}
	d = int64(math.Round(float64(now-prev) / float64(prev) * 100))
	return &d
}

// Sparkline is a server-rendered SVG line (no JS).
func Sparkline(values []int64, cls string) HTML {
	const w, h = 120.0, 32.0
	max := int64(1)
	var total int64
	for _, v := range values {
		if v > max {
			max = v
		}
		total += v
	}
	step := w
	if len(values) > 1 {
		step = w / float64(len(values)-1)
	}
	pts := make([]string, len(values))
	for i, v := range values {
		pts[i] = fmt.Sprintf("%.1f,%.1f", float64(i)*step, h-2-float64(v)/float64(max)*(h-4))
	}
	return H(`<svg class="spark %s" viewBox="0 0 120 32" preserveAspectRatio="none" role="img" aria-label="%s in period">
    <path class="spark-area" d="M0,32 L%s L120,32 Z"></path>
    <polyline class="spark-line" points="%s"></polyline>
  </svg>`, cls, total, strings.Join(pts, " L"), strings.Join(pts, " "))
}

func Breakdown(title, ic string, rows []labelCount, total int64) HTML {
	var body HTML
	if len(rows) == 0 {
		body = `<p class="muted small">No data</p>`
	} else {
		max := total
		if max == 0 {
			max = 1
		}
		body = H("%s", Each(rows, func(r labelCount) HTML {
			label := r.Label
			if label == "" {
				label = "(unknown)"
			}
			pct := int64(0)
			if total > 0 {
				pct = int64(math.Round(float64(r.Count) / float64(total) * 100))
			}
			return H(`<div class="bd-row" title="%s — %s">
            <span class="bd-label">%s</span>
            <span class="bd-num">%s<small>%s%%</small></span>
            <progress max="%s" value="%s"></progress>
          </div>`, r.Label, r.Count, label, r.Count, pct, max, r.Count)
		}))
	}
	return H(`<div class="breakdown"><h3>%s%s</h3>%s</div>`, Icon(ic), title, body)
}

// Chart holds hourly counts; app.js draws them as daily bars in the browser's local time.
func Chart(counts HourlyCounts, id string) HTML {
	b, _ := json.Marshal(counts)
	js := strings.ReplaceAll(string(b), "<", `<`)
	return H(`<div class="chart" data-chart="%s">
    <script type="application/json" id="%s">%s</script>
    <svg class="chart-svg" role="img" aria-label="Crashes per day"></svg>
  </div>`, id, id, HTML(js))
}

func Pager(base string, page int, hasMore bool) HTML {
	if page <= 1 && !hasMore {
		return ""
	}
	sep := "?"
	if strings.Contains(base, "?") {
		sep = "&"
	}
	prev, next := HTML("<span></span>"), HTML("<span></span>")
	if page > 1 {
		prev = H(`<a class="btn ghost" href="%s%spage=%s">%sNewer</a>`, base, sep, page-1, Icon("chevron-left"))
	}
	if hasMore {
		next = H(`<a class="btn ghost" href="%s%spage=%s">Older%s</a>`, base, sep, page+1, Icon("chevron-right"))
	}
	return H(`<nav class="pager">%s<span class="muted small">Page %s</span>%s</nav>`, prev, page, next)
}

func CSRFField(token string) HTML {
	return H(`<input type="hidden" name="_csrf" value="%s" />`, token)
}

// Device formats brand + model ("samsung SM-S918B"; "Pixel 8" when the model already has the brand).
func Device(brand, model *string) string {
	b, m := deref(brand, ""), deref(model, "")
	if b == "" && m == "" {
		return ""
	}
	if b != "" && m != "" && strings.HasPrefix(strings.ToLower(m), strings.ToLower(b)) {
		return m
	}
	return strings.TrimSpace(b + " " + m)
}

// AppAvatar is a coloured initial for an app (colour derived from the ID).
func AppAvatar(id, name, cls string) HTML {
	h := 0
	for _, c := range id {
		h = (h*31 + int(c)) % 8
	}
	initial := "?"
	if t := strings.TrimSpace(name); t != "" {
		initial = strings.ToUpper(string([]rune(t)[0]))
	}
	return H(`<span class="avatar c%s %s" aria-hidden="true">%s</span>`, h, cls, initial)
}

func Empty(ic, title string, body any) HTML {
	var b HTML
	if body != nil && body != "" && body != HTML("") {
		b = H(`<div class="muted">%s</div>`, body)
	}
	return H(`<div class="empty">%s<strong>%s</strong>%s</div>`, Icon(ic, "big"), title, b)
}

// CardOpts describes a card with an icon title and optional right-side actions.
type CardOpts struct {
	Title, Ic, Tip, Cls string
	Actions             HTML
	Body                HTML
}

func Card(o CardOpts) HTML {
	var head HTML
	if o.Title != "" {
		var ic, tip HTML
		if o.Ic != "" {
			ic = Icon(o.Ic)
		}
		if o.Tip != "" {
			tip = Tip(o.Tip)
		}
		head = H(`<header class="card-head"><h2>%s%s%s</h2>%s</header>`, ic, o.Title, tip, o.Actions)
	}
	return H(`<section class="card %s">%s%s</section>`, o.Cls, head, o.Body)
}

// IconPost is a POST button (with CSRF) — the label shows as text/tooltip.
func IconPost(action, csrf, ic, label, cls, confirm string, hidden ...string) HTML {
	var conf, fields HTML
	if confirm != "" {
		conf = H(` data-confirm="%s"`, confirm)
	}
	for i := 0; i+1 < len(hidden); i += 2 {
		fields += H(`<input type="hidden" name="%s" value="%s" />`, hidden[i], hidden[i+1])
	}
	return H(`<form method="post" action="%s" class="inline"%s>%s%s
    <button type="submit" class="btn %s" title="%s" aria-label="%s">%s<span class="btn-text">%s</span></button>
  </form>`, action, conf, CSRFField(csrf), fields, cls, label, label, Icon(ic), label)
}
