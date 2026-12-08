#!/usr/bin/env node
// Starts the token watcher in the background if it is not running, and opens the dashboard.
//   node launch.js          start if needed, then open the browser
//   node launch.js --hook   start if needed, print nothing (used by the SessionStart hook)
//   node launch.js stop     stop the background watcher
//   node launch.js status   say whether it is running
'use strict';
const fs = require('fs'), path = require('path'), os = require('os'), http = require('http');
const { spawn, exec } = require('child_process');

const PORT = +process.env.TOKEN_MAP_PORT || 4321;
const URL = `http://localhost:${PORT}`;
const DIR = path.join(os.homedir(), '.claude', 'token-map');
const PID = path.join(DIR, 'watcher.pid'), LOG = path.join(DIR, 'watcher.log');
const args = process.argv.slice(2).join(' ').trim().toLowerCase();
const hook = args.includes('--hook');

const ping = () => new Promise(ok => {
  const r = http.get({ host: '127.0.0.1', port: PORT, path: '/api/sessions', headers: { Host: 'localhost' }, timeout: 600 }, res => {
    let d = ''; res.on('data', c => d += c); res.on('end', () => { try { ok(!!JSON.parse(d).sessions); } catch { ok(false); } });
  });
  r.on('error', () => ok(false)); r.on('timeout', () => { r.destroy(); ok(false); });
});
const sleep = ms => new Promise(r => setTimeout(r, ms));

function start() {
  fs.mkdirSync(DIR, { recursive: true });
  const out = fs.openSync(LOG, 'a');
  const child = spawn(process.execPath, [path.join(__dirname, 'token-watcher.js')], {
    detached: true, stdio: ['ignore', out, out], windowsHide: true, env: { ...process.env, PORT: String(PORT) }
  });
  fs.writeFileSync(PID, String(child.pid));
  child.unref();
}

function open() {
  const cmd = process.platform === 'darwin' ? `open "${URL}"` : process.platform === 'win32' ? `start "" "${URL}"` : `xdg-open "${URL}"`;
  exec(cmd, () => {});
}

function stop() {
  let pid; try { pid = +fs.readFileSync(PID, 'utf8'); } catch { }
  if (!pid) return console.log('Token map is not running.');
  try { process.kill(pid); console.log('Token map stopped.'); } catch { console.log('Token map was not running.'); }
  try { fs.unlinkSync(PID); } catch { }
}

(async () => {
  try {
    if (args.startsWith('stop')) return stop();
    let up = await ping();
    if (args.startsWith('status')) return console.log(up ? `Token map is running at ${URL}` : 'Token map is not running.');
    if (!up) {
      start();
      for (let i = 0; i < 15 && !up; i++) { await sleep(200); up = await ping(); }
    }
    if (hook) return;
    if (args.startsWith('start')) return console.log(up ? `Token map is running at ${URL}` : `Token map did not start. See the log at ${LOG}`);
    if (!up) return console.log(`Token map did not start. See the log at ${LOG}`);
    open();
    console.log(`Token map is running at ${URL} (opened in your browser).`);
  } catch (e) {
    if (!hook) console.log('Token map error: ' + e.message);
  }
})();
