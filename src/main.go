// token-map: live, local dashboard of Claude Code token usage.
//
//	token-map            start the watcher if needed and open the dashboard
//	token-map start      start the watcher in the background if needed (add --hook to print nothing)
//	token-map stop       stop the background watcher
//	token-map status     say whether it is running
//	token-map serve      run the watcher in the foreground
//	token-map version
//
// Settings (environment): TOKEN_MAP_PORT (4321), HOURS (24), CLAUDE_CONFIG_DIR (~/.claude).
// Listens on 127.0.0.1 only. Nothing leaves the computer.
package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed token-map.html
var page []byte

var version = "dev"

const scanEvery = 1500 * time.Millisecond

var (
	port   = envInt("TOKEN_MAP_PORT", envInt("PORT", 4321))
	hours  = envInt("HOURS", 24)                   // default time filter on the page
	keep   = envInt("TOKEN_MAP_MAX_DAYS", 30) * 24 // how far back sessions are loaded (Claude Code keeps 30 days by default)
	home   = mustHome()
	cfgDir = firstNonEmpty(os.Getenv("CLAUDE_CONFIG_DIR"), filepath.Join(home, ".claude"))
	base   = filepath.Join(cfgDir, "projects")
	dir    = filepath.Join(home, ".claude", "token-map")
	url    = fmt.Sprintf("http://127.0.0.1:%d", port) // not "localhost": on Windows that often means IPv6 [::1] first
)

func envInt(k string, d int) int {
	if v, err := strconv.Atoi(os.Getenv(k)); err == nil && v > 0 {
		return v
	}
	return d
}
func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
func mustHome() string {
	h, err := os.UserHomeDir()
	if err != nil {
		return "."
	}
	return h
}

// ---------- session state ----------

type dayTot struct {
	Proc int64 `json:"proc"`
	Out  int64 `json:"out"`
}
type use struct {
	ctx, out int64
	day      string
	hour     int64 // unix hour, for the time filter
}
type session struct {
	id, project, file, cwd, branch, title, model, started string
	calls, ctx, peak, last                                int64
	compacts                                              int
	ids                                                   map[string]use
	byDay                                                 map[string]*dayTot
	byHour                                                map[int64]*dayTot
	spark                                                 []int64
	subRuns                                               map[string]bool
	src, entry, host                                      string // src: "" (this computer), "cowork", "extra", "remote", "cloud"
	remote                                                bool
	agents                                                map[string]*agent
	toolOwner                                             map[string]string // Agent/Task tool_use id -> agent id that made the call ("" = main)
	toolInfo                                              map[string][2]string
	doneIDs                                               map[string]bool
}

// agent is one subagent run: its own transcript file under <session>/subagents/.
type agent struct {
	id, file, typ, desc, model, toolUse, started, parent string
	depth                                                int
	calls, ctx, peak, proc, out, last                    int64
	finished, metaDone                                   bool
	ids                                                  map[string]use
	acts                                                 []string
}
type fileState struct {
	off     int64
	rem     []byte
	sid     string
	project string
	sub     bool
	subName string
	src     string
}

type line struct {
	ToolUseResult json.RawMessage `json:"toolUseResult"`
	Entrypoint    string          `json:"entrypoint"`
	Type          string          `json:"type"`
	Subtype       string          `json:"subtype"`
	Cwd           string          `json:"cwd"`
	GitBranch     string          `json:"gitBranch"`
	Timestamp     string          `json:"timestamp"`
	IsSidechain   bool            `json:"isSidechain"`
	IsMeta        bool            `json:"isMeta"`
	UUID          string          `json:"uuid"`
	AgentID       string          `json:"agentId"`
	Message       *struct {
		ID      string          `json:"id"`
		Model   string          `json:"model"`
		Content json.RawMessage `json:"content"`
		Usage   *struct {
			In  int64 `json:"input_tokens"`
			CC  int64 `json:"cache_creation_input_tokens"`
			CR  int64 `json:"cache_read_input_tokens"`
			Out int64 `json:"output_tokens"`
		} `json:"usage"`
	} `json:"message"`
}

var (
	mu       sync.Mutex
	files    = map[string]*fileState{}
	sessions = map[string]*session{}
	clients  = map[chan []byte]bool{}
	cmu      sync.Mutex
	anon     int64
)

func newSession(sid, project string) *session {
	return &session{id: sid, project: project, ids: map[string]use{}, byDay: map[string]*dayTot{}, byHour: map[int64]*dayTot{}, subRuns: map[string]bool{},
		agents: map[string]*agent{}, toolOwner: map[string]string{}, toolInfo: map[string][2]string{}, doneIDs: map[string]bool{}}
}

func localDay(ts string) string {
	t := time.Now()
	if ts != "" {
		p, err := time.Parse(time.RFC3339Nano, ts)
		if err != nil {
			return ""
		}
		t = p
	}
	return t.Local().Format("2006-01-02")
}

func clip(s string, n int) string {
	var b strings.Builder
	in := false
	for _, r := range s { // drop <tags>
		switch {
		case r == '<':
			in = true
		case r == '>' && in:
			in = false
			b.WriteRune(' ')
		case !in:
			b.WriteRune(r)
		}
	}
	s = strings.Join(strings.Fields(b.String()), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

func firstText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) == nil {
		for _, b := range blocks {
			if b.Type == "text" {
				return b.Text
			}
		}
	}
	return ""
}

func (s *session) add(u use, sign int64) {
	d := s.byDay[u.day]
	if d == nil {
		d = &dayTot{}
		s.byDay[u.day] = d
	}
	d.Proc += sign * (u.ctx + u.out)
	d.Out += sign * u.out
	h := s.byHour[u.hour]
	if h == nil {
		h = &dayTot{}
		s.byHour[u.hour] = h
	}
	h.Proc += sign * (u.ctx + u.out)
	h.Out += sign * u.out
}

// hourOf: the unix hour of a timestamp (now if empty or unreadable).
func hourOf(ts string) int64 {
	if t, err := time.Parse(time.RFC3339Nano, ts); err == nil {
		return t.Unix() / 3600
	}
	return time.Now().Unix() / 3600
}

// since sums a session's usage from the given unix hour on.
func (s *session) since(h0 int64) (d dayTot) {
	for h, x := range s.byHour {
		if h >= h0 {
			d.Proc += x.Proc
			d.Out += x.Out
		}
	}
	return
}

func onLine(s *session, o *line, subFile bool, subName string) {
	if !subFile {
		if o.Cwd != "" {
			s.cwd = o.Cwd
		}
		if o.GitBranch != "" {
			s.branch = o.GitBranch
		}
		if o.Timestamp != "" && s.started == "" {
			s.started = o.Timestamp
		}
		if o.Entrypoint != "" {
			s.entry = o.Entrypoint
		}
		if o.Type == "system" && o.Subtype == "compact_boundary" {
			s.compacts++
		}
	}
	m := o.Message
	if m == nil {
		return
	}
	aid := agentID(subName, o.AgentID)
	var a *agent
	if subFile {
		a = s.agent(aid)
		if a.started == "" {
			a.started = o.Timestamp
		}
	}
	if o.Type == "user" && len(o.ToolUseResult) > 0 && o.ToolUseResult[0] == '{' {
		var r struct {
			AgentID string `json:"agentId"`
			Status  string `json:"status"`
		}
		if json.Unmarshal(o.ToolUseResult, &r) == nil && r.AgentID != "" && (r.Status == "" || r.Status == "completed") {
			s.doneIDs[r.AgentID] = true
			if x := s.agents[r.AgentID]; x != nil {
				x.finished = true
			}
		}
	}
	if o.Type == "assistant" {
		for _, b := range toolUses(m.Content) {
			if b.Name == "Agent" || b.Name == "Task" {
				owner := ""
				if subFile {
					owner = aid
				}
				s.toolOwner[b.ID] = owner
				var in struct {
					D string `json:"description"`
					T string `json:"subagent_type"`
				}
				json.Unmarshal(b.Input, &in)
				s.toolInfo[b.ID] = [2]string{in.D, in.T}
			}
			if a != nil {
				a.acts = append(a.acts, actLabel(b.Name, b.Input))
				if len(a.acts) > 6 {
					a.acts = a.acts[1:]
				}
			}
		}
	}
	if o.Type == "user" && s.title == "" && !subFile && !o.IsSidechain && !o.IsMeta {
		if t := firstText(m.Content); t != "" && !strings.HasPrefix(strings.TrimSpace(t), "<") {
			s.title = clip(t, 70)
		}
	}
	if o.Type != "assistant" || m.Usage == nil {
		return
	}
	u := use{ctx: m.Usage.In + m.Usage.CC + m.Usage.CR, out: m.Usage.Out, day: localDay(o.Timestamp), hour: hourOf(o.Timestamp)}
	side := subFile || o.IsSidechain
	id := firstNonEmpty(m.ID, o.UUID)
	if id == "" {
		anon++
		id = "anon" + strconv.FormatInt(anon, 10)
	}
	key := id
	if side {
		key = "sub:" + subName + ":" + id
	}
	prev, had := s.ids[key]
	if had {
		s.add(prev, -1)
	}
	s.ids[key] = u
	s.add(u, 1)
	if side {
		s.subRuns[firstNonEmpty(firstNonEmpty(subName, o.AgentID), "sidechain")] = true
		if a != nil {
			pa, had := a.ids[id]
			if had {
				a.proc -= pa.ctx + pa.out
				a.out -= pa.out
			} else {
				a.calls++
			}
			a.ids[id] = u
			a.proc += u.ctx + u.out
			a.out += u.out
			a.ctx = u.ctx + u.out
			if a.ctx > a.peak {
				a.peak = a.ctx
			}
			if m.Model != "" && m.Model != "<synthetic>" {
				a.model = m.Model
			}
		}
		return
	}
	if m.Model != "" && m.Model != "<synthetic>" {
		s.model = m.Model
	}
	total := u.ctx + u.out
	if !had {
		s.calls++
		s.spark = append(s.spark, total)
		if len(s.spark) > 120 {
			s.spark = s.spark[1:]
		}
	} else if len(s.spark) > 0 {
		s.spark[len(s.spark)-1] = total
	}
	s.ctx = total
	if total > s.peak {
		s.peak = total
	}
}

func agentID(subName, fallback string) string {
	n := strings.TrimSuffix(strings.TrimPrefix(subName, "agent-"), ".jsonl")
	return firstNonEmpty(n, fallback)
}

func (s *session) agent(id string) *agent {
	a := s.agents[id]
	if a == nil {
		a = &agent{id: id, ids: map[string]use{}, finished: s.doneIDs[id]}
		s.agents[id] = a
	}
	return a
}

type toolUse struct {
	Type  string          `json:"type"`
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
}

func toolUses(raw json.RawMessage) []toolUse {
	if len(raw) == 0 || raw[0] != '[' {
		return nil
	}
	var bs []toolUse
	if json.Unmarshal(raw, &bs) != nil {
		return nil
	}
	out := bs[:0]
	for _, b := range bs {
		if b.Type == "tool_use" {
			out = append(out, b)
		}
	}
	return out
}

// actLabel is a short, human label for one tool call ("Read main.go", "Bash: go test ./...").
func actLabel(name string, raw json.RawMessage) string {
	var in map[string]any
	json.Unmarshal(raw, &in)
	str := func(k string) string { v, _ := in[k].(string); return v }
	base := func(p string) string {
		p = strings.ReplaceAll(p, "\\", "/")
		if i := strings.LastIndex(p, "/"); i >= 0 {
			return p[i+1:]
		}
		return p
	}
	switch name {
	case "Read", "Edit", "Write", "MultiEdit", "NotebookEdit":
		return name + " " + base(firstNonEmpty(str("file_path"), str("notebook_path")))
	case "Bash":
		return "Bash: " + clip(str("command"), 48)
	case "Grep", "Glob":
		return name + " " + clip(str("pattern"), 40)
	case "WebFetch":
		return "Fetch " + clip(str("url"), 48)
	case "WebSearch":
		return "Search " + clip(str("query"), 44)
	case "Agent", "Task":
		return "Subagent: " + clip(str("description"), 44)
	case "Skill":
		return "Skill " + firstNonEmpty(str("skill"), str("command"))
	}
	return strings.ReplaceAll(strings.TrimPrefix(name, "mcp__"), "__", " ")
}

// readMeta loads agent-<id>.meta.json (type, description, parent call, depth, finished) when it exists.
func readMeta(a *agent) {
	if a.file == "" || (a.metaDone && a.finished) {
		return
	}
	b, err := os.ReadFile(strings.TrimSuffix(a.file, ".jsonl") + ".meta.json")
	if err != nil {
		return
	}
	var m struct {
		Type     string `json:"agentType"`
		Desc     string `json:"description"`
		ToolUse  string `json:"toolUseId"`
		Depth    int    `json:"spawnDepth"`
		Model    string `json:"model"`
		Finished bool   `json:"finished"`
	}
	if json.Unmarshal(b, &m) != nil {
		return
	}
	a.metaDone = true
	a.typ, a.desc, a.toolUse, a.depth = firstNonEmpty(m.Type, a.typ), firstNonEmpty(m.Desc, a.desc), firstNonEmpty(m.ToolUse, a.toolUse), m.Depth
	if a.model == "" {
		a.model = m.Model
	}
	if m.Finished {
		a.finished = true
	}
}

// root is a "projects" folder holding Claude Code session files.
type root struct{ dir, src string }

var (
	roots   []root
	rootsAt time.Time
)

// coworkBases: where the Claude desktop app keeps Cowork sessions on this computer (undocumented; may change).
func coworkBases() []string {
	if d := os.Getenv("TOKEN_MAP_COWORK_DIR"); d != "" {
		if d == "off" {
			return nil
		}
		return []string{d}
	}
	var out []string
	if a := os.Getenv("APPDATA"); a != "" {
		out = append(out, filepath.Join(a, "Claude", "local-agent-mode-sessions"))
	}
	return append(out, filepath.Join(home, "Library", "Application Support", "Claude", "local-agent-mode-sessions"),
		filepath.Join(home, ".config", "Claude", "local-agent-mode-sessions"))
}

// findRoots: ~/.claude/projects, the desktop app's Cowork session folders, and TOKEN_MAP_EXTRA_DIRS.
func findRoots() []root {
	rs := []root{{base, ""}}
	seen := map[string]bool{filepath.Clean(base): true}
	add := func(d, src string) {
		if st, err := os.Stat(filepath.Join(d, "projects")); err == nil && st.IsDir() {
			d = filepath.Join(d, "projects")
		}
		if d = filepath.Clean(d); !seen[d] {
			seen[d] = true
			rs = append(rs, root{d, src})
		}
	}
	for _, d := range filepath.SplitList(os.Getenv("TOKEN_MAP_EXTRA_DIRS")) {
		if d != "" {
			add(d, "extra")
		}
	}
	for _, c := range coworkBases() {
		m, _ := filepath.Glob(filepath.Join(c, "*", "*", "*", ".claude", "projects"))
		for _, d := range m {
			add(d, "cowork")
		}
	}
	return rs
}

func classify(rootDir, p string) (sid, project string, sub bool, subName string, ok bool) {
	rel, err := filepath.Rel(rootDir, p)
	if err != nil {
		return
	}
	parts := strings.Split(rel, string(filepath.Separator))
	if len(parts) == 2 {
		return strings.TrimSuffix(parts[1], ".jsonl"), parts[0], false, "", true
	}
	for i, x := range parts {
		if x == "subagents" && i > 0 {
			return parts[i-1], parts[0], true, parts[len(parts)-1], true
		}
	}
	return
}

func walk(d string, depth int, out *[]string) {
	ents, err := os.ReadDir(d)
	if err != nil {
		return
	}
	for _, e := range ents {
		p := filepath.Join(d, e.Name())
		if e.IsDir() && depth < 4 {
			walk(p, depth+1, out)
		} else if !e.IsDir() && strings.HasSuffix(e.Name(), ".jsonl") {
			*out = append(*out, p)
		}
	}
}

func resetSession(sid string) {
	old := sessions[sid]
	sessions[sid] = newSession(sid, old.project)
	sessions[sid].src = old.src
	for _, f := range files {
		if f.sid == sid {
			f.off, f.rem = 0, nil
		}
	}
}

func readNew(p string, f *fileState, size int64) bool {
	if size < f.off {
		resetSession(f.sid)
	}
	if size == f.off {
		return false
	}
	fh, err := os.Open(p)
	if err != nil {
		return false
	}
	defer fh.Close()
	buf := make([]byte, size-f.off)
	n, _ := fh.ReadAt(buf, f.off)
	buf = buf[:n]
	f.off += int64(n)
	all := append(f.rem, buf...)
	cut := bytes.LastIndexByte(all, '\n')
	if cut < 0 {
		f.rem = all
		return false
	}
	f.rem = append([]byte(nil), all[cut+1:]...)
	s := sessions[f.sid]
	for _, ln := range bytes.Split(all[:cut], []byte{'\n'}) {
		if len(bytes.TrimSpace(ln)) == 0 {
			continue
		}
		var o line
		if json.Unmarshal(ln, &o) != nil {
			continue
		}
		onLine(s, &o, f.sub, f.subName)
	}
	return true
}

func scan() {
	if time.Since(rootsAt) > 30*time.Second {
		rs := findRoots()
		mu.Lock()
		roots, rootsAt = rs, time.Now()
		mu.Unlock()
	}
	var list []string
	rootOf := map[string]root{}
	for _, r := range roots { // only scan() writes roots, so reading it here without the lock is safe
		n := len(list)
		walk(r.dir, 0, &list)
		for _, p := range list[n:] {
			rootOf[p] = r
		}
	}
	cutoff := time.Now().Add(-time.Duration(keep) * time.Hour)
	changed := map[string]bool{}
	mu.Lock()
	for _, p := range list {
		st, err := os.Stat(p)
		if err != nil {
			continue
		}
		f := files[p]
		if f == nil {
			if st.ModTime().Before(cutoff) {
				continue
			}
			r := rootOf[p]
			sid, project, sub, subName, ok := classify(r.dir, p)
			if !ok {
				continue
			}
			f = &fileState{sid: sid, project: project, sub: sub, subName: subName, src: r.src}
			files[p] = f
			if sessions[sid] == nil || sessions[sid].remote { // a file beats telemetry for the same session
				sessions[sid] = newSession(sid, project)
				sessions[sid].src = r.src
			}
		}
		s := sessions[f.sid]
		ms := st.ModTime().UnixMilli()
		if !f.sub {
			s.file = p
		}
		if ms > s.last {
			s.last = ms
		}
		grew := readNew(p, f, st.Size())
		s = sessions[f.sid] // readNew may have reset the session
		if f.sub {
			a := s.agent(agentID(f.subName, ""))
			a.file = p
			if ms > a.last {
				a.last = ms
			}
			if grew || !a.metaDone {
				readMeta(a)
			}
		}
		if grew {
			changed[f.sid] = true
		}
	}
	for sid, s := range sessions {
		if s.last < cutoff.UnixMilli() {
			delete(sessions, sid)
			for p, f := range files {
				if f.sid == sid {
					delete(files, p)
				}
			}
		}
	}
	mu.Unlock()
	if len(changed) > 0 {
		ids := make([]string, 0, len(changed))
		for k := range changed {
			ids = append(ids, k)
		}
		b, _ := json.Marshal(map[string]any{"changed": ids})
		broadcast(b)
	}
}

type card struct {
	ID        string  `json:"id"`
	Project   string  `json:"project"`
	Cwd       string  `json:"cwd"`
	Branch    string  `json:"branch"`
	Title     string  `json:"title"`
	Model     string  `json:"model"`
	Calls     int64   `json:"calls"`
	Ctx       int64   `json:"ctx"`
	Peak      int64   `json:"peak"`
	Compacts  int     `json:"compacts"`
	Last      int64   `json:"last"`
	Started   string  `json:"started"`
	Subagents int     `json:"subagents"`
	Running   int     `json:"agentsRunning"`
	Source    string  `json:"source"`
	Entry     string  `json:"entry"`
	Host      string  `json:"host"`
	Remote    bool    `json:"remote"`
	Today     dayTot  `json:"today"`
	Win       dayTot  `json:"win"`
	Spark     []int64 `json:"spark"`
}

// summary lists the sessions active in the last win hours, with their usage in that window and today.
func summary(win int) map[string]any {
	today := localDay("")
	now := time.Now()
	since := now.Add(-time.Duration(win) * time.Hour)
	h0 := since.Unix() / 3600
	var tot, wtot dayTot
	out := []card{}
	mu.Lock()
	for _, s := range sessions {
		if s.file == "" && !s.remote {
			continue
		}
		var d dayTot
		if x := s.byDay[today]; x != nil {
			d = *x
		}
		tot.Proc += d.Proc
		tot.Out += d.Out
		if s.last < since.UnixMilli() {
			continue
		}
		wd := s.since(h0)
		wtot.Proc += wd.Proc
		wtot.Out += wd.Out
		run := 0
		for _, a := range s.agents {
			if agentState(a) == "running" {
				run++
			}
		}
		out = append(out, card{s.id, s.project, s.cwd, s.branch, s.title, s.model, s.calls, s.ctx, s.peak, s.compacts,
			s.last, s.started, len(s.subRuns), run, s.src, s.entry, s.host, s.remote, d, wd, append([]int64{}, s.spark...)})
	}
	mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Last > out[j].Last })
	mu.Lock()
	nr := len(roots)
	mu.Unlock()
	return map[string]any{"now": now.UnixMilli(), "base": base, "roots": nr, "hub": hub.On, "hours": win, "defaultHours": hours, "maxHours": keep,
		"version": version, "today": tot, "window": wtot, "sessions": out}
}

// agentState: "done" once Claude Code marks it finished; "running" if its file changed in the last 90 s; else "idle".
func agentState(a *agent) string {
	if a.finished {
		return "done"
	}
	if time.Now().UnixMilli()-a.last < 90_000 {
		return "running"
	}
	return "idle"
}

type agentCard struct {
	ID       string   `json:"id"`
	Type     string   `json:"type"`
	Desc     string   `json:"desc"`
	Model    string   `json:"model"`
	Parent   string   `json:"parent"`
	Depth    int      `json:"depth"`
	State    string   `json:"state"`
	Calls    int64    `json:"calls"`
	Ctx      int64    `json:"ctx"`
	Peak     int64    `json:"peak"`
	Proc     int64    `json:"proc"`
	Out      int64    `json:"out"`
	Started  string   `json:"started"`
	Last     int64    `json:"last"`
	Activity []string `json:"activity"`
}

func (s *session) parentOf(a *agent) string { return firstNonEmpty(a.parent, s.toolOwner[a.toolUse]) }

// agentList returns a session's subagents, parents before children, oldest first.
func agentList(s *session) []agentCard {
	out := []agentCard{}
	for _, a := range s.agents {
		if a.file == "" && !s.remote {
			continue
		}
		info := s.toolInfo[a.toolUse]
		parent := s.parentOf(a)
		depth := a.depth
		if depth == 0 {
			depth = 1
			for p, n := parent, 0; p != "" && n < 8; n++ {
				depth++
				if pa := s.agents[p]; pa != nil {
					p = s.parentOf(pa)
				} else {
					break
				}
			}
		}
		out = append(out, agentCard{a.id, firstNonEmpty(a.typ, info[1]), firstNonEmpty(a.desc, info[0]), a.model, parent, depth, agentState(a),
			a.calls, a.ctx, a.peak, a.proc, a.out, a.started, a.last, append([]string{}, a.acts...)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Started < out[j].Started })
	// put each child right after its parent
	byParent := map[string][]agentCard{}
	for _, c := range out {
		byParent[c.Parent] = append(byParent[c.Parent], c)
	}
	known := map[string]bool{}
	for _, c := range out {
		known[c.ID] = true
	}
	var tree []agentCard
	var add func(p string)
	add = func(p string) {
		for _, c := range byParent[p] {
			tree = append(tree, c)
			add(c.ID)
		}
	}
	add("")
	for p, cs := range byParent { // parents we never saw: keep the children anyway
		if p != "" && !known[p] {
			tree = append(tree, cs...)
		}
	}
	return tree
}

// serveFrom sends the complete lines of file from byte offset `from` on, with the next offset in X-Next.
func serveFrom(w http.ResponseWriter, file string, from int64) {
	fh, err := os.Open(file)
	if err != nil {
		http.Error(w, "Gone", http.StatusNotFound)
		return
	}
	defer fh.Close()
	st, _ := fh.Stat()
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	if from < 0 || from > st.Size() {
		w.Header().Set("X-Next", "0")
		w.Header().Set("X-Reset", "1")
		return
	}
	buf := make([]byte, st.Size()-from)
	n, _ := fh.ReadAt(buf, from)
	cut := bytes.LastIndexByte(buf[:n], '\n') + 1
	w.Header().Set("X-Next", strconv.FormatInt(from+int64(cut), 10))
	w.Write(buf[:cut])
}

func broadcast(b []byte) {
	cmu.Lock()
	defer cmu.Unlock()
	for c := range clients {
		select {
		case c <- b:
		default:
		}
	}
}

// ---------- HTTP ----------

func handler(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/v1/") {
		hubHandler(w, r)
		return
	}
	if !isLoopback(r) { // the dashboard and its API never answer other computers, even in hub mode
		http.Error(w, "Local access only", http.StatusForbidden)
		return
	}
	host := r.Host
	if i := strings.LastIndex(host, ":"); i >= 0 && !strings.HasSuffix(host, "]") {
		host = host[:i]
	}
	if host != "localhost" && host != "127.0.0.1" && host != "[::1]" {
		http.Error(w, "Local access only", http.StatusForbidden)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	switch p := r.URL.Path; {
	case p == "/":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(page)
	case p == "/api/sessions":
		w.Header().Set("Content-Type", "application/json")
		win := hours
		if v, err := strconv.Atoi(r.URL.Query().Get("hours")); err == nil && v > 0 {
			win = min(v, keep)
		}
		json.NewEncoder(w).Encode(summary(win))
	case p == "/api/whoami":
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"app": "token-map", "pid": os.Getpid(), "port": port, "version": version})
	case strings.HasPrefix(p, "/api/session/"):
		// /api/session/<id>?from=N            the main transcript, from byte N
		// /api/session/<id>/agents            the session's subagents
		// /api/session/<id>/agent/<aid>?from=N  one subagent's transcript, from byte N
		parts := strings.Split(strings.TrimPrefix(p, "/api/session/"), "/")
		from, _ := strconv.ParseInt(r.URL.Query().Get("from"), 10, 64)
		mu.Lock()
		s := sessions[parts[0]]
		if s == nil || (s.file == "" && !(s.remote && len(parts) == 2)) { // hub sessions have no transcript, only numbers
			mu.Unlock()
			http.Error(w, "Unknown session", http.StatusNotFound)
			return
		}
		switch {
		case len(parts) == 1:
			file := s.file
			mu.Unlock()
			serveFrom(w, file, from)
		case len(parts) == 2 && parts[1] == "agents":
			list := agentList(s)
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]any{"agents": list})
		case len(parts) == 3 && parts[1] == "agent" && s.agents[parts[2]] != nil && s.agents[parts[2]].file != "":
			file := s.agents[parts[2]].file
			mu.Unlock()
			serveFrom(w, file, from)
		default:
			mu.Unlock()
			http.NotFound(w, r)
		}
	case p == "/events":
		fl, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "No streaming", 500)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		c := make(chan []byte, 8)
		cmu.Lock()
		clients[c] = true
		cmu.Unlock()
		defer func() { cmu.Lock(); delete(clients, c); cmu.Unlock() }()
		fmt.Fprint(w, "retry: 2000\n\n")
		fl.Flush()
		tick := time.NewTicker(15 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-r.Context().Done():
				return
			case b := <-c:
				fmt.Fprintf(w, "data: %s\n\n", b)
			case <-tick.C:
				fmt.Fprint(w, ": ping\n\n")
			}
			fl.Flush()
		}
	default:
		http.NotFound(w, r)
	}
}

func serve() {
	if _, err := os.Stat(base); err != nil {
		fmt.Printf("Note: %s does not exist yet. Start a Claude Code session, or set CLAUDE_CONFIG_DIR.\n", base)
	}
	hub = loadHub()
	ln, err := net.Listen("tcp", fmt.Sprintf("%s:%d", bindAddr(), port))
	if err != nil {
		fmt.Println("Could not start:", err, "(another watcher may already be running)")
		return
	}
	os.MkdirAll(dir, 0o755)
	os.WriteFile(pidFile(), []byte(strconv.Itoa(os.Getpid())), 0o644)
	go func() { // the first scan can take a few seconds with 30 days of sessions; the page fills in as it goes
		scan()
		for range time.Tick(scanEvery) {
			scan()
		}
	}()
	fmt.Printf("Token map %s: watching %s (sessions from the last %d days)\nOpen %s  ·  Ctrl+C to stop\n", version, base, keep/24, url)
	if hub.On {
		fmt.Printf("Hub mode on: accepting OTLP/JSON usage at http://<this computer>:%d/v1/logs (secret required)\n", port)
	}
	if os.Getenv("TOKEN_MAP_BIND") == "" { // also answer on IPv6 loopback, so http://localhost works where it means [::1]
		if ln6, err := net.Listen("tcp", fmt.Sprintf("[::1]:%d", port)); err == nil {
			go http.Serve(ln6, http.HandlerFunc(handler))
		} else if !strings.Contains(err.Error(), "address family") && !strings.Contains(err.Error(), "cannot assign") {
			fmt.Printf("Note: another program is using [::1]:%d, so http://localhost:%d may not reach the token map. Use %s\n", port, port, url)
		}
	}
	if err := http.Serve(ln, http.HandlerFunc(handler)); err != nil {
		fmt.Println("Could not start:", err, "(another watcher may already be running)")
	}
}

// ---------- control ----------

// ping returns the running watcher's version, or "" if nothing answers.
func ping() string {
	req, _ := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:%d/api/sessions", port), nil)
	req.Host = "localhost"
	cl := http.Client{Timeout: 700 * time.Millisecond}
	res, err := cl.Do(req)
	if err != nil {
		return ""
	}
	defer res.Body.Close()
	var v struct {
		Version  *string `json:"version"`
		Sessions []any   `json:"sessions"`
	}
	if json.NewDecoder(res.Body).Decode(&v) != nil || v.Sessions == nil {
		return ""
	}
	if v.Version == nil {
		return "node"
	}
	return *v.Version
}

func pidFile() string { return filepath.Join(dir, fmt.Sprintf("watcher-%d.pid", port)) }

// whoami asks the watcher on our port for its process id. 0 if nothing (or something else) answers.
func whoami() int {
	req, _ := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:%d/api/whoami", port), nil)
	req.Host = "localhost"
	cl := http.Client{Timeout: 700 * time.Millisecond}
	res, err := cl.Do(req)
	if err != nil {
		return 0
	}
	defer res.Body.Close()
	var v struct {
		App string `json:"app"`
		Pid int    `json:"pid"`
	}
	if json.NewDecoder(res.Body).Decode(&v) != nil || v.App != "token-map" {
		return 0
	}
	return v.Pid
}

// stop ends the watcher on this port. It only kills a process that has just told us, on this port,
// that it is the token map; a stale PID file can never make it kill something else.
func stop() bool {
	defer os.Remove(pidFile())
	pid := whoami()
	if pid <= 0 && ping() != "" {
		// a watcher from before v0.2.2 (no /api/whoami) answers on this port: use its PID file
		if b, err := os.ReadFile(filepath.Join(dir, "watcher.pid")); err == nil {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
			os.Remove(filepath.Join(dir, "watcher.pid"))
		}
	}
	if pid <= 0 {
		return false
	}
	p, err := os.FindProcess(pid)
	if err != nil || p.Kill() != nil {
		return false
	}
	for i := 0; i < 20 && ping() != ""; i++ {
		time.Sleep(100 * time.Millisecond)
	}
	return true
}

func start() bool {
	if v := ping(); v != "" {
		if v == version {
			return true
		}
		stop() // an older watcher is running: replace it
		for i := 0; i < 10 && ping() != ""; i++ {
			time.Sleep(150 * time.Millisecond)
		}
	}
	self, err := os.Executable()
	if err != nil {
		return false
	}
	os.MkdirAll(dir, 0o755)
	log, _ := os.OpenFile(filepath.Join(dir, "watcher.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	launch := func(breakaway bool) *exec.Cmd {
		c := exec.Command(self, "serve")
		c.Stdout, c.Stderr, c.Env = log, log, os.Environ()
		detach(c, breakaway)
		if c.Start() != nil {
			return nil
		}
		return c
	}
	c := launch(true)
	if c == nil {
		if c = launch(false); c == nil {
			return false
		}
	}
	c.Process.Release()
	for i := 0; i < 20; i++ {
		time.Sleep(150 * time.Millisecond)
		if ping() != "" {
			return true
		}
	}
	return false
}

func main() {
	cmd, hook := "open", false
	var rest []string
	for _, a := range os.Args[1:] {
		switch l := strings.ToLower(a); {
		case l == "--hook":
			hook = true
		case cmd == "open" && (l == "open" || l == "start" || l == "stop" || l == "status" || l == "serve" || l == "version" || l == "--version" ||
			l == "hub" || l == "connect" || l == "disconnect"):
			cmd = l
		default:
			rest = append(rest, a)
		}
	}
	arg := func(i int) string {
		if i < len(rest) {
			return rest[i]
		}
		return ""
	}
	if hook && cmd == "open" {
		cmd = "start"
	}
	switch cmd {
	case "hub":
		hubCmd(strings.ToLower(arg(0)))
	case "connect":
		connectCmd(arg(0), arg(1))
	case "disconnect":
		disconnectCmd()
	case "serve":
		serve()
	case "version", "--version":
		fmt.Println("token-map", version)
	case "status":
		if v := ping(); v != "" {
			if v == "node" {
				v = "(Node version)"
			}
			fmt.Printf("Token map %s is running at %s\n", v, url)
			if loadHub().On {
				fmt.Println("Hub mode is on (/token-map hub shows how to connect other computers).")
			}
		} else {
			fmt.Println("Token map is not running.")
		}
	case "stop":
		if stop() {
			fmt.Println("Token map stopped.")
		} else {
			fmt.Println("Token map was not running.")
		}
	case "start":
		ok := start()
		if !hook {
			if ok {
				fmt.Println("Token map is running at", url)
			} else {
				fmt.Println("Token map did not start. See", filepath.Join(dir, "watcher.log"))
			}
		}
	default:
		if !start() {
			fmt.Println("Token map did not start. See", filepath.Join(dir, "watcher.log"))
			return
		}
		if openCmd(url, runtime.GOOS == "darwin").Start() == nil {
			fmt.Printf("Token map is running at %s (opened in your browser).\n", url)
		} else {
			fmt.Printf("Token map is running at %s. Open that address in your browser.\n", url)
		}
	}
}
