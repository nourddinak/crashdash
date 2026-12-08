import type { FastifyInstance, FastifyReply, FastifyRequest } from 'fastify';
import fs from 'node:fs';
import path from 'node:path';
import { audit } from '../audit.js';
import {
  checkUserTotp,
  createSession,
  deleteAllSessions,
  getUser,
  hashPassword,
  MIN_PASSWORD_LENGTH,
  regenerateRecoveryCodes,
  remainingRecoveryCodes,
  verifyPassword,
} from '../security/auth.js';
import { requireFull, type Ctx } from '../server.js';
import { card, csrfField, icon, iconPost, tip } from '../views/components.js';
import { html, time } from '../views/html.js';
import { recoveryCodesPage, setSessionCookie, startSetupSession } from './auth.js';
import { render } from './dashboard.js';

const MESSAGES: Record<string, { kind: 'ok' | 'error'; text: string }> = {
  'password-changed': { kind: 'ok', text: 'Password changed. All other sessions were logged out.' },
  'sessions-revoked': { kind: 'ok', text: 'All other sessions were logged out.' },
  'recovery-used': { kind: 'ok', text: 'You signed in with a recovery code. That code can no longer be used.' },
  'recovery-low': { kind: 'error', text: 'You signed in with a recovery code and have 3 or fewer left. Generate new ones below.' },
  'bad-password': { kind: 'error', text: 'Current password is wrong.' },
  'bad-code': { kind: 'error', text: 'Authenticator code is wrong.' },
  'weak-password': { kind: 'error', text: `New password must be at least ${MIN_PASSWORD_LENGTH} characters and both fields must match.` },
};

function latestBackupTime(dir: string): number | null {
  try {
    const files = fs.readdirSync(dir).filter((f) => /^crashdash-.*\.db$/.test(f));
    return files.length ? Math.max(...files.map((f) => fs.statSync(path.join(dir, f)).mtimeMs)) : null;
  } catch {
    return null;
  }
}

export function settingsRoutes(ctx: Ctx) {
  const { db, config } = ctx;
  return async function (app: FastifyInstance) {
    app.addHook('preHandler', requireFull);

    /** Replaces every session of the user with one fresh session for this browser. */
    function resetSessions(req: FastifyRequest, reply: FastifyReply, userId: number) {
      deleteAllSessions(db, userId);
      setSessionCookie(ctx, reply, createSession(db, userId, 'full', { ip: req.ip, userAgent: String(req.headers['user-agent'] ?? '') }));
    }

    app.get('/settings', async (req, reply) => {
      const s = req.session!;
      const user = getUser(db, s.user_id)!;
      const m = MESSAGES[String((req.query as Record<string, string>).m ?? '')] ?? null;
      const sessions = db
        .prepare('SELECT id_hash, created_at, last_seen_at, ip, user_agent FROM sessions WHERE user_id = ? AND stage = ? ORDER BY last_seen_at DESC')
        .all(user.id, 'full') as { id_hash: string; created_at: number; last_seen_at: number; ip: string; user_agent: string }[];
      const csrf = s.csrf_token;
      const codesLeft = remainingRecoveryCodes(db, user.id);
      const sys = db
        .prepare(
          `SELECT (SELECT count(*) FROM apps) AS apps, (SELECT count(*) FROM issues) AS issues,
             (SELECT count(*) FROM reports) AS reports, (SELECT count(*) FROM mappings) AS mappings`,
        )
        .get() as { apps: number; issues: number; reports: number; mappings: number };
      const pages = (db.pragma('page_count', { simple: true }) as number) * (db.pragma('page_size', { simple: true }) as number);
      const dbSize = pages > 1024 * 1024 ? `${(pages / 1024 / 1024).toFixed(1)} MB` : `${Math.ceil(pages / 1024)} KB`;
      const lastBackup = latestBackupTime(config.backupDir);
      return render(req, reply, {
        title: 'Settings',
        active: 'settings',
        flash: m,
        body: html`<div class="settings-grid">
          ${card({
            title: 'Account',
            ic: 'user',
            body: html`<div class="account">${icon('user', 'big')}<div><strong>${user.username}</strong><div class="chips">
              <span class="chip ok">${icon('lock')}2FA on</span>
              <span class="chip${codesLeft <= 3 ? ' bad' : ''}" title="Unused recovery codes">${icon('key')}${codesLeft}/10 codes</span>
              <span class="chip">${icon('monitor')}${sessions.length} sessions</span></div></div></div>`,
          })}
          ${card({
            title: 'System',
            ic: 'database',
            body: html`<div class="facts">
              <div class="fact">${icon('box')}<span class="fact-label">Apps</span><span class="fact-value">${sys.apps}</span></div>
              <div class="fact">${icon('bug')}<span class="fact-label">Issues</span><span class="fact-value">${sys.issues}</span></div>
              <div class="fact">${icon('file')}<span class="fact-label">Stored reports</span><span class="fact-value">${sys.reports}</span></div>
              <div class="fact">${icon('upload')}<span class="fact-label">Mappings</span><span class="fact-value">${sys.mappings}</span></div>
              <div class="fact">${icon('database')}<span class="fact-label">Database</span><span class="fact-value">${dbSize}</span></div>
              <div class="fact">${icon('calendar')}<span class="fact-label">Retention ${tip('Reports older than this are deleted nightly; issue counts are kept. Set RETENTION_DAYS.')}</span><span class="fact-value">${config.retentionDays} days</span></div>
              <div class="fact">${icon('archive')}<span class="fact-label">Last backup ${tip(`Nightly to ${config.backupDir}, keeps ${config.backupKeep}`)}</span><span class="fact-value">${lastBackup ? time(lastBackup, 'relative') : 'none yet'}</span></div>
            </div>`,
          })}
          ${card({
            title: 'Sessions',
            ic: 'monitor',
            actions: iconPost('/settings/logout-all', csrf, 'logout', 'Log out others', 'ghost sm'),
            body: html`<table class="list"><tbody>
              ${sessions.map(
                (x) => html`<tr><td>${icon(x.id_hash === s.id_hash ? 'check-circle' : 'monitor')}</td>
                  <td>${x.id_hash === s.id_hash ? html`<b>This browser</b>` : time(x.last_seen_at, 'relative')}<div class="muted small ua" title="${x.user_agent}">${x.user_agent}</div></td>
                  <td class="mono muted small">${x.ip}</td></tr>`,
              )}
            </tbody></table>`,
          })}
          ${card({
            title: 'Password',
            ic: 'lock',
            tip: `Min ${MIN_PASSWORD_LENGTH} characters. Logs out other sessions.`,
            body: html`<form method="post" action="/settings/password" class="stack">
              ${csrfField(csrf)}
              <input type="password" name="current" autocomplete="current-password" required placeholder="Current password" aria-label="Current password" />
              <input type="password" name="next" autocomplete="new-password" required minlength="${MIN_PASSWORD_LENGTH}" maxlength="1000" placeholder="New password" aria-label="New password" />
              <input type="password" name="next2" autocomplete="new-password" required placeholder="Repeat new password" aria-label="Repeat new password" />
              <button type="submit" class="btn">${icon('check')}Change</button>
            </form>`,
          })}
          ${card({
            title: 'Recovery codes',
            ic: 'key',
            tip: 'Replaces all old codes with 10 new ones.',
            body: html`<form method="post" action="/settings/recovery-codes" class="row-form">
              ${csrfField(csrf)}
              <input name="code" inputmode="numeric" autocomplete="one-time-code" required maxlength="10" placeholder="6-digit code" aria-label="Authenticator code" />
              <button type="submit" class="btn">${icon('rotate')}New codes</button>
            </form>`,
          })}
          ${card({
            title: 'Reset 2FA',
            ic: 'alert',
            cls: 'danger-card',
            tip: 'New phone? Logs you out everywhere and asks for a new QR scan right away.',
            body: html`<form method="post" action="/settings/reset-2fa" class="stack" data-confirm="Reset 2FA and set it up again now?">
              ${csrfField(csrf)}
              <input type="password" name="password" autocomplete="current-password" required placeholder="Current password" aria-label="Current password" />
              <input name="code" inputmode="numeric" autocomplete="one-time-code" required maxlength="10" placeholder="6-digit code" aria-label="Authenticator code" />
              <button type="submit" class="btn danger">${icon('rotate')}Reset 2FA</button>
            </form>`,
          })}
        </div>`,
      });
    });

    app.post('/settings/logout-all', async (req, reply) => {
      const s = req.session!;
      resetSessions(req, reply, s.user_id);
      audit(db, 'sessions.revoked_all', req.ip);
      return reply.redirect('/settings?m=sessions-revoked', 303);
    });

    app.post('/settings/password', async (req, reply) => {
      const s = req.session!;
      const user = getUser(db, s.user_id)!;
      const b = req.body as Record<string, string>;
      if (!(await verifyPassword(user.password_hash, String(b.current ?? '')))) {
        audit(db, 'password.change_failed', req.ip);
        return reply.redirect('/settings?m=bad-password', 303);
      }
      const next = String(b.next ?? '');
      if (next.length < MIN_PASSWORD_LENGTH || next.length > 1000 || next !== b.next2) return reply.redirect('/settings?m=weak-password', 303);
      db.prepare('UPDATE users SET password_hash = ? WHERE id = ?').run(await hashPassword(next), user.id);
      resetSessions(req, reply, user.id);
      audit(db, 'password.changed', req.ip);
      return reply.redirect('/settings?m=password-changed', 303);
    });

    app.post('/settings/recovery-codes', async (req, reply) => {
      const user = getUser(db, req.session!.user_id)!;
      if (!checkUserTotp(db, user, String((req.body as Record<string, string>).code ?? ''), config.encryptionKey)) {
        audit(db, '2fa.recovery_regenerate_failed', req.ip);
        return reply.redirect('/settings?m=bad-code', 303);
      }
      const codes = regenerateRecoveryCodes(db, user.id);
      audit(db, '2fa.recovery_codes_regenerated', req.ip);
      return render(req, reply, { title: 'Recovery codes', body: recoveryCodesPage(codes, '/settings') });
    });

    app.post('/settings/reset-2fa', async (req, reply) => {
      const user = getUser(db, req.session!.user_id)!;
      const b = req.body as Record<string, string>;
      if (!(await verifyPassword(user.password_hash, String(b.password ?? '')))) return reply.redirect('/settings?m=bad-password', 303);
      if (!checkUserTotp(db, user, String(b.code ?? ''), config.encryptionKey)) return reply.redirect('/settings?m=bad-code', 303);
      db.transaction(() => {
        db.prepare('UPDATE users SET totp_secret_enc = NULL, totp_last_step = 0 WHERE id = ?').run(user.id);
        db.prepare('DELETE FROM recovery_codes WHERE user_id = ?').run(user.id);
        deleteAllSessions(db, user.id);
      })();
      audit(db, '2fa.reset', req.ip);
      startSetupSession(ctx, req, reply, user.id);
      return reply.redirect('/setup-2fa', 303);
    });
  };
}
