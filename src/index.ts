import { loadConfig, loadEnvFile } from './config.js';
import { openDb } from './db.js';
import { startJobs } from './jobs.js';
import { buildApp } from './server.js';

loadEnvFile();
const config = loadConfig();
const db = openDb(config.dbPath);
const { app, ctx } = buildApp(config, db);
const stopJobs = startJobs(db, config, ctx.limits, app.log);

let closing = false;
async function shutdown(signal: string) {
  if (closing) return;
  closing = true;
  app.log.info({ signal }, 'shutting down');
  stopJobs();
  await app.close();
  db.close();
  process.exit(0);
}
process.on('SIGINT', () => void shutdown('SIGINT'));
process.on('SIGTERM', () => void shutdown('SIGTERM'));

app.listen({ host: config.host, port: config.port }).catch((err) => {
  app.log.error(err);
  process.exit(1);
});
