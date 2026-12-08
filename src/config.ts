import fs from 'node:fs';
import path from 'node:path';

export interface Config {
  publicUrl: string; // e.g. https://crash.example.com (no trailing slash)
  host: string;
  port: number;
  dataDir: string;
  dbPath: string;
  backupDir: string;
  encryptionKey: Buffer; // 32 bytes, used for AES-256-GCM (TOTP secrets)
  cookieSecure: boolean;
  trustProxy: string | boolean;
  sessionIdleMinutes: number;
  sessionMaxHours: number;
  loginMaxPerIpPer15Min: number;
  lockoutThreshold: number;
  lockoutMinutes: number;
  ingestPerMinutePerApp: number;
  ingestPerMinutePerIp: number;
  maxReportBytes: number;
  maxMappingBytes: number;
  retentionDays: number;
  backupKeep: number;
  backupHour: number; // local server hour (0-23) after which the nightly backup runs
  logLevel: string;
}

/** Loads `.env` from the working directory if present (Node >= 22 built-in, no dotenv needed). */
export function loadEnvFile(): void {
  const file = path.resolve('.env');
  if (fs.existsSync(file)) process.loadEnvFile(file);
}

function int(name: string, def: number, min = 0): number {
  const raw = process.env[name];
  if (raw === undefined || raw === '') return def;
  const n = Number(raw);
  if (!Number.isInteger(n) || n < min) throw new Error(`${name} must be an integer >= ${min}`);
  return n;
}

function bool(name: string, def: boolean): boolean {
  const raw = process.env[name];
  if (raw === undefined || raw === '') return def;
  return ['1', 'true', 'yes', 'on'].includes(raw.toLowerCase());
}

export function parseEncryptionKey(raw: string | undefined): Buffer {
  if (!raw) {
    throw new Error(
      'ENCRYPTION_KEY is not set. Generate one with:\n  node -e "console.log(require(\'crypto\').randomBytes(32).toString(\'base64\'))"',
    );
  }
  const key = Buffer.from(raw, 'base64');
  if (key.length !== 32) throw new Error('ENCRYPTION_KEY must be 32 bytes, base64-encoded');
  return key;
}

export function loadConfig(overrides: Partial<Config> = {}): Config {
  const dataDir = path.resolve(process.env.DATA_DIR || './data');
  const trustRaw = process.env.TRUST_PROXY ?? 'loopback';
  const cfg: Config = {
    publicUrl: (process.env.PUBLIC_URL || 'http://localhost:3000').replace(/\/+$/, ''),
    host: process.env.HOST || '127.0.0.1',
    port: int('PORT', 3000, 1),
    dataDir,
    dbPath: path.join(dataDir, 'crashdash.db'),
    backupDir: path.resolve(process.env.BACKUP_DIR || path.join(dataDir, 'backups')),
    encryptionKey: overrides.encryptionKey ?? parseEncryptionKey(process.env.ENCRYPTION_KEY),
    cookieSecure: bool('COOKIE_SECURE', true),
    trustProxy: trustRaw === 'false' ? false : trustRaw === 'true' ? true : trustRaw,
    sessionIdleMinutes: int('SESSION_IDLE_MINUTES', 30, 1),
    sessionMaxHours: int('SESSION_MAX_HOURS', 24, 1),
    loginMaxPerIpPer15Min: int('LOGIN_MAX_PER_IP', 10, 1),
    lockoutThreshold: int('LOCKOUT_THRESHOLD', 5, 1),
    lockoutMinutes: int('LOCKOUT_MINUTES', 15, 1),
    ingestPerMinutePerApp: int('INGEST_PER_MINUTE_PER_APP', 120, 1),
    ingestPerMinutePerIp: int('INGEST_PER_MINUTE_PER_IP', 30, 1),
    maxReportBytes: int('MAX_REPORT_BYTES', 1024 * 1024, 1024),
    maxMappingBytes: int('MAX_MAPPING_BYTES', 150 * 1024 * 1024, 1024),
    retentionDays: int('RETENTION_DAYS', 90, 1),
    backupKeep: int('BACKUP_KEEP', 14, 1),
    backupHour: int('BACKUP_HOUR', 3, 0),
    logLevel: process.env.LOG_LEVEL || 'info',
  };
  return { ...cfg, ...overrides };
}
