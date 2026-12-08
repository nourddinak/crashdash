package crashdash

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ParsedReport is the subset of an ACRA JSON report (ReportFormat.JSON) that is stored.
type ParsedReport struct {
	ReportID       *string
	PackageName    *string
	CrashAt        *int64
	VersionCode    *int64
	VersionName    *string
	AndroidVersion *string
	Brand          *string
	Model          *string
	StackTrace     string
	Thread         *string
	CustomData     map[string]string
	InstallHash    *string
	Foreground     *bool
	IsSilent       *bool
}

// ReportError is a client error with an HTTP status.
type ReportError struct {
	Status int
	Msg    string
}

func (e *ReportError) Error() string { return e.Msg }

func reportErr(status int, format string, args ...any) *ReportError {
	return &ReportError{Status: status, Msg: fmt.Sprintf(format, args...)}
}

const (
	maxStack       = 256 * 1024
	maxCustomKeys  = 50
	maxCustomValue = 1000
)

func truncRunes(s string, max int) string {
	if len(s) <= max {
		return s
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}

// str turns a JSON value into a trimmed, length-limited string (numbers/bools allowed).
func str(v any, max int) *string {
	var s string
	switch t := v.(type) {
	case string:
		s = t
	case json.Number:
		s = t.String()
	case bool:
		s = strconv.FormatBool(t)
	default:
		return nil
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	s = truncRunes(s, max)
	return &s
}

var (
	trueRe  = regexp.MustCompile(`(?i)^(true|1|yes|foreground)$`)
	falseRe = regexp.MustCompile(`(?i)^(false|0|no|background)$`)
	keyRe   = regexp.MustCompile(`^[\w.\-]+$`)
)

func boolish(v any) *bool {
	var b bool
	switch t := v.(type) {
	case bool:
		b = t
	case string:
		switch {
		case trueRe.MatchString(t):
			b = true
		case falseRe.MatchString(t):
			b = false
		default:
			return nil
		}
	default:
		return nil
	}
	return &b
}

var acraTimeLayouts = []string{
	time.RFC3339Nano,
	"2006-01-02T15:04:05.000-0700",
	"2006-01-02T15:04:05-0700",
	"2006-01-02T15:04:05.000Z07:00",
}

// crashTime parses an ACRA date and ignores obviously wrong device clocks.
func crashTime(v any, now time.Time) *int64 {
	s, ok := v.(string)
	if !ok {
		return nil
	}
	for _, layout := range acraTimeLayouts {
		if t, err := time.Parse(layout, s); err == nil {
			if t.After(now.Add(24*time.Hour)) || t.Before(time.Date(2010, 1, 1, 0, 0, 0, 0, time.UTC)) {
				return nil
			}
			ms := t.UnixMilli()
			return &ms
		}
	}
	return nil
}

// ParseACRAReport validates and extracts the fields we store.
func ParseACRAReport(body []byte, now time.Time) (*ParsedReport, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var raw any
	if err := dec.Decode(&raw); err != nil {
		return nil, reportErr(400, "Body is not valid JSON") // never echo the body back or log it
	}
	r, ok := raw.(map[string]any)
	if !ok {
		return nil, reportErr(400, "Report must be a JSON object")
	}
	stack, _ := r["STACK_TRACE"].(string)
	if strings.TrimSpace(stack) == "" {
		return nil, reportErr(400, "STACK_TRACE is required")
	}
	if len(stack) > maxStack {
		return nil, reportErr(413, "STACK_TRACE too large")
	}

	p := &ParsedReport{StackTrace: stack, CustomData: map[string]string{}}
	if v, present := r["APP_VERSION_CODE"]; present {
		var n int64
		var err error
		switch t := v.(type) {
		case json.Number:
			n, err = strconv.ParseInt(t.String(), 10, 64)
		case string:
			n, err = strconv.ParseInt(strings.TrimSpace(t), 10, 64)
		default:
			err = fmt.Errorf("bad type")
		}
		if err != nil || n < 0 || n > 2_100_000_000 {
			return nil, reportErr(400, "APP_VERSION_CODE must be an integer")
		}
		p.VersionCode = &n
	}

	if cd, present := r["CUSTOM_DATA"]; present && cd != nil {
		m, ok := cd.(map[string]any)
		if !ok {
			return nil, reportErr(400, "CUSTOM_DATA must be an object")
		}
		if len(m) > maxCustomKeys {
			return nil, reportErr(400, "CUSTOM_DATA has more than %d keys", maxCustomKeys)
		}
		for k, v := range m {
			key := truncRunes(strings.TrimSpace(k), 64)
			val := str(v, maxCustomValue)
			if key != "" && val != nil && keyRe.MatchString(key) {
				p.CustomData[key] = *val
			}
		}
	}

	if td, ok := r["THREAD_DETAILS"].(map[string]any); ok {
		p.Thread = str(td["name"], 120)
	} else {
		p.Thread = str(r["THREAD_DETAILS"], 120)
	}

	for _, k := range []string{"foreground", "app_in_foreground", "is_foreground"} {
		if v, ok := p.CustomData[k]; ok {
			p.Foreground = boolish(v)
			break
		}
	}

	p.ReportID = str(r["REPORT_ID"], 64)
	p.PackageName = str(r["PACKAGE_NAME"], 255)
	p.CrashAt = crashTime(r["USER_CRASH_DATE"], now)
	p.VersionName = str(r["APP_VERSION_NAME"], 100)
	p.AndroidVersion = str(r["ANDROID_VERSION"], 20)
	p.Brand = str(r["BRAND"], 60)
	p.Model = str(r["PHONE_MODEL"], 100)
	p.IsSilent = boolish(r["IS_SILENT"])
	// Only "distinct users" are needed, so store a hash of ACRA's random installation ID.
	if id := str(r["INSTALLATION_ID"], 100); id != nil {
		h := SHA256Hex("install|" + *id)[:32]
		p.InstallHash = &h
	}
	return p, nil
}
