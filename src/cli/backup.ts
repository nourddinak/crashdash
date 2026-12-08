/** Manual backup: npm run backup  (same as the nightly job; safe while the server runs). */
import { loadConfig, loadEnvFile } from '../config.js';
import { openDb } from '../db.js';
import { runBackup } from '../jobs.js';

loadEnvFile();
const config = loadConfig();
const db = openDb(config.dbPath);
runBackup(db, config.backupDir, config.backupKeep)
  .then((file) => {
    console.log(`Backup written: ${file}`);
    db.close();
  })
  .catch((e) => {
    console.error(e);
    process.exit(1);
  });
