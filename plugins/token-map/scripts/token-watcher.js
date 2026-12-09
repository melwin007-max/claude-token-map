#!/usr/bin/env node
// Live token watcher for Claude Code sessions.
// Watches ~/.claude/projects for session files and serves a live map at http://127.0.0.1:4321
// Run:  node token-watcher.js        Options (env): PORT=4321  HOURS=24  CLAUDE_CONFIG_DIR=~/.claude
// No dependencies. Listens on 127.0.0.1 only; nothing leaves your machine.
'use strict';
const fs = require('fs'), path = require('path'), http = require('http'), os = require('os');

const PORT = +process.env.PORT || 4321;
const HOURS = +process.env.HOURS || 24;              // default time filter on the page
const KEEP = (+process.env.TOKEN_MAP_MAX_DAYS || 30) * 24; // how far back sessions are loaded (Claude Code keeps 30 days by default)
const hourOf = ts => { const t = ts ? Date.parse(ts) : NaN; return Math.floor((isNaN(t) ? Date.now() : t) / 3600e3); };
const BASE = path.join(process.env.CLAUDE_CONFIG_DIR || path.join(os.homedir(), '.claude'), 'projects');
// Extra places with Claude Code session files: the desktop app's Cowork sessions and TOKEN_MAP_EXTRA_DIRS.
function coworkBases() {
  const d = process.env.TOKEN_MAP_COWORK_DIR; if (d) return d === 'off' ? [] : [d];
  const h = os.homedir(), out = [];
  if (process.env.APPDATA) out.push(path.join(process.env.APPDATA, 'Claude', 'local-agent-mode-sessions'));
  return out.concat(path.join(h, 'Library', 'Application Support', 'Claude', 'local-agent-mode-sessions'), path.join(h, '.config', 'Claude', 'local-agent-mode-sessions'));
}
const subdirs = d => { try { return fs.readdirSync(d, { withFileTypes: true }).filter(e => e.isDirectory()).map(e => path.join(d, e.name)); } catch { return []; } };
function findRoots() {
  const rs = [{ dir: BASE, src: '' }], seen = new Set([path.resolve(BASE)]);
  const add = (d, src) => { try { if (fs.statSync(path.join(d, 'projects')).isDirectory()) d = path.join(d, 'projects'); } catch { }
    d = path.resolve(d); if (!seen.has(d)) { seen.add(d); rs.push({ dir: d, src }); } };
  for (const d of (process.env.TOKEN_MAP_EXTRA_DIRS || '').split(path.delimiter)) if (d) add(d, 'extra');
  for (const c of coworkBases()) for (const a of subdirs(c)) for (const b of subdirs(a)) for (const s of subdirs(b)) {
    const p = path.join(s, '.claude', 'projects'); try { if (fs.statSync(p).isDirectory()) add(p, 'cowork'); } catch { }
  }
  return rs;
}
let roots = [], rootsAt = 0;
const PAGE = path.join(__dirname, 'token-map.html');
const SCAN_MS = 1500;

const files = new Map();   // file path -> { off, rem, sid, sub }
const sess = new Map();    // session id -> summary
const clients = new Set(); // open SSE responses

const localDay = ts => { const d = ts ? new Date(ts) : new Date(); return isNaN(d) ? '' : d.toLocaleDateString('en-CA'); };
const clip = (s, n = 70) => { s = String(s).replace(/<[^>]+>/g, ' ').replace(/\s+/g, ' ').trim(); return s.length > n ? s.slice(0, n - 1) + '…' : s; };

function newSession(sid, project) {
  return { id: sid, project, file: null, cwd: '', branch: '', title: '', model: '', calls: 0, ctx: 0, peak: 0,
    compacts: 0, last: 0, started: '', ids: new Map(), byDay: {}, byHour: new Map(), spark: [], subRuns: new Set(),
    agents: new Map(), toolOwner: new Map(), toolInfo: new Map(), doneIds: new Set() };
}
const agentId = (subName, fb) => (subName || '').replace(/^agent-/, '').replace(/\.jsonl$/, '') || fb || '';
function getAgent(s, id) {
  let a = s.agents.get(id);
  if (!a) { a = { id, file: '', typ: '', desc: '', model: '', toolUse: '', started: '', depth: 0, calls: 0, ctx: 0, peak: 0, proc: 0, out: 0, last: 0,
    finished: s.doneIds.has(id), metaDone: false, ids: new Map(), acts: [] }; s.agents.set(id, a); }
  return a;
}
function actLabel(name, p) {
  p = p || {}; const base = x => String(x || '').split(/[\\/]/).pop();
  switch (name) {
    case 'Read': case 'Edit': case 'Write': case 'MultiEdit': case 'NotebookEdit': return name + ' ' + base(p.file_path || p.notebook_path);
    case 'Bash': return 'Bash: ' + clip(p.command || '', 48);
    case 'Grep': case 'Glob': return name + ' ' + clip(p.pattern || '', 40);
    case 'WebFetch': return 'Fetch ' + clip(p.url || '', 48);
    case 'WebSearch': return 'Search ' + clip(p.query || '', 44);
    case 'Agent': case 'Task': return 'Subagent: ' + clip(p.description || '', 44);
    case 'Skill': return 'Skill ' + (p.skill || p.command || '');
  }
  return String(name).replace(/^mcp__/, '').replace(/__/g, ' ');
}
function readMeta(a) {
  if (!a.file || (a.metaDone && a.finished)) return;
  let m; try { m = JSON.parse(fs.readFileSync(a.file.replace(/\.jsonl$/, '.meta.json'), 'utf8')); } catch { return; }
  a.metaDone = true; a.typ = m.agentType || a.typ; a.desc = m.description || a.desc; a.toolUse = m.toolUseId || a.toolUse;
  a.depth = m.spawnDepth || 0; if (!a.model) a.model = m.model || ''; if (m.finished) a.finished = true;
}
function agentState(a) { return a.finished ? 'done' : Date.now() - a.last < 90e3 ? 'running' : 'idle'; }
function agentList(s) {
  const out = [];
  for (const a of s.agents.values()) {
    if (!a.file) continue;
    const info = s.toolInfo.get(a.toolUse) || ['', ''], parent = s.toolOwner.get(a.toolUse) || '';
    let depth = a.depth;
    if (!depth) { depth = 1; for (let p = parent, n = 0; p && n < 8; n++) { depth++; const pa = s.agents.get(p); if (!pa) break; p = s.toolOwner.get(pa.toolUse) || ''; } }
    out.push({ id: a.id, type: a.typ || info[1], desc: a.desc || info[0], model: a.model, parent, depth, state: agentState(a), calls: a.calls,
      ctx: a.ctx, peak: a.peak, proc: a.proc, out: a.out, started: a.started, last: a.last, activity: a.acts.slice() });
  }
  out.sort((x, y) => x.started < y.started ? -1 : x.started > y.started ? 1 : 0);
  const known = new Set(out.map(c => c.id)), tree = [], add = p => { for (const c of out) if (c.parent === p) { tree.push(c); add(c.id); } };
  add(''); for (const c of out) if (c.parent && !known.has(c.parent)) tree.push(c);
  return tree;
}

function addUsage(s, key, ctx, out, day, sign, hour) {
  let h = s.byHour.get(hour); if (!h) s.byHour.set(hour, h = { proc: 0, out: 0 });
  h.proc += sign * (ctx + out); h.out += sign * out;
  const d = s.byDay[day] || (s.byDay[day] = { proc: 0, out: 0 });
  d.proc += sign * (ctx + out); d.out += sign * out;
}

function onLine(s, o, isSubFile, subName) {
  if (o.cwd && !isSubFile) s.cwd = o.cwd;
  if (o.entrypoint && !isSubFile) s.entry = o.entrypoint;
  if (o.gitBranch && !isSubFile) s.branch = o.gitBranch;
  if (o.timestamp && !s.started && !isSubFile) s.started = o.timestamp;
  if (o.type === 'system' && o.subtype === 'compact_boundary' && !isSubFile) s.compacts++;
  const m = o.message; if (!m) return;
  const aid = agentId(subName, o.agentId), a = isSubFile ? getAgent(s, aid) : null;
  if (a && !a.started) a.started = o.timestamp || '';
  const r = o.toolUseResult;
  if (o.type === 'user' && r && typeof r === 'object' && r.agentId && (!r.status || r.status === 'completed')) {
    s.doneIds.add(r.agentId); const x = s.agents.get(r.agentId); if (x) x.finished = true;
  }
  if (o.type === 'assistant' && Array.isArray(m.content)) for (const b of m.content) {
    if (b.type !== 'tool_use') continue;
    if (b.name === 'Agent' || b.name === 'Task') { s.toolOwner.set(b.id, isSubFile ? aid : ''); s.toolInfo.set(b.id, [(b.input || {}).description || '', (b.input || {}).subagent_type || '']); }
    if (a) { a.acts.push(actLabel(b.name, b.input)); if (a.acts.length > 6) a.acts.shift(); }
  }
  if (o.type === 'user' && !s.title && !isSubFile && !o.isSidechain && !o.isMeta) {
    const c = typeof m.content === 'string' ? m.content : Array.isArray(m.content) ? (m.content.find(b => b.type === 'text') || {}).text : '';
    if (c && !/^\s*</.test(c)) s.title = clip(c);
  }
  if (o.type !== 'assistant' || !m.usage) return;
  const u = m.usage, ctx = (u.input_tokens || 0) + (u.cache_creation_input_tokens || 0) + (u.cache_read_input_tokens || 0), out = u.output_tokens || 0;
  const side = isSubFile || o.isSidechain, key = (side ? 'sub:' + (subName || '') + ':' : '') + (m.id || o.uuid || Math.random());
  const day = localDay(o.timestamp), hour = hourOf(o.timestamp), prev = s.ids.get(key);
  if (prev) addUsage(s, key, prev.ctx, prev.out, prev.day, -1, prev.hour);
  s.ids.set(key, { ctx, out, day, hour });
  addUsage(s, key, ctx, out, day, 1, hour);
  if (side) {
    s.subRuns.add(subName || o.agentId || 'sidechain');
    if (a) {
      const id = m.id || o.uuid || key, pa = a.ids.get(id);
      if (pa) { a.proc -= pa.ctx + pa.out; a.out -= pa.out; } else a.calls++;
      a.ids.set(id, { ctx, out }); a.proc += ctx + out; a.out += out; a.ctx = ctx + out; a.peak = Math.max(a.peak, a.ctx);
      if (m.model && m.model !== '<synthetic>') a.model = m.model;
    }
    return;
  }
  if (m.model && m.model !== '<synthetic>') s.model = m.model;
  if (!prev) { s.calls++; s.spark.push(ctx + out); if (s.spark.length > 120) s.spark.shift(); }
  else s.spark[s.spark.length - 1] = ctx + out;
  s.ctx = ctx + out; s.peak = Math.max(s.peak, s.ctx);
}

function classify(rootDir, p) {
  const parts = path.relative(rootDir, p).split(path.sep);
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
  const old = sess.get(sid); sess.set(sid, Object.assign(newSession(sid, old.project), { src: old.src }));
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
  const list = [], changed = new Set(), cutoff = Date.now() - KEEP * 3600e3;
  if (Date.now() - rootsAt > 30e3) { roots = findRoots(); rootsAt = Date.now(); }
  const rootOf = new Map();
  for (const r of roots) { const n = list.length; walk(r.dir, 0, list); for (const p of list.slice(n)) rootOf.set(p, r); }
  for (const p of list) {
    let st; try { st = fs.statSync(p); } catch { continue; }
    if (st.mtimeMs < cutoff && !files.has(p)) continue;
    let f = files.get(p);
    if (!f) {
      const r = rootOf.get(p), c = classify(r.dir, p); if (!c) continue;
      f = { off: 0, rem: Buffer.alloc(0), ...c, src: r.src }; files.set(p, f);
      if (!sess.has(c.sid)) sess.set(c.sid, Object.assign(newSession(c.sid, c.project), { src: r.src }));
    }
    let s = sess.get(f.sid);
    if (!f.sub) s.file = p;
    s.last = Math.max(s.last, st.mtimeMs);
    let grew = false;
    try { grew = readNew(p, f, st); } catch (e) { /* file busy; next scan */ }
    s = sess.get(f.sid);
    if (f.sub) { const a = getAgent(s, agentId(f.subName)); a.file = p; a.last = Math.max(a.last, st.mtimeMs); if (grew || !a.metaDone) readMeta(a); }
    if (grew) changed.add(f.sid);
  }
  for (const [sid, s] of sess) if (s.last < cutoff) { sess.delete(sid); for (const [p, f] of files) if (f.sid === sid) files.delete(p); }
  if (changed.size) broadcast({ changed: [...changed] });
}

// summary lists the sessions active in the last win hours, with their usage in that window and today.
function summary(win) {
  const today = localDay(), out = [], since = Date.now() - win * 3600e3, h0 = Math.floor(since / 3600e3);
  let proc = 0, outTok = 0, wproc = 0, wout = 0;
  for (const s of sess.values()) {
    if (!s.file) continue;
    const d = s.byDay[today] || { proc: 0, out: 0 }; proc += d.proc; outTok += d.out;
    if (s.last < since) continue;
    const w = { proc: 0, out: 0 }; for (const [h, x] of s.byHour) if (h >= h0) { w.proc += x.proc; w.out += x.out; }
    wproc += w.proc; wout += w.out;
    out.push({ id: s.id, project: s.project, cwd: s.cwd, branch: s.branch, title: s.title, model: s.model, calls: s.calls,
      ctx: s.ctx, peak: s.peak, compacts: s.compacts, last: s.last, started: s.started, subagents: s.subRuns.size,
      source: s.src || '', entry: s.entry || '', host: '', remote: false,
      agentsRunning: [...s.agents.values()].filter(a => a.file && agentState(a) === 'running').length,
      today: d, win: w, spark: s.spark });
  }
  out.sort((a, b) => b.last - a.last);
  return { now: Date.now(), base: BASE, roots: roots.length, hub: false, hours: win, defaultHours: HOURS, maxHours: KEEP,
    today: { proc, out: outTok }, window: { proc: wproc, out: wout }, sessions: out };
}

function broadcast(obj) { const msg = 'data: ' + JSON.stringify(obj) + '\n\n'; for (const r of clients) r.write(msg); }

function send(res, code, type, body, extra = {}) {
  res.writeHead(code, { 'Content-Type': type, 'Cache-Control': 'no-store', ...extra }); res.end(body);
}

const server = http.createServer((req, res) => {
  const host = (req.headers.host || '').replace(/:\d+$/, '');
  if (!['localhost', '127.0.0.1', '[::1]'].includes(host)) return send(res, 403, 'text/plain', 'Local access only');
  const url = new URL(req.url, 'http://localhost');
  if (url.pathname === '/') {
    fs.readFile(PAGE, (e, b) => e ? send(res, 500, 'text/plain', 'token-map.html must sit next to token-watcher.js') : send(res, 200, 'text/html; charset=utf-8', b));
  } else if (url.pathname === '/api/sessions') {
    const h = +url.searchParams.get('hours');
    send(res, 200, 'application/json', JSON.stringify(summary(h > 0 ? Math.min(h, KEEP) : HOURS)));
  } else if (url.pathname === '/api/whoami') {
    send(res, 200, 'application/json', JSON.stringify({ app: 'token-map', pid: process.pid, port: PORT, version: 'node' }));
  } else if (url.pathname.startsWith('/api/session/')) {
    const parts = url.pathname.slice(13).split('/').map(decodeURIComponent), s = sess.get(parts[0]);
    if (!s || !s.file) return send(res, 404, 'text/plain', 'Unknown session');
    const from = Math.max(0, +url.searchParams.get('from') || 0);
    if (parts.length === 2 && parts[1] === 'agents') return send(res, 200, 'application/json', JSON.stringify({ agents: agentList(s) }));
    let file = null;
    if (parts.length === 1) file = s.file;
    else if (parts.length === 3 && parts[1] === 'agent' && s.agents.get(parts[2]) && s.agents.get(parts[2]).file) file = s.agents.get(parts[2]).file;
    if (!file) return send(res, 404, 'text/plain', 'Not found');
    fs.stat(file, (e, st) => {
      if (e) return send(res, 404, 'text/plain', 'Gone');
      if (from > st.size) return send(res, 200, 'text/plain', '', { 'X-Next': '0', 'X-Reset': '1' });
      const len = st.size - from, b = Buffer.alloc(len), fd = fs.openSync(file, 'r');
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
// also answer on IPv6 loopback, so http://localhost works where it means [::1]
const server6 = http.createServer(server.listeners('request')[0]); server6.on('error', () => { }); server6.listen(PORT, '::1');
server.on('error', e => { console.error(e.code === 'EADDRINUSE' ? `Port ${PORT} is already in use; another watcher is probably running.` : e.message); process.exit(0); });
server.listen(PORT, '127.0.0.1', () => {
  try { const d = path.join(os.homedir(), '.claude', 'token-map'); fs.mkdirSync(d, { recursive: true }); fs.writeFileSync(path.join(d, `watcher-${PORT}.pid`), String(process.pid)); } catch { }
  console.log(`Token watcher: watching ${BASE} (sessions from the last ${KEEP / 24} days)`);
  console.log(`Open http://127.0.0.1:${PORT}   ·   Ctrl+C to stop`);
});
