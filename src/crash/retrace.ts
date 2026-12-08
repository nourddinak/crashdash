import { parseFrame } from './stacktrace.js';

/**
 * Minimal R8/ProGuard mapping.txt reader and stack trace deobfuscator ("retrace").
 *
 * Format reminder:
 *   com.example.Foo -> a.b:
 *   # {"id":"sourceFile","fileName":"Foo.kt"}
 *       int count -> a                                  (field: ignored)
 *       1:3:void bar(int):10:12 -> a                    (obf lines 1-3 -> original 10-12)
 *       4:4:void com.example.Util.inlined():55:55 -> a  (inlined from another class)
 *       4:4:void bar(int):13 -> a                       (...into this one, same obf range)
 *       void baz() -> b                                 (no line info)
 */

interface MethodEntry {
  obfStart: number | null;
  obfEnd: number | null;
  origClass: string | null; // set when the method was inlined from another class
  origName: string;
  origStart: number | null;
  origEnd: number | null;
}

interface ClassEntry {
  original: string;
  sourceFile: string | null;
  methods: Map<string, MethodEntry[]>;
}

export interface Mapping {
  classes: Map<string, ClassEntry>; // obfuscated name -> entry
  sourceFiles: Map<string, string>; // original class -> source file name
}

const CLASS_RE = /^(\S+) -> (\S+):$/;
const METHOD_RE = /^\s+(?:(\d+):(\d+):)?\S+ ([^\s(]+)\([^)]*\)(?::(\d+)(?::(\d+))?)? -> (\S+)$/;
const SOURCE_FILE_RE = /^\s*#\s*(\{.*"id"\s*:\s*"sourceFile".*\})\s*$/;

export function parseMapping(text: string): Mapping {
  const classes = new Map<string, ClassEntry>();
  const sourceFiles = new Map<string, string>();
  let current: ClassEntry | null = null;
  for (const line of text.split(/\r?\n/)) {
    if (!line) continue;
    // R8 metadata right after a class line: # {"id":"sourceFile","fileName":"Foo.kt"}
    const sf = SOURCE_FILE_RE.exec(line);
    if (sf) {
      try {
        const fileName = JSON.parse(sf[1]).fileName;
        if (current && typeof fileName === 'string') {
          current.sourceFile = fileName;
          sourceFiles.set(current.original, fileName);
        }
      } catch {
        /* ignore malformed metadata */
      }
      continue;
    }
    if (line[0] === '#') continue;
    if (line[0] !== ' ' && line[0] !== '\t') {
      const m = CLASS_RE.exec(line);
      if (m) {
        current = { original: m[1], sourceFile: null, methods: new Map() };
        classes.set(m[2], current);
      } else current = null;
      continue;
    }
    if (!current) continue;
    const m = METHOD_RE.exec(line);
    if (!m) continue; // field or other metadata
    const fullName = m[3];
    const dot = fullName.lastIndexOf('.');
    const entry: MethodEntry = {
      obfStart: m[1] ? Number(m[1]) : null,
      obfEnd: m[2] ? Number(m[2]) : null,
      origClass: dot > 0 ? fullName.slice(0, dot) : null,
      origName: dot > 0 ? fullName.slice(dot + 1) : fullName,
      origStart: m[4] ? Number(m[4]) : null,
      origEnd: m[5] ? Number(m[5]) : null,
    };
    const obf = m[6];
    const list = current.methods.get(obf);
    if (list) list.push(entry);
    else current.methods.set(obf, [entry]);
  }
  return { classes, sourceFiles };
}

/** Quick sanity check used to reject uploads that are clearly not a mapping file. */
export function looksLikeMapping(text: string): boolean {
  return text.split(/\r?\n/, 2000).some((l) => CLASS_RE.test(l));
}

function originalLine(e: MethodEntry, line: number | null): number | null {
  if (line === null) return e.origStart;
  if (e.origStart === null) return line; // line numbers were not changed
  if (e.obfStart !== null && e.origEnd !== null && e.origEnd !== e.origStart) {
    return e.origStart + (line - e.obfStart);
  }
  return e.origStart;
}

function fileFor(mapping: Mapping, cls: string, fallback: string): string {
  const known = mapping.sourceFiles.get(cls);
  if (known) return known;
  if (fallback === 'SourceFile' || fallback === 'Unknown Source' || fallback === '') {
    const simple = cls.slice(cls.lastIndexOf('.') + 1).split('$')[0];
    return `${simple}.java`;
  }
  return fallback;
}

/** Deobfuscates one frame into one or more frames (more when R8 inlined methods). */
function retraceFrame(mapping: Mapping, cls: string, method: string, location: string, line: number | null): string[] | null {
  const ce = mapping.classes.get(cls);
  if (!ce) return null;
  const entries = ce.methods.get(method) ?? [];
  const fileHint = location.split(':')[0];
  const ranged =
    line === null ? [] : entries.filter((e) => e.obfStart !== null && e.obfEnd !== null && line >= e.obfStart && line <= e.obfEnd);
  if (!ranged.length) {
    // No line-range match: prefer entries without line info; if they all agree on one name use it,
    // otherwise list the alternatives (like the official retrace tool does).
    const unranged = entries.filter((e) => e.obfStart === null);
    const pool = unranged.length ? unranged : entries;
    const names = [...new Set(pool.map((e) => (e.origClass ? `${e.origClass}.` : `${ce.original}.`) + e.origName))];
    const lineSuffix = line !== null ? `:${line}` : '';
    if (names.length === 1) {
      const realClass = pool[0].origClass ?? ce.original;
      const ol = pool[0].obfStart === null ? line : null;
      return [`at ${names[0]}(${fileFor(mapping, realClass, fileHint)}${ol !== null ? ':' + ol : ''})`];
    }
    const shortNames = names.map((n) => n.slice(n.lastIndexOf('.') + 1));
    const label = names.length ? `${ce.original}.${shortNames.join(' | ')}` : `${ce.original}.${method}`;
    return [`at ${label}(${fileFor(mapping, ce.original, fileHint)}${lineSuffix})`];
  }
  // R8 lists inlined frames innermost first, all sharing the same obfuscated range.
  const first = ranged[0];
  const chain = ranged.filter((c) => c.obfStart === first.obfStart && c.obfEnd === first.obfEnd);
  return chain.map((e) => {
    const realClass = e.origClass ?? ce.original;
    const ol = originalLine(e, line);
    const file = fileFor(mapping, realClass, location.split(':')[0]);
    return `at ${realClass}.${e.origName}(${file}${ol !== null ? ':' + ol : ''})`;
  });
}

function retraceClassName(mapping: Mapping, name: string): string {
  return mapping.classes.get(name)?.original ?? name;
}

/** Returns the deobfuscated stack trace. Lines that cannot be mapped are kept as-is. */
export function retrace(text: string, mapping: Mapping): string {
  const out: string[] = [];
  for (const line of text.split(/\r?\n/)) {
    const frame = parseFrame(line);
    if (frame) {
      const indent = /^\s*/.exec(line)![0] || '\t';
      const mapped = retraceFrame(mapping, frame.cls, frame.method, frame.location, frame.line);
      if (mapped) for (const m of mapped) out.push(indent + m);
      else out.push(line);
      continue;
    }
    // Exception header lines: "a.b.c: message", "Caused by: a.b.c: message", "Suppressed: a.b.c"
    const hm = /^(\s*(?:Caused by: |Suppressed: )?)([\w$.]+)(:.*)?$/.exec(line);
    if (hm) out.push(hm[1] + retraceClassName(mapping, hm[2]) + (hm[3] ?? ''));
    else out.push(line);
  }
  return out.join('\n');
}
