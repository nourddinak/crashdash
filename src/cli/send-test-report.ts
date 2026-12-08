/**
 * Sends a fake ACRA report, so you can test without a phone.
 *
 *   npm run send-test-report -- --app <appId> --key <ingestKey> [--url http://localhost:3000]
 *        [--package com.example.app] [--version 42] [--gzip] [--count 5] [--variant 0..3]
 *
 * --url defaults to PUBLIC_URL from .env. --variant picks one of a few different crashes,
 * so you can see grouping work (same variant = same issue).
 */
import crypto from 'node:crypto';
import zlib from 'node:zlib';
import { loadEnvFile } from '../config.js';

function arg(name: string, def?: string): string | undefined {
  const i = process.argv.indexOf(`--${name}`);
  if (i < 0) return def;
  const next = process.argv[i + 1];
  return next && !next.startsWith('--') ? next : 'true';
}

function traces(pkg: string): string[] {
  return [
    `java.lang.NullPointerException: Attempt to invoke virtual method 'int java.lang.String.length()' on a null object reference
\tat ${pkg}.ui.MainActivity.renderTitle(MainActivity.kt:${40 + Math.floor(Math.random() * 5)})
\tat ${pkg}.ui.MainActivity.onCreate(MainActivity.kt:21)
\tat android.app.Activity.performCreate(Activity.java:8595)
\tat android.app.ActivityThread.main(ActivityThread.java:8177)`,
    `java.lang.RuntimeException: Unable to start service ${pkg}.sync.SyncService@1a2b3c
\tat android.app.ActivityThread.handleServiceArgs(ActivityThread.java:4839)
\tat android.os.Handler.dispatchMessage(Handler.java:106)
Caused by: java.lang.IllegalStateException: Database not open
\tat ${pkg}.data.Repository.query(Repository.kt:88)
\tat ${pkg}.sync.SyncService.onStartCommand(SyncService.kt:30)
\t... 2 more`,
    `java.lang.IndexOutOfBoundsException: Index 3 out of bounds for length 3
\tat java.util.ArrayList.get(ArrayList.java:437)
\tat ${pkg}.ui.list.ItemAdapter.onBindViewHolder(ItemAdapter.kt:55)
\tat androidx.recyclerview.widget.RecyclerView$Adapter.bindViewHolder(RecyclerView.java:7254)`,
    `java.lang.OutOfMemoryError: Failed to allocate a 268435472 byte allocation
\tat android.graphics.Bitmap.nativeCreate(Native Method)
\tat ${pkg}.image.Thumbnailer.decode(Thumbnailer.kt:12)`,
  ];
}

const DEVICES = [
  ['samsung', 'SM-S918B', '14', '140000'],
  ['samsung', 'SM-A546B', '13', '130100'],
  ['Google', 'Pixel 8', '15', ''],
  ['Xiaomi', '2201117TG', '12', ''],
];

async function main() {
  loadEnvFile();
  const url = (arg('url') ?? process.env.PUBLIC_URL ?? 'http://localhost:3000').replace(/\/+$/, '') + '/api/ingest/acra';
  const appId = arg('app');
  const key = arg('key');
  if (!appId || !key) {
    console.error('Usage: npm run send-test-report -- --app <appId> --key <ingestKey> [--url ...] [--package ...] [--gzip] [--count N]');
    process.exit(1);
  }
  const pkg = arg('package', 'com.example.app')!;
  const count = Number(arg('count', '1'));
  const version = Number(arg('version', '42'));
  for (let n = 0; n < count; n++) {
    const variant = arg('variant') !== undefined ? Number(arg('variant')) : Math.floor(Math.random() * 4);
    const [brand, model, android, sem] = DEVICES[Math.floor(Math.random() * DEVICES.length)];
    const custom: Record<string, string> = {
      security_patch: '2026-11-01',
      install_type: Math.random() < 0.3 ? 'fresh' : 'update',
      foreground: Math.random() < 0.8 ? 'true' : 'false',
    };
    if (sem) custom.one_ui = `${Math.floor((Number(sem) - 90000) / 10000)}.${Math.floor((Number(sem) % 10000) / 100)}`;
    const report = {
      REPORT_ID: crypto.randomUUID(),
      APP_VERSION_CODE: version,
      APP_VERSION_NAME: `1.${version}.0`,
      PACKAGE_NAME: pkg,
      ANDROID_VERSION: android,
      BRAND: brand,
      PHONE_MODEL: model,
      PRODUCT: model,
      STACK_TRACE: traces(pkg)[variant % 4],
      THREAD_DETAILS: { id: 2, name: 'main', priority: 5, groupName: 'main' },
      USER_APP_START_DATE: new Date(Date.now() - 60_000).toISOString(),
      USER_CRASH_DATE: new Date().toISOString(),
      CUSTOM_DATA: custom,
      INSTALLATION_ID: crypto.randomUUID(),
      IS_SILENT: false,
    };
    let body: Buffer = Buffer.from(JSON.stringify(report));
    const headers: Record<string, string> = {
      'Content-Type': 'application/json',
      Authorization: 'Basic ' + Buffer.from(`${appId}:${key}`).toString('base64'),
    };
    if (arg('gzip')) {
      body = zlib.gzipSync(body);
      headers['Content-Encoding'] = 'gzip';
    }
    const res = await fetch(url, { method: 'POST', headers, body: new Uint8Array(body) });
    console.log(`#${n + 1} variant ${variant % 4}: HTTP ${res.status} ${await res.text()}`);
  }
}

main().catch((e) => {
  console.error(e);
  process.exit(1);
});
