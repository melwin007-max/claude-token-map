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
const URL = `http://127.0.0.1:${PORT}`; // not "localhost": on Windows that often means IPv6 [::1] first
const DIR = path.join(os.homedir(), '.claude', 'token-map');
const PID = path.join(DIR, `watcher-${PORT}.pid`), LOG = path.join(DIR, 'watcher.log');
const args = process.argv.slice(2).join(' ').trim().toLowerCase();
const hook = args.includes('--hook');

const ping = () => new Promise(ok => {
  const r = http.get({ host: '127.0.0.1', port: PORT, path: '/api/sessions', headers: { Host: 'localhost' }, timeout: 600 }, res => {
    let d = ''; res.on('data', c => d += c); res.on('end', () => { try { ok(!!JSON.parse(d).sessions); } catch { ok(false); } });
  });
  r.on('error', () => ok(false)); r.on('timeout', () => { r.destroy(); ok(false); });
});
// whoami: the PID the watcher on our port reports for itself (0 if nothing, or something else, answers)
const whoami = () => new Promise(ok => {
  const r = http.get({ host: '127.0.0.1', port: PORT, path: '/api/whoami', headers: { Host: 'localhost' }, timeout: 600 }, res => {
    let d = ''; res.on('data', c => d += c); res.on('end', () => { try { const j = JSON.parse(d); ok(j.app === 'token-map' ? +j.pid || 0 : 0); } catch { ok(0); } });
  });
  r.on('error', () => ok(0)); r.on('timeout', () => { r.destroy(); ok(0); });
});
const sleep = ms => new Promise(r => setTimeout(r, ms));

function start() {
  fs.mkdirSync(DIR, { recursive: true });
  const out = fs.openSync(LOG, 'a');
  const child = spawn(process.execPath, [path.join(__dirname, 'token-watcher.js')], {
    detached: true, stdio: ['ignore', out, out], windowsHide: true, env: { ...process.env, PORT: String(PORT) }
  });
  child.unref();
}

function open() {
  const cmd = process.platform === 'darwin' ? `open "${URL}"` : process.platform === 'win32' ? `start "" "${URL}"` : `xdg-open "${URL}"`;
  exec(cmd, () => {});
}

// Only kills a process that has just said, on this port, that it is the token map.
async function stop() {
  let pid = await whoami();
  if (!pid && await ping()) { try { pid = +fs.readFileSync(path.join(DIR, 'watcher.pid'), 'utf8'); fs.unlinkSync(path.join(DIR, 'watcher.pid')); } catch { } } // pre-0.2.2 watcher
  try { fs.unlinkSync(PID); } catch { }
  if (!pid) return console.log('Token map was not running.');
  try { process.kill(pid); } catch { return console.log('Token map was not running.'); }
  for (let i = 0; i < 20 && await ping(); i++) await sleep(100);
  console.log('Token map stopped.');
}

(async () => {
  try {
    if (args.startsWith('stop')) return stop();
    if (/^(hub|connect|disconnect)\b/.test(args)) return console.log('Hub mode needs the token map program, which could not be downloaded on this computer; the Node.js version only shows sessions on this computer.');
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
