package crashdash

import (
	"fmt"
	"html"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// HTML is markup that is already safe to output.
type HTML string

// H is a tiny auto-escaping template:  H(`<p>%s</p>`, userText)
// Use only %s verbs. Arguments are escaped unless they are HTML (or []HTML).
// Strings, numbers and *string are escaped; nil and a nil *string render as nothing.
func H(format string, args ...any) HTML {
	out := make([]any, len(args))
	for i, a := range args {
		out[i] = render(a)
	}
	return HTML(fmt.Sprintf(format, out...))
}

func render(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case HTML:
		return string(t)
	case []HTML:
		var b strings.Builder
		for _, x := range t {
			b.WriteString(string(x))
		}
		return b.String()
	case string:
		return html.EscapeString(t)
	case *string:
		if t == nil {
			return ""
		}
		return html.EscapeString(*t)
	case int:
		return strconv.Itoa(t)
	case int64:
		return strconv.FormatInt(t, 10)
	case *int64:
		if t == nil {
			return ""
		}
		return strconv.FormatInt(*t, 10)
	default:
		return html.EscapeString(fmt.Sprint(t))
	}
}

// Each maps a slice to markup.
func Each[T any](items []T, fn func(T) HTML) []HTML {
	out := make([]HTML, len(items))
	for i, x := range items {
		out[i] = fn(x)
	}
	return out
}

// If returns a when cond is true, otherwise nothing.
func If(cond bool, a HTML) HTML {
	if cond {
		return a
	}
	return ""
}

// TimeTag is a <time> element; app.js rewrites it into the browser's local time zone.
func TimeTag(ms int64, mode string) HTML {
	if ms == 0 {
		return `<span class="muted">—</span>`
	}
	t := time.UnixMilli(ms).UTC()
	iso := t.Format("2006-01-02T15:04:05.000Z")
	return H(`<time datetime="%s" data-mode="%s">%s UTC</time>`, iso, mode, t.Format("2006-01-02 15:04"))
}

// TimePtr is TimeTag for a nullable time.
func TimePtr(ms *int64, mode string) HTML {
	if ms == nil {
		return TimeTag(0, mode)
	}
	return TimeTag(*ms, mode)
}

// QS builds a query string from key/value pairs, skipping empty values. Order is kept.
func QS(kv ...string) string {
	var parts []string
	for i := 0; i+1 < len(kv); i += 2 {
		if kv[i+1] != "" {
			parts = append(parts, url.QueryEscape(kv[i])+"="+url.QueryEscape(kv[i+1]))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return "?" + strings.Join(parts, "&")
}
