import { sha256Hex } from '../security/crypto.js';

export interface Frame {
  cls: string;
  method: string;
  location: string; // "Foo.kt:12", "SourceFile:3", "Native Method", "Unknown Source"
  line: number | null;
}

export interface TraceSection {
  kind: 'top' | 'cause' | 'suppressed';
  header: string; // e.g. "java.lang.IllegalStateException: boom"
  exceptionClass: string;
  message: string;
  frames: Frame[];
}

const FRAME_RE = /^\s*at\s+(?:[\w.$-]+\/)?([^\s(]+)\.([^\s.(]+)\(([^)]*)\)\s*$/;
const HEADER_RE = /^(?:\s*(Caused by|Suppressed):\s*)?([\w$.]+(?:Exception|Error|Throwable|[A-Z][\w$]*))(?::\s?(.*))?$/;

export function parseFrame(line: string): Frame | null {
  const m = FRAME_RE.exec(line);
  if (!m) return null;
  const location = m[3];
  const lm = /:(\d+)$/.exec(location);
  return { cls: m[1], method: m[2], location, line: lm ? Number(lm[1]) : null };
}

/** Splits a Java/Kotlin stack trace into its exception sections. Tolerant of junk. */
export function parseStackTrace(text: string): TraceSection[] {
  const sections: TraceSection[] = [];
  let current: TraceSection | null = null;
  for (const rawLine of text.split(/\r?\n/)) {
    const line = rawLine.replace(/\s+$/, '');
    if (!line.trim()) continue;
    const frame = parseFrame(line);
    if (frame) {
      current?.frames.push(frame);
      continue;
    }
    if (/^\s*\.\.\. \d+ more$/.test(line)) continue;
    const trimmed = line.trim();
    const isCause = trimmed.startsWith('Caused by:');
    const isSuppressed = trimmed.startsWith('Suppressed:');
    if (current === null || isCause || isSuppressed) {
      const m = HEADER_RE.exec(trimmed);
      const body = trimmed.replace(/^(Caused by|Suppressed):\s*/, '');
      const colon = body.indexOf(':');
      const exceptionClass = m?.[2] ?? (colon > 0 ? body.slice(0, colon) : body);
      current = {
        kind: isCause ? 'cause' : isSuppressed ? 'suppressed' : current === null ? 'top' : 'cause',
        header: body,
        exceptionClass: exceptionClass.trim(),
        message: colon > 0 ? body.slice(colon + 1).trim() : '',
        frames: [],
      };
      sections.push(current);
    } else if (current.frames.length === 0) {
      // Multi-line exception message: append to the header.
      current.message += '\n' + trimmed;
      current.header += '\n' + trimmed;
    }
  }
  return sections;
}

/** The innermost "Caused by" — usually the real reason for the crash. */
export function rootCause(sections: TraceSection[]): TraceSection | null {
  const chain = sections.filter((s) => s.kind !== 'suppressed');
  return chain.length ? chain[chain.length - 1] : null;
}

/**
 * Removes build-to-build noise from a frame: line numbers are not used at all, and
 * compiler-generated lambda/anonymous class suffixes are normalized.
 */
export function normalizeFrame(f: Frame): string {
  const cls = f.cls
    .replace(/\$\$ExternalSynthetic[A-Za-z]+\d*/g, '$$Synthetic')
    .replace(/\$\$Lambda\$?[\w/]*/g, '$$Lambda')
    .replace(/\$\d+/g, '$$N');
  const method = f.method.replace(/\$lambda\$\d+/g, '$$lambda').replace(/\$\d+$/, '');
  return `${cls}.${method}`;
}

export interface Fingerprint {
  hash: string;
  exceptionClass: string;
  title: string;
}

const TOP_APP_FRAMES = 3;

/**
 * Fingerprint = root-cause exception class + the top 3 frames from the app's own package
 * (or the top 3 frames overall if none of the frames are from the app).
 */
export function fingerprint(text: string, appPackage: string): Fingerprint {
  const sections = parseStackTrace(text);
  const root = rootCause(sections);
  if (!root) {
    const first = text.trim().split(/\r?\n/)[0] ?? '';
    return { hash: sha256Hex('raw|' + first).slice(0, 32), exceptionClass: 'Unknown', title: trimTitle(first || 'Unknown crash') };
  }
  // A "Caused by" with only "... N more" shares frames with the section above it.
  let frames = root.frames;
  if (!frames.length) {
    const chain = sections.filter((s) => s.kind !== 'suppressed');
    for (let i = chain.length - 2; i >= 0 && !frames.length; i--) frames = chain[i].frames;
  }
  const prefix = appPackage + '.';
  const appFrames = frames.filter((f) => f.cls.startsWith(prefix));
  const chosen = (appFrames.length ? appFrames : frames).slice(0, TOP_APP_FRAMES).map(normalizeFrame);
  const hash = sha256Hex([root.exceptionClass, ...chosen].join('|')).slice(0, 32);
  const msg = root.message.split('\n')[0];
  return { hash, exceptionClass: root.exceptionClass, title: trimTitle(msg ? `${root.exceptionClass}: ${msg}` : root.exceptionClass) };
}

function trimTitle(s: string): string {
  const one = s.replace(/\s+/g, ' ').trim();
  return one.length > 200 ? one.slice(0, 199) + '…' : one;
}
