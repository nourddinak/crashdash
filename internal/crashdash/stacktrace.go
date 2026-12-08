package crashdash

import (
	"regexp"
	"strconv"
	"strings"
)

// Frame is one "at ..." line of a Java/Kotlin stack trace.
type Frame struct {
	Class    string
	Method   string
	Location string // "Foo.kt:12", "SourceFile:3", "Native Method", "Unknown Source"
	Line     *int
}

// TraceSection is one exception in the trace (top, "Caused by", "Suppressed").
type TraceSection struct {
	Kind           string // "top" | "cause" | "suppressed"
	Header         string
	ExceptionClass string
	Message        string
	Frames         []Frame
}

var (
	frameRe   = regexp.MustCompile(`^\s*at\s+(?:[\w.$-]+/)?([^\s(]+)\.([^\s.(]+)\(([^)]*)\)\s*$`)
	headerRe  = regexp.MustCompile(`^(?:\s*(Caused by|Suppressed):\s*)?([\w$.]+(?:Exception|Error|Throwable|[A-Z][\w$]*))(?::\s?(.*))?$`)
	lineNumRe = regexp.MustCompile(`:(\d+)$`)
	moreRe    = regexp.MustCompile(`^\s*\.\.\. \d+ more$`)
	prefixRe  = regexp.MustCompile(`^(Caused by|Suppressed):\s*`)
)

// ParseFrame parses an "at ..." line, or returns nil.
func ParseFrame(line string) *Frame {
	m := frameRe.FindStringSubmatch(line)
	if m == nil {
		return nil
	}
	f := &Frame{Class: m[1], Method: m[2], Location: m[3]}
	if lm := lineNumRe.FindStringSubmatch(m[3]); lm != nil {
		n, _ := strconv.Atoi(lm[1])
		f.Line = &n
	}
	return f
}

func splitLines(s string) []string {
	return strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
}

// ParseStackTrace splits a trace into its exception sections. Tolerant of junk.
func ParseStackTrace(text string) []*TraceSection {
	var sections []*TraceSection
	var cur *TraceSection
	for _, raw := range splitLines(text) {
		line := strings.TrimRight(raw, " \t\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		if f := ParseFrame(line); f != nil {
			if cur != nil {
				cur.Frames = append(cur.Frames, *f)
			}
			continue
		}
		if moreRe.MatchString(line) {
			continue
		}
		trimmed := strings.TrimSpace(line)
		isCause := strings.HasPrefix(trimmed, "Caused by:")
		isSuppressed := strings.HasPrefix(trimmed, "Suppressed:")
		if cur == nil || isCause || isSuppressed {
			body := prefixRe.ReplaceAllString(trimmed, "")
			colon := strings.Index(body, ":")
			cls := body
			if colon > 0 {
				cls = body[:colon]
			}
			if m := headerRe.FindStringSubmatch(trimmed); m != nil {
				cls = m[2]
			}
			kind := "cause"
			switch {
			case isCause:
				kind = "cause"
			case isSuppressed:
				kind = "suppressed"
			case cur == nil:
				kind = "top"
			}
			msg := ""
			if colon > 0 {
				msg = strings.TrimSpace(body[colon+1:])
			}
			cur = &TraceSection{Kind: kind, Header: body, ExceptionClass: strings.TrimSpace(cls), Message: msg}
			sections = append(sections, cur)
		} else if len(cur.Frames) == 0 {
			// Multi-line exception message: append to the header.
			cur.Message += "\n" + trimmed
			cur.Header += "\n" + trimmed
		}
	}
	return sections
}

// RootCause is the innermost "Caused by" — usually the real reason for the crash.
func RootCause(sections []*TraceSection) *TraceSection {
	var last *TraceSection
	for _, s := range sections {
		if s.Kind != "suppressed" {
			last = s
		}
	}
	return last
}

var (
	syntheticRe  = regexp.MustCompile(`\$\$ExternalSynthetic[A-Za-z]+\d*`)
	lambdaClsRe  = regexp.MustCompile(`\$\$Lambda\$?[\w/]*`)
	anonClsRe    = regexp.MustCompile(`\$\d+`)
	lambdaMethRe = regexp.MustCompile(`\$lambda\$\d+`)
	trailNumRe   = regexp.MustCompile(`\$\d+$`)
)

// NormalizeFrame removes build-to-build noise: no line numbers, and compiler-generated
// lambda/anonymous-class suffixes are normalized.
func NormalizeFrame(f Frame) string {
	// "$$" in a replacement is a literal "$" (same as the JS version, so fingerprints match).
	cls := syntheticRe.ReplaceAllString(f.Class, "$$Synthetic")
	cls = lambdaClsRe.ReplaceAllString(cls, "$$Lambda")
	cls = anonClsRe.ReplaceAllString(cls, "$$N")
	method := lambdaMethRe.ReplaceAllString(f.Method, "$$lambda")
	method = trailNumRe.ReplaceAllString(method, "")
	return cls + "." + method
}

// Fingerprint identifies an issue.
type Fingerprint struct {
	Hash           string
	ExceptionClass string
	Title          string
}

const topAppFrames = 3

var spaceRe = regexp.MustCompile(`\s+`)

func trimTitle(s string) string {
	one := strings.TrimSpace(spaceRe.ReplaceAllString(s, " "))
	if r := []rune(one); len(r) > 200 {
		return string(r[:199]) + "…"
	}
	return one
}

// ComputeFingerprint = root-cause exception class + the top 3 frames from the app's own
// package (or the top 3 frames overall if none are from the app).
func ComputeFingerprint(text, appPackage string) Fingerprint {
	sections := ParseStackTrace(text)
	root := RootCause(sections)
	if root == nil {
		first := strings.TrimSpace(splitLines(strings.TrimSpace(text))[0])
		title := first
		if title == "" {
			title = "Unknown crash"
		}
		return Fingerprint{Hash: SHA256Hex("raw|" + first)[:32], ExceptionClass: "Unknown", Title: trimTitle(title)}
	}
	// A "Caused by" with only "... N more" shares frames with the section above it.
	frames := root.Frames
	if len(frames) == 0 {
		var chain []*TraceSection
		for _, s := range sections {
			if s.Kind != "suppressed" {
				chain = append(chain, s)
			}
		}
		for i := len(chain) - 2; i >= 0 && len(frames) == 0; i-- {
			frames = chain[i].Frames
		}
	}
	prefix := appPackage + "."
	var appFrames []Frame
	for _, f := range frames {
		if strings.HasPrefix(f.Class, prefix) {
			appFrames = append(appFrames, f)
		}
	}
	chosen := frames
	if len(appFrames) > 0 {
		chosen = appFrames
	}
	parts := []string{root.ExceptionClass}
	for i, f := range chosen {
		if i >= topAppFrames {
			break
		}
		parts = append(parts, NormalizeFrame(f))
	}
	msg := strings.SplitN(root.Message, "\n", 2)[0]
	title := root.ExceptionClass
	if msg != "" {
		title += ": " + msg
	}
	return Fingerprint{Hash: SHA256Hex(strings.Join(parts, "|"))[:32], ExceptionClass: root.ExceptionClass, Title: trimTitle(title)}
}
