#!/usr/bin/env node
// Live token watcher for Claude Code sessions.
// Watches ~/.claude/projects for session files and serves a live map at http://localhost:4321
// Run:  node token-watcher.js        Options (env): PORT=4321  HOURS=24  CLAUDE_CONFIG_DIR=~/.claude
// No dependencies. Listens on 127.0.0.1 only; nothing leaves your machine.
'use strict';
const fs = require('fs'), path = require('path'), http = require('http'), os = require('os');

const PORT = +process.env.PORT || 4321;
const HOURS = +process.env.HOURS || 24;              // only sessions touched in this many hours
const BASE = path.join(process.env.CLAUDE_CONFIG_DIR || path.join(os.homedir(), '.claude'), 'projects');
const PAGE = path.join(__dirname, 'token-map.html');
const SCAN_MS = 1500;

const files = new Map();   // file path -> { off, rem, sid, sub }
const sess = new Map();    // session id -> summary
const clients = new Set(); // open SSE responses

const localDay = ts => { const d = ts ? new Date(ts) : new Date(); return isNaN(d) ? '' : d.toLocaleDateString('en-CA'); };
const clip = (s, n = 70) => { s = String(s).replace(/<[^>]+>/g, ' ').replace(/\s+/g, ' ').trim(); return s.length > n ? s.slice(0, n - 1) + '…' : s; };

function newSession(sid, project) {
  return { id: sid, project, file: null, cwd: '', branch: '', title: '', model: '', calls: 0, ctx: 0, peak: 0,
    compacts: 0, last: 0, started: '', ids: new Map(), byDay: {}, spark: [], subRuns: new Set() };
}

function addUsage(s, key, ctx, out, day, sign) {
  const d = s.byDay[day] || (s.byDay[day] = { proc: 0, out: 0 });
  d.proc += sign * (ctx + out); d.out += sign * out;
}

function onLine(s, o, isSubFile, subName) {
  if (o.cwd && !isSubFile) s.cwd = o.cwd;
  if (o.gitBranch && !isSubFile) s.branch = o.gitBranch;
  if (o.timestamp && !s.started && !isSubFile) s.started = o.timestamp;
  if (o.type === 'system' && o.subtype === 'compact_boundary' && !isSubFile) s.compacts++;
  const m = o.message; if (!m) return;
  if (o.type === 'user' && !s.title && !isSubFile && !o.isSidechain && !o.isMeta) {
    const c = typeof m.content === 'string' ? m.content : Array.isArray(m.content) ? (m.content.find(b => b.type === 'text') || {}).text : '';
    if (c && !/^\s*</.test(c)) s.title = clip(c);
  }
  if (o.type !== 'assistant' || !m.usage) return;
  const u = m.usage, ctx = (u.input_tokens || 0) + (u.cache_creation_input_tokens || 0) + (u.cache_read_input_tokens || 0), out = u.output_tokens || 0;
  const side = isSubFile || o.isSidechain, key = (side ? 'sub:' + (subName || '') + ':' : '') + (m.id || o.uuid || Math.random());
  const day = localDay(o.timestamp), prev = s.ids.get(key);
  if (prev) addUsage(s, key, prev.ctx, prev.out, prev.day, -1);
  s.ids.set(key, { ctx, out, day });
  addUsage(s, key, ctx, out, day, 1);
  if (side) { s.subRuns.add(subName || o.agentId || 'sidechain'); return; }
  if (m.model && m.model !== '<synthetic>') s.model = m.model;
  if (!prev) { s.calls++; s.spark.push(ctx + out); if (s.spark.length > 120) s.spark.shift(); }
  else s.spark[s.spark.length - 1] = ctx + out;
  s.ctx = ctx + out; s.peak = Math.max(s.peak, s.ctx);
}

function classify(p) {
  const parts = path.relative(BASE, p).split(path.sep);
  if (parts.length === 2) return { sid: parts[1].replace(/\.jsonl$/, ''), project: parts[0], sub: false };
  const i = parts.indexOf('subagents');
  if (i > 0) return { sid: parts[i - 1], project: parts[0], sub: true, subName: parts[parts.length - 1] };
  return null;
}

function walk(dir, depth, out) {
  let ents; try { ents = fs.readdirSync(dir, { withFileTypes: true }); } catch { return; }
  for (const e of ents) {
    const p = path.join(dir, e.name);
    if (e.isDirectory() && depth < 4) walk(p, depth + 1, out);
    else if (e.isFile() && e.name.endsWith('.jsonl')) out.push(p);
  }
}

function resetSession(sid) {
  const old = sess.get(sid); sess.set(sid, newSession(sid, old.project));
  for (const f of files.values()) if (f.sid === sid) { f.off = 0; f.rem = Buffer.alloc(0); }
}

function readNew(p, f, st) {
  if (st.size < f.off) { resetSession(f.sid); }
  if (st.size === f.off) return false;
  const len = st.size - f.off, b = Buffer.alloc(len), fd = fs.openSync(p, 'r');
  try { fs.readSync(fd, b, 0, len, f.off); } finally { fs.closeSync(fd); }
  f.off = st.size;
  const all = Buffer.concat([f.rem, b]), cut = all.lastIndexOf(10);
  if (cut < 0) { f.rem = all; return false; }
  f.rem = all.subarray(cut + 1);
  const s = sess.get(f.sid);
  for (const ln of all.subarray(0, cut).toString('utf8').split('\n')) {
    if (!ln.trim()) continue;
    let o; try { o = JSON.parse(ln); } catch { continue; }
    onLine(s, o, f.sub, f.subName);
  }
  return true;
}

function scan() {
  const list = [], changed = new Set(), cutoff = Date.now() - HOURS * 3600e3;
  walk(BASE, 0, list);
  for (const p of list) {
    let st; try { st = fs.statSync(p); } catch { continue; }
    if (st.mtimeMs < cutoff && !files.has(p)) continue;
    let f = files.get(p);
    if (!f) {
      const c = classify(p); if (!c) continue;
      f = { off: 0, rem: Buffer.alloc(0), ...c }; files.set(p, f);
      if (!sess.has(c.sid)) sess.set(c.sid, newSession(c.sid, c.project));
    }
    const s = sess.get(f.sid);
    if (!f.sub) s.file = p;
    s.last = Math.max(s.last, st.mtimeMs);
    try { if (readNew(p, f, st)) changed.add(f.sid); } catch (e) { /* file busy; next scan */ }
  }
  for (const [sid, s] of sess) if (s.last < cutoff) { sess.delete(sid); for (const [p, f] of files) if (f.sid === sid) files.delete(p); }
  if (changed.size) broadcast({ changed: [...changed] });
}

function summary() {
  const today = localDay(), out = [];
  let proc = 0, outTok = 0;
  for (const s of sess.values()) {
    if (!s.file) continue;
    const d = s.byDay[today] || { proc: 0, out: 0 }; proc += d.proc; outTok += d.out;
    out.push({ id: s.id, project: s.project, cwd: s.cwd, branch: s.branch, title: s.title, model: s.model, calls: s.calls,
      ctx: s.ctx, peak: s.peak, compacts: s.compacts, last: s.last, started: s.started, subagents: s.subRuns.size,
      today: d, spark: s.spark });
  }
  out.sort((a, b) => b.last - a.last);
  return { now: Date.now(), base: BASE, hours: HOURS, today: { proc, out: outTok }, sessions: out };
}

function broadcast(obj) { const msg = 'data: ' + JSON.stringify(obj) + '\n\n'; for (const r of clients) r.write(msg); }

function send(res, code, type, body, extra = {}) {
  res.writeHead(code, { 'Content-Type': type, 'Cache-Control': 'no-store', ...extra }); res.end(body);
}

const server = http.createServer((req, res) => {
  const host = (req.headers.host || '').split(':')[0];
  if (!['localhost', '127.0.0.1', '[::1]'].includes(host)) return send(res, 403, 'text/plain', 'Local access only');
  const url = new URL(req.url, 'http://localhost');
  if (url.pathname === '/') {
    fs.readFile(PAGE, (e, b) => e ? send(res, 500, 'text/plain', 'token-map.html must sit next to token-watcher.js') : send(res, 200, 'text/html; charset=utf-8', b));
  } else if (url.pathname === '/api/sessions') {
    send(res, 200, 'application/json', JSON.stringify(summary()));
  } else if (url.pathname.startsWith('/api/session/')) {
    const s = sess.get(decodeURIComponent(url.pathname.slice(13)));
    if (!s || !s.file) return send(res, 404, 'text/plain', 'Unknown session');
    const from = Math.max(0, +url.searchParams.get('from') || 0);
    fs.stat(s.file, (e, st) => {
      if (e) return send(res, 404, 'text/plain', 'Gone');
      if (from > st.size) return send(res, 200, 'text/plain', '', { 'X-Next': '0', 'X-Reset': '1' });
      const len = st.size - from, b = Buffer.alloc(len), fd = fs.openSync(s.file, 'r');
      try { fs.readSync(fd, b, 0, len, from); } finally { fs.closeSync(fd); }
      const cut = b.lastIndexOf(10) + 1;
      send(res, 200, 'text/plain; charset=utf-8', b.subarray(0, cut), { 'X-Next': String(from + cut) });
    });
  } else if (url.pathname === '/events') {
    res.writeHead(200, { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-store', Connection: 'keep-alive' });
    res.write('retry: 2000\n\n'); clients.add(res); req.on('close', () => clients.delete(res));
  } else send(res, 404, 'text/plain', 'Not found');
});

if (!fs.existsSync(BASE)) console.warn(`Note: ${BASE} does not exist yet. Start a Claude Code session, or set CLAUDE_CONFIG_DIR.`);
scan(); setInterval(scan, SCAN_MS);
setInterval(() => { for (const r of clients) r.write(': ping\n\n'); }, 15000);
server.on('error', e => { console.error(e.code === 'EADDRINUSE' ? `Port ${PORT} is already in use; another watcher is probably running.` : e.message); process.exit(0); });
server.listen(PORT, '127.0.0.1', () => {
  console.log(`Token watcher: watching ${BASE} (sessions from the last ${HOURS}h)`);
  console.log(`Open http://localhost:${PORT}   ·   Ctrl+C to stop`);
});
