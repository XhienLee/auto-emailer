// Browser smoke test: starts the real program, opens the UI, and fails on any page error,
// console error, or broken file. Usage: node scripts/smoke.js [path-to-binary]
const { spawn } = require('node:child_process');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { chromium } = require('playwright');

const bin = process.argv[2] || path.join(__dirname, '..', 'autoemailer');
const dataDir = fs.mkdtempSync(path.join(os.tmpdir(), 'ae-smoke-'));

function start() {
  return new Promise((resolve, reject) => {
    const p = spawn(bin, ['-data-dir', dataDir, '-no-browser', '-no-tray'], { stdio: ['ignore', 'pipe', 'inherit'] });
    let out = '';
    p.stdout.on('data', (d) => {
      out += d;
      const m = out.match(/Open: (http:\/\/127\.0\.0\.1:\d+\/#token=\S+)/);
      if (m) resolve({ p, url: m[1] });
    });
    p.on('exit', (c) => reject(new Error('program exited early with code ' + c)));
    setTimeout(() => reject(new Error('program did not start in 20s')), 20000);
  });
}

(async () => {
  const { p, url } = await start();
  const problems = [];
  const browser = await chromium.launch();
  try {
    const page = await browser.newPage();
    page.on('pageerror', (e) => problems.push('page error: ' + e.message));
    page.on('console', (m) => m.type() === 'error' && problems.push('console error: ' + m.text()));
    page.on('response', (r) => r.status() >= 400 && problems.push(`HTTP ${r.status()} ${r.url()}`));
    await page.goto(url);
    await page.waitForSelector('#app > *', { timeout: 10000 });
    const text = await page.locator('#app').innerText();
    if (!text.trim()) problems.push('the page rendered nothing');
    // The favicon is part of the page, so it must load.
    const icon = await page.request.get(new URL('/icon.svg', url).href);
    if (!icon.ok()) problems.push('icon.svg did not load');
    // The same address must be refused without the token.
    const noTok = await page.request.get(new URL('/api/status', url).href);
    if (noTok.status() !== 401) problems.push('API answered without the token: ' + noTok.status());
    await page.screenshot({ path: path.join(dataDir, 'smoke.png') });
  } finally {
    await browser.close();
    p.kill('SIGTERM');
  }
  if (problems.length) {
    console.error('SMOKE FAILED\n- ' + problems.join('\n- '));
    process.exit(1);
  }
  console.log('smoke ok; screenshot in', dataDir);
})().catch((e) => { console.error('SMOKE FAILED:', e.message); process.exit(1); });
