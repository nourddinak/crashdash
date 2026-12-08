import type { FastifyInstance } from 'fastify';
import type { CrashEvent } from '../events.js';
import { requireFull, type Ctx } from '../server.js';

/**
 * Server-Sent Events stream of new crashes for the dashboard.
 * The stream does not count as "activity": the session still expires after the idle timeout,
 * and the stream is closed when that happens (checked on every heartbeat).
 */
export function liveRoutes(ctx: Ctx) {
  return async function (app: FastifyInstance) {
    app.get('/live', { preHandler: requireFull }, (req, reply) => {
      const idHash = req.session!.id_hash;
      const sessionValid = () => {
        const s = ctx.db.prepare('SELECT last_seen_at, created_at FROM sessions WHERE id_hash = ?').get(idHash) as
          | { last_seen_at: number; created_at: number }
          | undefined;
        const now = Date.now();
        return !!s && now - s.last_seen_at <= ctx.limits.idleMs && now - s.created_at <= ctx.limits.maxMs;
      };

      reply.hijack();
      const res = reply.raw;
      res.writeHead(200, {
        ...(reply.getHeaders() as Record<string, string>),
        'Content-Type': 'text/event-stream; charset=utf-8',
        'Cache-Control': 'no-store',
        Connection: 'keep-alive',
        'X-Accel-Buffering': 'no',
      });
      res.write('retry: 5000\n\n');

      const onCrash = (e: CrashEvent) => {
        res.write(`event: crash\ndata: ${JSON.stringify(e)}\n\n`);
      };
      ctx.bus.on('crash', onCrash);
      const heartbeat = setInterval(() => {
        if (!sessionValid()) {
          res.write('event: logout\ndata: {}\n\n');
          res.end();
          return;
        }
        res.write(': ping\n\n');
      }, 25_000);
      const cleanup = () => {
        clearInterval(heartbeat);
        ctx.bus.off('crash', onCrash);
      };
      req.raw.on('close', cleanup);
      res.on('close', cleanup);
    });
  };
}
