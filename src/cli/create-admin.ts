/**
 * Owner account management. There is no sign-up page; this is the only way to create the account.
 *
 *   npm run create-admin                    create the single owner account
 *   npm run create-admin -- --reset-password  set a new password (logs out all sessions)
 *   npm run create-admin -- --reset-2fa       remove 2FA; you must set it up again at next login
 *   npm run create-admin -- --unlock          clear a login lockout
 */
import { audit } from '../audit.js';
import { loadConfig, loadEnvFile } from '../config.js';
import { openDb } from '../db.js';
import { clearFailures, deleteAllSessions, getOwner, hashPassword, MIN_PASSWORD_LENGTH } from '../security/auth.js';
import { ask, askHidden } from './prompt.js';

async function newPassword(): Promise<string> {
  for (;;) {
    const pw = await askHidden(`Password (min ${MIN_PASSWORD_LENGTH} characters): `);
    if (pw.length < MIN_PASSWORD_LENGTH) {
      console.log('Too short.');
      continue;
    }
    if ((await askHidden('Repeat password: ')) !== pw) {
      console.log('Passwords do not match.');
      continue;
    }
    return pw;
  }
}

async function main() {
  loadEnvFile();
  const config = loadConfig();
  const db = openDb(config.dbPath);
  const flag = process.argv[2];
  const owner = getOwner(db);

  if (!flag) {
    if (owner) {
      console.error(`An owner account already exists ("${owner.username}"). Use --reset-password, --reset-2fa or --unlock.`);
      process.exit(1);
    }
    let username = '';
    while (!/^[\w.@-]{3,100}$/.test(username)) username = await ask('Username (3-100 chars, letters/digits/._@-): ');
    const pw = await newPassword();
    db.prepare('INSERT INTO users (username, password_hash, created_at) VALUES (?, ?, ?)').run(username, await hashPassword(pw), Date.now());
    audit(db, 'admin.created', 'cli', { username });
    console.log(`\nOwner "${username}" created. Open ${config.publicUrl}/login — you will be asked to set up 2FA on first login.`);
    return;
  }
  if (!owner) {
    console.error('No owner account yet. Run without flags first.');
    process.exit(1);
  }
  switch (flag) {
    case '--reset-password': {
      const pw = await newPassword();
      db.prepare('UPDATE users SET password_hash = ? WHERE id = ?').run(await hashPassword(pw), owner.id);
      deleteAllSessions(db, owner.id);
      clearFailures(db, owner.id);
      audit(db, 'password.reset_cli', 'cli');
      console.log('Password changed; all sessions logged out.');
      break;
    }
    case '--reset-2fa':
      db.prepare('UPDATE users SET totp_secret_enc = NULL, totp_last_step = 0 WHERE id = ?').run(owner.id);
      db.prepare('DELETE FROM recovery_codes WHERE user_id = ?').run(owner.id);
      deleteAllSessions(db, owner.id);
      audit(db, '2fa.reset_cli', 'cli');
      console.log('2FA removed; all sessions logged out. You will set up 2FA again at next login.');
      break;
    case '--unlock':
      clearFailures(db, owner.id);
      audit(db, 'login.unlocked_cli', 'cli');
      console.log('Account unlocked.');
      break;
    default:
      console.error(`Unknown option ${flag}`);
      process.exit(1);
  }
}

main().catch((e) => {
  console.error(e instanceof Error ? e.message : e);
  process.exit(1);
});
