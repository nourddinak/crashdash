import path from 'node:path';
import { fileURLToPath } from 'node:url';
import Fastify, { type FastifyInstance, type FastifyReply, type FastifyRequest } from 'fastify';
import cookie from '@fastify/cookie';
import formbody from '@fastify/formbody';
import fastifyStatic from '@fastify/static';
import type { Config } from './config.js';
import type { DB } from './db.js';
import { Bus } from './events.js';
import { loadSession, type Session, type SessionLimits } from './security/auth.js';
import { safeEqual } from './security/crypto.js';
import { RateLimiter } from './security/ratelimit.js';
import { layout } from './views/layout.js';
import { html } from './views/html.js';
import { apiRoutes } from './routes/api.js';
import { authRoutes } from './routes/auth.js';
import { dashboardRoutes } from './routes/dashboard.js';
import { appRoutes } from './routes/apps.js';
import { liveRoutes } from './routes/live.js';
import { settingsRoutes } from './routes/settings.js';

declare module 'fastify' {
  interface FastifyRequest {
    session: Session | null;
  }
  interface FastifyInstance {
    db: DB;
  }
}

export interface Ctx {
  config: Config;
  db: DB;
  bus: Bus;
  limits: SessionLimits;
  cookieName: string;
  preCookieName: string;
  loginIpLimiter: RateLimiter;
  ingestIpLimiter: RateLimiter;
  ingestAppLimiter: RateLimiter;
  mappingLimiter: RateLimiter;
}

const CSP = [
  "default-src 'self'",
  "script-src 'self'",
  "style-src 'self'",
  "img-src 'self' data:",
  "connect-src 'self'",
  "font-src 'self'",
  "object-src 'none'",
  "base-uri 'none'",
  "form-action 'self'",
  "frame-ancestors 'none'",
].join('; ');

export function securityHeaders(reply: FastifyReply, https: boolean): void {
  reply.header('Content-Security-Policy', CSP);
  reply.header('X-Frame-Options', 'DENY');
  reply.header('Referrer-Policy', 'no-referrer');
  reply.header('X-Content-Type-Options', 'nosniff');
  reply.header('Cross-Origin-Opener-Policy', 'same-origin');
  reply.header('Cross-Origin-Resource-Policy', 'same-origin');
  reply.header('Permissions-Policy', 'camera=(), microphone=(), geolocation=(), payment=()');
  if (https) reply.header('Strict-Transport-Security', 'max-age=31536000; includeSubDomains');
}

export function buildApp(config: Config, db: DB, bus = new Bus()): { app: FastifyInstance; ctx: Ctx } {
  const app = Fastify({
    logger: config.logLevel === 'silent' ? false : { level: config.logLevel },
    trustProxy: config.trustProxy,
    bodyLimit: 64 * 1024, // dashboard forms; API routes set their own limits
    forceCloseConnections: true, // don't let open live (SSE) streams block shutdown
  });

  const ctx: Ctx = {
    config,
    db,
    bus,
    limits: {
      idleMs: config.sessionIdleMinutes * 60_000,
      maxMs: config.sessionMaxHours * 3600_000,
      pendingMs: 10 * 60_000,
    },
    cookieName: config.cookieSecure ? '__Host-sid' : 'sid',
    preCookieName: config.cookieSecure ? '__Host-pre' : 'pre',
    loginIpLimiter: new RateLimiter(config.loginMaxPerIpPer15Min, 15 * 60_000),
    ingestIpLimiter: new RateLimiter(config.ingestPerMinutePerIp, 60_000),
    ingestAppLimiter: new RateLimiter(config.ingestPerMinutePerApp, 60_000),
    mappingLimiter: new RateLimiter(20, 3600_000),
  };

  const https = config.publicUrl.startsWith('https://');
  const publicOrigin = new URL(config.publicUrl).origin;

  app.register(cookie);
  app.register(formbody);
  app.register(fastifyStatic, {
    root: path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../public'),
    prefix: '/static/',
    index: false,
    maxAge: '30d', // safe: asset URLs carry a content hash (?v=...)
  });

  app.decorateRequest('session', null);
  app.decorate('db', db);

  app.addHook('onRequest', async (req, reply) => {
    securityHeaders(reply, https);
    if (!req.url.startsWith('/static/')) reply.header('Cache-Control', 'no-store');
    if (!req.url.startsWith('/api/') && !req.url.startsWith('/static/') && req.url !== '/healthz') {
      req.session = loadSession(db, req.cookies[ctx.cookieName], ctx.limits);
    }
  });

  // CSRF: every state-changing dashboard request needs the session's token (or, for the
  // login form, the pre-login double-submit cookie) and, if the browser sent one, a same-origin Origin header.
  app.addHook('preHandler', async (req, reply) => {
    if (req.method === 'GET' || req.method === 'HEAD' || req.method === 'OPTIONS') return;
    if (req.url.startsWith('/api/')) return; // token-authenticated machine endpoints, no cookies involved
    // Browsers send Sec-Fetch-Site on every request; reject anything not same-origin.
    // (Origin is "null" on our own forms because of Referrer-Policy: no-referrer, so "null" is allowed;
    // the CSRF token below is the real protection, this is defence in depth.)
    const site = req.headers['sec-fetch-site'];
    if (site && site !== 'same-origin' && site !== 'none') return forbidden(reply, 'Cross-origin request blocked.');
    const origin = req.headers.origin;
    if (origin && origin !== 'null' && origin !== publicOrigin) return forbidden(reply, 'Cross-origin request blocked.');
    const token = (req.body as Record<string, unknown> | undefined)?._csrf;
    if (typeof token !== 'string' || !token) return forbidden(reply, 'Missing security token. Reload the page and try again.');
    const expected = req.url.split('?')[0] === '/login' ? req.cookies[ctx.preCookieName] : req.session?.csrf_token;
    if (!expected || !safeEqual(token, expected)) {
      return forbidden(reply, 'Your session expired or the form is stale. Reload the page and try again.');
    }
  });

  app.setErrorHandler((err: Error & { statusCode?: number; code?: string }, req, reply) => {
    const status = err.statusCode && err.statusCode >= 400 && err.statusCode < 600 ? err.statusCode : 500;
    if (status >= 500) req.log.error({ err: { message: err.message, stack: err.stack, code: err.code } }, 'request failed');
    const message = status >= 500 ? 'Internal error' : status === 413 ? 'Payload too large' : err.message;
    if (req.url.startsWith('/api/')) return reply.code(status).send({ error: message });
    return reply.code(status).type('text/html').send(layout({ title: 'Error', body: html`<h1>${status}</h1><p>${message}</p>` }));
  });

  app.setNotFoundHandler((req, reply) => {
    if (req.url.startsWith('/api/')) return reply.code(404).send({ error: 'Not found' });
    return reply.code(404).type('text/html').send(layout({ title: 'Not found', body: html`<h1>Not found</h1><p><a href="/">Back</a></p>` }));
  });

  app.get('/healthz', async (_req, reply) => {
    try {
      db.prepare('SELECT 1').get();
      return reply.send({ ok: true });
    } catch {
      return reply.code(503).send({ ok: false });
    }
  });

  app.register(apiRoutes(ctx), { prefix: '/api' });
  app.register(authRoutes(ctx));
  app.register(dashboardRoutes(ctx));
  app.register(appRoutes(ctx));
  app.register(settingsRoutes(ctx));
  app.register(liveRoutes(ctx));

  return { app, ctx };
}

function forbidden(reply: FastifyReply, msg: string) {
  return reply
    .code(403)
    .type('text/html')
    .send(layout({ title: 'Forbidden', body: html`<h1>Forbidden</h1><p>${msg}</p><p><a href="/">Back</a></p>` }));
}

/** Route guard: requires a fully authenticated (password + 2FA) session. */
export function requireFull(req: FastifyRequest, reply: FastifyReply, done: () => void): void {
  const s = req.session;
  if (s?.stage === 'full') return done();
  const target = s?.stage === 'totp' ? '/login/2fa' : s?.stage === 'setup' ? '/setup-2fa' : '/login';
  if (req.headers.accept === 'text/event-stream') {
    reply.code(401).send('');
    return;
  }
  reply.redirect(target, 303);
}

/** Client IP (correct behind Caddy thanks to trustProxy). */
export function clientIp(req: FastifyRequest): string {
  return req.ip;
}
