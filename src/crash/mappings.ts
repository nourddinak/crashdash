import zlib from 'node:zlib';
import type { DB } from '../db.js';
import { parseMapping, retrace, type Mapping } from './retrace.js';

/** Parsed mappings are large; keep only a few in memory. */
const CACHE_SIZE = 4;
const cache = new Map<string, Mapping | null>();

function key(appId: string, versionCode: number): string {
  return `${appId}|${versionCode}`;
}

export function saveMapping(db: DB, appId: string, versionCode: number, versionName: string | null, text: string): void {
  const gz = zlib.gzipSync(Buffer.from(text, 'utf8'), { level: 6 });
  db.prepare(
    `INSERT INTO mappings (app_id, version_code, version_name, uploaded_at, size, data) VALUES (?, ?, ?, ?, ?, ?)
     ON CONFLICT (app_id, version_code) DO UPDATE SET version_name = excluded.version_name,
       uploaded_at = excluded.uploaded_at, size = excluded.size, data = excluded.data`,
  ).run(appId, versionCode, versionName, Date.now(), Buffer.byteLength(text), gz);
  cache.delete(key(appId, versionCode));
}

export function deleteMapping(db: DB, appId: string, versionCode: number): void {
  db.prepare('DELETE FROM mappings WHERE app_id = ? AND version_code = ?').run(appId, versionCode);
  cache.delete(key(appId, versionCode));
}

export function clearMappingCache(): void {
  cache.clear();
}

export function getMapping(db: DB, appId: string, versionCode: number | null): Mapping | null {
  if (versionCode === null) return null;
  const k = key(appId, versionCode);
  if (cache.has(k)) {
    const v = cache.get(k)!;
    cache.delete(k); // refresh LRU position
    cache.set(k, v);
    return v;
  }
  const row = db.prepare('SELECT data FROM mappings WHERE app_id = ? AND version_code = ?').get(appId, versionCode) as
    | { data: Buffer }
    | undefined;
  const mapping = row ? parseMapping(zlib.gunzipSync(row.data).toString('utf8')) : null;
  cache.set(k, mapping);
  while (cache.size > CACHE_SIZE) cache.delete(cache.keys().next().value!);
  return mapping;
}

/** Deobfuscated trace if a mapping exists for that version, otherwise null. */
export function deobfuscate(db: DB, appId: string, versionCode: number | null, trace: string): string | null {
  const mapping = getMapping(db, appId, versionCode);
  return mapping ? retrace(trace, mapping) : null;
}
