package crashdash

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
)

// Minimal R8/ProGuard mapping.txt reader and stack trace deobfuscator ("retrace").
//
// Format reminder:
//
//	com.example.Foo -> a.b:
//	# {"id":"sourceFile","fileName":"Foo.kt"}
//	    int count -> a                                  (field: ignored)
//	    1:3:void bar(int):10:12 -> a                    (obf lines 1-3 -> original 10-12)
//	    4:4:void com.example.Util.inlined():55:55 -> a  (inlined from another class)
//	    4:4:void bar(int):13 -> a                       (...into this one, same obf range)
//	    void baz() -> b                                 (no line info)

type methodEntry struct {
	obfStart, obfEnd   *int
	origClass          string // set when the method was inlined from another class
	origName           string
	origStart, origEnd *int
}

type classEntry struct {
	original string
	methods  map[string][]methodEntry
}

// Mapping is a parsed mapping.txt.
type Mapping struct {
	classes     map[string]*classEntry // obfuscated name -> entry
	sourceFiles map[string]string      // original class -> source file name
}

var (
	classRe      = regexp.MustCompile(`^(\S+) -> (\S+):$`)
	methodRe     = regexp.MustCompile(`^\s+(?:(\d+):(\d+):)?\S+ ([^\s(]+)\([^)]*\)(?::(\d+)(?::(\d+))?)? -> (\S+)$`)
	sourceFileRe = regexp.MustCompile(`^\s*#\s*(\{.*"id"\s*:\s*"sourceFile".*\})\s*$`)
)

func optInt(s string) *int {
	if s == "" {
		return nil
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return nil
	}
	return &n
}

// ParseMapping parses mapping.txt text.
func ParseMapping(text string) *Mapping {
	m := &Mapping{classes: map[string]*classEntry{}, sourceFiles: map[string]string{}}
	var cur *classEntry
	for _, line := range splitLines(text) {
		if line == "" {
			continue
		}
		// R8 metadata right after a class line: # {"id":"sourceFile","fileName":"Foo.kt"}
		if sf := sourceFileRe.FindStringSubmatch(line); sf != nil {
			var meta struct {
				FileName string `json:"fileName"`
			}
			if json.Unmarshal([]byte(sf[1]), &meta) == nil && cur != nil && meta.FileName != "" {
				m.sourceFiles[cur.original] = meta.FileName
			}
			continue
		}
		if line[0] == '#' {
			continue
		}
		if line[0] != ' ' && line[0] != '\t' {
			if c := classRe.FindStringSubmatch(line); c != nil {
				cur = &classEntry{original: c[1], methods: map[string][]methodEntry{}}
				m.classes[c[2]] = cur
			} else {
				cur = nil
			}
			continue
		}
		if cur == nil {
			continue
		}
		mm := methodRe.FindStringSubmatch(line)
		if mm == nil {
			continue // field or other metadata
		}
		full := mm[3]
		e := methodEntry{obfStart: optInt(mm[1]), obfEnd: optInt(mm[2]), origName: full, origStart: optInt(mm[4]), origEnd: optInt(mm[5])}
		if dot := strings.LastIndex(full, "."); dot > 0 {
			e.origClass, e.origName = full[:dot], full[dot+1:]
		}
		cur.methods[mm[6]] = append(cur.methods[mm[6]], e)
	}
	return m
}

// LooksLikeMapping is a quick sanity check to reject uploads that clearly aren't a mapping file.
func LooksLikeMapping(text string) bool {
	lines := splitLines(text)
	if len(lines) > 2000 {
		lines = lines[:2000]
	}
	for _, l := range lines {
		if classRe.MatchString(l) {
			return true
		}
	}
	return false
}

func originalLine(e methodEntry, line *int) *int {
	if line == nil {
		return e.origStart
	}
	if e.origStart == nil {
		return line // line numbers were not changed
	}
	if e.obfStart != nil && e.origEnd != nil && *e.origEnd != *e.origStart {
		n := *e.origStart + (*line - *e.obfStart)
		return &n
	}
	return e.origStart
}

func (m *Mapping) fileFor(cls, fallback string) string {
	if known, ok := m.sourceFiles[cls]; ok {
		return known
	}
	if fallback == "SourceFile" || fallback == "Unknown Source" || fallback == "" {
		simple := cls[strings.LastIndex(cls, ".")+1:]
		simple = strings.SplitN(simple, "$", 2)[0]
		return simple + ".java"
	}
	return fallback
}

func lineSuffix(n *int) string {
	if n == nil {
		return ""
	}
	return ":" + strconv.Itoa(*n)
}

// retraceFrame deobfuscates one frame into one or more frames (more when R8 inlined methods).
func (m *Mapping) retraceFrame(f *Frame) []string {
	ce := m.classes[f.Class]
	if ce == nil {
		return nil
	}
	entries := ce.methods[f.Method]
	fileHint := strings.SplitN(f.Location, ":", 2)[0]
	var ranged []methodEntry
	if f.Line != nil {
		for _, e := range entries {
			if e.obfStart != nil && e.obfEnd != nil && *f.Line >= *e.obfStart && *f.Line <= *e.obfEnd {
				ranged = append(ranged, e)
			}
		}
	}
	if len(ranged) == 0 {
		// No line-range match: prefer entries without line info; if they all agree on one name use it,
		// otherwise list the alternatives (like the official retrace tool does).
		var pool []methodEntry
		for _, e := range entries {
			if e.obfStart == nil {
				pool = append(pool, e)
			}
		}
		if len(pool) == 0 {
			pool = entries
		}
		var names []string
		seen := map[string]bool{}
		for _, e := range pool {
			cls := ce.original
			if e.origClass != "" {
				cls = e.origClass
			}
			n := cls + "." + e.origName
			if !seen[n] {
				seen[n] = true
				names = append(names, n)
			}
		}
		if len(names) == 1 {
			realClass := ce.original
			if pool[0].origClass != "" {
				realClass = pool[0].origClass
			}
			var ol *int
			if pool[0].obfStart == nil {
				ol = f.Line
			}
			return []string{"at " + names[0] + "(" + m.fileFor(realClass, fileHint) + lineSuffix(ol) + ")"}
		}
		label := ce.original + "." + f.Method
		if len(names) > 0 {
			short := make([]string, len(names))
			for i, n := range names {
				short[i] = n[strings.LastIndex(n, ".")+1:]
			}
			label = ce.original + "." + strings.Join(short, " | ")
		}
		return []string{"at " + label + "(" + m.fileFor(ce.original, fileHint) + lineSuffix(f.Line) + ")"}
	}
	// R8 lists inlined frames innermost first, all sharing the same obfuscated range.
	first := ranged[0]
	var out []string
	for _, e := range ranged {
		if *e.obfStart != *first.obfStart || *e.obfEnd != *first.obfEnd {
			continue
		}
		realClass := ce.original
		if e.origClass != "" {
			realClass = e.origClass
		}
		out = append(out, "at "+realClass+"."+e.origName+"("+m.fileFor(realClass, fileHint)+lineSuffix(originalLine(e, f.Line))+")")
	}
	return out
}

var (
	indentRe     = regexp.MustCompile(`^\s*`)
	headerLineRe = regexp.MustCompile(`^(\s*(?:Caused by: |Suppressed: )?)([\w$.]+)(:.*)?$`)
)

// Retrace returns the deobfuscated stack trace. Lines that cannot be mapped are kept as-is.
func Retrace(text string, m *Mapping) string {
	var out []string
	for _, line := range splitLines(text) {
		if f := ParseFrame(line); f != nil {
			indent := indentRe.FindString(line)
			if indent == "" {
				indent = "\t"
			}
			if mapped := m.retraceFrame(f); mapped != nil {
				for _, x := range mapped {
					out = append(out, indent+x)
				}
			} else {
				out = append(out, line)
			}
			continue
		}
		// Exception header lines: "a.b.c: message", "Caused by: a.b.c: message", "Suppressed: a.b.c"
		if hm := headerLineRe.FindStringSubmatch(line); hm != nil {
			name := hm[2]
			if ce := m.classes[name]; ce != nil {
				name = ce.original
			}
			out = append(out, hm[1]+name+hm[3])
		} else {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}
