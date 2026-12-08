import { sha256Hex } from '../security/crypto.js';

/** The subset of an ACRA JSON report (ReportFormat.JSON) that we store. */
export interface ParsedReport {
  reportId: string | null;
  packageName: string | null;
  crashAt: number | null;
  versionCode: number | null;
  versionName: string | null;
  androidVersion: string | null;
  brand: string | null;
  model: string | null;
  stackTrace: string;
  thread: string | null;
  customData: Record<string, string>;
  installHash: string | null;
  foreground: boolean | null;
  isSilent: boolean | null;
}

export class ReportError extends Error {
  constructor(
    public readonly status: number,
    message: string,
  ) {
    super(message);
  }
}

const MAX_STACK = 256 * 1024;
const MAX_CUSTOM_KEYS = 50;
const MAX_CUSTOM_VALUE = 1000;

function str(v: unknown, max = 200): string | null {
  if (typeof v === 'number' || typeof v === 'boolean') v = String(v);
  if (typeof v !== 'string') return null;
  const t = v.trim();
  return t ? t.slice(0, max) : null;
}

function boolish(v: unknown): boolean | null {
  if (typeof v === 'boolean') return v;
  if (typeof v === 'string') {
    if (/^(true|1|yes|foreground)$/i.test(v)) return true;
    if (/^(false|0|no|background)$/i.test(v)) return false;
  }
  return null;
}

/** Parses an ACRA date (ISO-8601 with offset). Ignores obviously wrong device clocks. */
function crashTime(v: unknown, now: number): number | null {
  if (typeof v !== 'string') return null;
  const t = Date.parse(v);
  if (!Number.isFinite(t)) return null;
  if (t > now + 24 * 3600_000 || t < Date.UTC(2010, 0, 1)) return null;
  return t;
}

export function parseAcraReport(body: unknown, now = Date.now()): ParsedReport {
  if (typeof body !== 'object' || body === null || Array.isArray(body)) {
    throw new ReportError(400, 'Report must be a JSON object');
  }
  const r = body as Record<string, unknown>;
  const stack = r.STACK_TRACE;
  if (typeof stack !== 'string' || !stack.trim()) throw new ReportError(400, 'STACK_TRACE is required');
  if (stack.length > MAX_STACK) throw new ReportError(413, 'STACK_TRACE too large');

  let versionCode: number | null = null;
  if (r.APP_VERSION_CODE !== undefined) {
    const n = Number(r.APP_VERSION_CODE);
    if (!Number.isInteger(n) || n < 0 || n > 2_100_000_000) throw new ReportError(400, 'APP_VERSION_CODE must be an integer');
    versionCode = n;
  }

  const customData: Record<string, string> = {};
  const cd = r.CUSTOM_DATA;
  if (cd !== undefined && cd !== null) {
    if (typeof cd !== 'object' || Array.isArray(cd)) throw new ReportError(400, 'CUSTOM_DATA must be an object');
    const entries = Object.entries(cd as Record<string, unknown>);
    if (entries.length > MAX_CUSTOM_KEYS) throw new ReportError(400, `CUSTOM_DATA has more than ${MAX_CUSTOM_KEYS} keys`);
    for (const [k, v] of entries) {
      const key = k.trim().slice(0, 64);
      const val = str(v, MAX_CUSTOM_VALUE);
      if (key && val !== null && /^[\w.\-]+$/.test(key)) customData[key] = val;
    }
  }

  let thread: string | null = null;
  const td = r.THREAD_DETAILS;
  if (td && typeof td === 'object' && !Array.isArray(td)) thread = str((td as Record<string, unknown>).name, 120);
  else thread = str(td, 120);

  const installationId = str(r.INSTALLATION_ID, 100);
  const foreground = boolish(customData.foreground ?? customData.app_in_foreground ?? customData.is_foreground);

  return {
    reportId: str(r.REPORT_ID, 64),
    packageName: str(r.PACKAGE_NAME, 255),
    crashAt: crashTime(r.USER_CRASH_DATE, now),
    versionCode,
    versionName: str(r.APP_VERSION_NAME, 100),
    androidVersion: str(r.ANDROID_VERSION, 20),
    brand: str(r.BRAND, 60),
    model: str(r.PHONE_MODEL, 100),
    stackTrace: stack,
    thread,
    customData,
    // We only need "distinct users", so store a hash of ACRA's random installation ID.
    installHash: installationId ? sha256Hex('install|' + installationId).slice(0, 32) : null,
    foreground,
    isSilent: boolish(r.IS_SILENT),
  };
}
