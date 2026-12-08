import zlib from 'node:zlib';
import type { FastifyInstance, FastifyReply, FastifyRequest } from 'fastify';
import { parseAcraReport, ReportError } from '../crash/acra.js';
import { saveMapping } from '../crash/mappings.js';
import { looksLikeMapping } from '../crash/retrace.js';
import { storeReport, type AppRow } from '../crash/store.js';
import { audit } from '../audit.js';
import { sha256Hex } from '../security/crypto.js';
import crypto from 'node:crypto';
import type { Ctx } from '../server.js';

interface AuthedApp extends AppRow {
  ingest_key_hash: string;
  upload_token_hash: string;
}

declare module 'fastify' {
  interface FastifyRequest {
    apiApp?: AuthedApp;
  }
}

function parseBasic(header: string | undefined): { user: string; pass: string } | null {
  if (!header || !header.startsWith('Basic ')) return null;
  let decoded: string;
  try {
    decoded = Buffer.from(header.slice(6).trim(), 'base64').toString('utf8');
  } catch {
    return null;
  }
  const i = decoded.indexOf(':');
  if (i <= 0) return null;
  return { user: decoded.slice(0, i), pass: decoded.slice(i + 1) };
}

// Hash of a random value, compared against when the app ID is unknown, so timing is the same.
const DUMMY_HASH = sha256Hex(crypto.randomBytes(32));

/**
 * Authenticates HTTP Basic (app ID + secret) in constant time.
 * Keys are 256-bit random values, so a fast SHA-256 is an appropriate hash here.
 */
function authenticate(ctx: Ctx, req: FastifyRequest, which: 'ingest_key_hash' | 'upload_token_hash'): AuthedApp | null {
  const creds = parseBasic(req.headers.authorization);
  if (!creds || creds.user.length > 64 || creds.pass.length > 200) return null;
  const app = ctx.db.prepare('SELECT * FROM apps WHERE id = ?').get(creds.user) as AuthedApp | undefined;
  const expected = Buffer.from(app ? app[which] : DUMMY_HASH, 'hex');
  const actual = Buffer.from(sha256Hex(creds.pass), 'hex');
  const ok = crypto.timingSafeEqual(expected, actual);
  return app && ok ? app : null;
}

function tooMany(reply: FastifyReply, retryAfter: number) {
  return reply.code(429).header('Retry-After', String(retryAfter)).send({ error: 'Rate limit exceeded' });
}

/** Decompresses (if needed) and returns the body as UTF-8, enforcing the size limit after decompression. */
function readBody(req: FastifyRequest, maxBytes: number): string {
  const body = req.body;
  if (!Buffer.isBuffer(body) || body.length === 0) throw new ReportError(400, 'Empty body');
  const enc = (req.headers['content-encoding'] || 'identity').toLowerCase();
  let buf: Buffer;
  try {
    if (enc === 'gzip' || enc === 'x-gzip') buf = zlib.gunzipSync(body, { maxOutputLength: maxBytes });
    else if (enc === 'deflate') buf = zlib.inflateSync(body, { maxOutputLength: maxBytes });
    else if (enc === 'identity') buf = body;
    else throw new ReportError(415, `Unsupported Content-Encoding: ${enc}`);
  } catch (e) {
    if (e instanceof ReportError) throw e;
    if (e instanceof RangeError || (e as { code?: string }).code === 'ERR_BUFFER_TOO_LARGE') throw new ReportError(413, 'Payload too large');
    throw new ReportError(400, 'Invalid compressed body');
  }
  if (buf.length > maxBytes) throw new ReportError(413, 'Payload too large');
  return buf.toString('utf8');
}

export function apiRoutes(ctx: Ctx) {
  return async function (api: FastifyInstance) {
    // Raw buffers for everything under /api: we decompress and parse ourselves.
    api.removeAllContentTypeParsers();
    api.addContentTypeParser('*', { parseAs: 'buffer' }, (_req, body, done) => done(null, body));

    // ---- ACRA ingest ---------------------------------------------------------
    api.post(
      '/ingest/acra',
      {
        bodyLimit: ctx.config.maxReportBytes,
        // Authenticate and rate-limit BEFORE reading the body.
        onRequest: async (req, reply) => {
          const ipWait = ctx.ingestIpLimiter.hit(req.ip);
          if (ipWait) return tooMany(reply, ipWait);
          const app = authenticate(ctx, req, 'ingest_key_hash');
          if (!app) return reply.code(401).header('WWW-Authenticate', 'Basic realm="ingest"').send({ error: 'Invalid credentials' });
          if (app.archived) return reply.code(403).send({ error: 'App is archived' });
          const appWait = ctx.ingestAppLimiter.hit(app.id);
          if (appWait) return tooMany(reply, appWait);
          req.apiApp = app;
        },
      },
      async (req, reply) => {
        const app = req.apiApp!;
        const ct = (req.headers['content-type'] || '').toLowerCase();
        if (!ct.startsWith('application/json')) return reply.code(415).send({ error: 'Content-Type must be application/json' });
        try {
          const text = readBody(req, ctx.config.maxReportBytes);
          let json: unknown;
          try {
            json = JSON.parse(text);
          } catch {
            throw new ReportError(400, 'Body is not valid JSON'); // never echo the body back or log it
          }
          const report = parseAcraReport(json);
          // Allow suffixed variants (e.g. com.example.app.debug) but nothing else.
          if (report.packageName && report.packageName !== app.package_name && !report.packageName.startsWith(app.package_name + '.')) {
            throw new ReportError(422, 'PACKAGE_NAME does not match this app');
          }
          const res = storeReport(ctx.db, app, report);
          if (!res.duplicate) {
            ctx.bus.publishCrash({
              appId: app.id,
              appName: app.name,
              issueId: res.issueId,
              reportId: res.reportRowId!,
              title: res.title,
              newIssue: res.newIssue,
              regressed: res.regressed,
              device: [report.brand, report.model].filter(Boolean).join(' '),
              version: report.versionName ?? String(report.versionCode ?? ''),
              at: Date.now(),
            });
          }
          return reply.code(200).send({ ok: true });
        } catch (e) {
          if (e instanceof ReportError) return reply.code(e.status).send({ error: e.message });
          throw e;
        }
      },
    );

    // ---- R8/ProGuard mapping upload ------------------------------------------
    api.post(
      '/mapping',
      {
        bodyLimit: ctx.config.maxMappingBytes,
        onRequest: async (req, reply) => {
          const ipWait = ctx.ingestIpLimiter.hit('map|' + req.ip);
          if (ipWait) return tooMany(reply, ipWait);
          const app = authenticate(ctx, req, 'upload_token_hash');
          if (!app) return reply.code(401).header('WWW-Authenticate', 'Basic realm="mapping"').send({ error: 'Invalid credentials' });
          if (app.archived) return reply.code(403).send({ error: 'App is archived' });
          const wait = ctx.mappingLimiter.hit(app.id);
          if (wait) return tooMany(reply, wait);
          req.apiApp = app;
        },
      },
      async (req, reply) => {
        const app = req.apiApp!;
        const q = req.query as Record<string, string | undefined>;
        const versionCode = Number(q.versionCode);
        if (!q.versionCode || !Number.isInteger(versionCode) || versionCode < 0 || versionCode > 2_100_000_000) {
          return reply.code(400).send({ error: 'versionCode query parameter (integer) is required' });
        }
        const versionName = q.versionName ? String(q.versionName).slice(0, 100) : null;
        try {
          const text = readBody(req, ctx.config.maxMappingBytes);
          if (!looksLikeMapping(text)) return reply.code(422).send({ error: 'Body does not look like an R8/ProGuard mapping.txt' });
          saveMapping(ctx.db, app.id, versionCode, versionName, text);
          audit(ctx.db, 'mapping.uploaded', req.ip, { app: app.id, versionCode, bytes: Buffer.byteLength(text) });
          return reply.send({ ok: true, versionCode });
        } catch (e) {
          if (e instanceof ReportError) return reply.code(e.status).send({ error: e.message });
          throw e;
        }
      },
    );
  };
}
