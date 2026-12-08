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
	port  = envInt("TOKEN_MAP_PORT", envInt("PORT", 4321))
	hours = envInt("HOURS", 24)
	home  = mustHome()
	base  = filepath.Join(firstNonEmpty(os.Getenv("CLAUDE_CONFIG_DIR"), filepath.Join(home, ".claude")), "projects")
	dir   = filepath.Join(home, ".claude", "token-map")
	url   = fmt.Sprintf("http://localhost:%d", port)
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
}
type session struct {
	id, project, file, cwd, branch, title, model, started string
	calls, ctx, peak, last                                int64
	compacts                                              int
	ids                                                   map[string]use
	byDay                                                 map[string]*dayTot
	spark                                                 []int64
	subRuns                                               map[string]bool
}
type fileState struct {
	off     int64
	rem     []byte
	sid     string
	project string
	sub     bool
	subName string
}

type line struct {
	Type        string `json:"type"`
	Subtype     string `json:"subtype"`
	Cwd         string `json:"cwd"`
	GitBranch   string `json:"gitBranch"`
	Timestamp   string `json:"timestamp"`
	IsSidechain bool   `json:"isSidechain"`
	IsMeta      bool   `json:"isMeta"`
	UUID        string `json:"uuid"`
	AgentID     string `json:"agentId"`
	Message     *struct {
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
	return &session{id: sid, project: project, ids: map[string]use{}, byDay: map[string]*dayTot{}, subRuns: map[string]bool{}}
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
		if o.Type == "system" && o.Subtype == "compact_boundary" {
			s.compacts++
		}
	}
	m := o.Message
	if m == nil {
		return
	}
	if o.Type == "user" && s.title == "" && !subFile && !o.IsSidechain && !o.IsMeta {
		if t := firstText(m.Content); t != "" && !strings.HasPrefix(strings.TrimSpace(t), "<") {
			s.title = clip(t, 70)
		}
	}
	if o.Type != "assistant" || m.Usage == nil {
		return
	}
	u := use{ctx: m.Usage.In + m.Usage.CC + m.Usage.CR, out: m.Usage.Out, day: localDay(o.Timestamp)}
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

func classify(p string) (sid, project string, sub bool, subName string, ok bool) {
	rel, err := filepath.Rel(base, p)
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
	var list []string
	walk(base, 0, &list)
	cutoff := time.Now().Add(-time.Duration(hours) * time.Hour)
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
			sid, project, sub, subName, ok := classify(p)
			if !ok {
				continue
			}
			f = &fileState{sid: sid, project: project, sub: sub, subName: subName}
			files[p] = f
			if sessions[sid] == nil {
				sessions[sid] = newSession(sid, project)
			}
		}
		s := sessions[f.sid]
		if !f.sub {
			s.file = p
		}
		if ms := st.ModTime().UnixMilli(); ms > s.last {
			s.last = ms
		}
		if readNew(p, f, st.Size()) {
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
	Today     dayTot  `json:"today"`
	Spark     []int64 `json:"spark"`
}

func summary() map[string]any {
	today := localDay("")
	var tot dayTot
	out := []card{}
	mu.Lock()
	for _, s := range sessions {
		if s.file == "" {
			continue
		}
		var d dayTot
		if x := s.byDay[today]; x != nil {
			d = *x
		}
		tot.Proc += d.Proc
		tot.Out += d.Out
		out = append(out, card{s.id, s.project, s.cwd, s.branch, s.title, s.model, s.calls, s.ctx, s.peak, s.compacts,
			s.last, s.started, len(s.subRuns), d, append([]int64{}, s.spark...)})
	}
	mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Last > out[j].Last })
	return map[string]any{"now": time.Now().UnixMilli(), "base": base, "hours": hours, "version": version, "today": tot, "sessions": out}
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
		json.NewEncoder(w).Encode(summary())
	case strings.HasPrefix(p, "/api/session/"):
		mu.Lock()
		s := sessions[strings.TrimPrefix(p, "/api/session/")]
		file := ""
		if s != nil {
			file = s.file
		}
		mu.Unlock()
		if file == "" {
			http.Error(w, "Unknown session", http.StatusNotFound)
			return
		}
		from, _ := strconv.ParseInt(r.URL.Query().Get("from"), 10, 64)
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
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "watcher.pid"), []byte(strconv.Itoa(os.Getpid())), 0o644)
	scan()
	go func() {
		for range time.Tick(scanEvery) {
			scan()
		}
	}()
	fmt.Printf("Token map %s: watching %s (sessions from the last %dh)\nOpen %s  ·  Ctrl+C to stop\n", version, base, hours, url)
	if err := http.ListenAndServe(fmt.Sprintf("127.0.0.1:%d", port), http.HandlerFunc(handler)); err != nil {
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

func stop() bool {
	b, err := os.ReadFile(filepath.Join(dir, "watcher.pid"))
	if err != nil {
		return false
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	os.Remove(filepath.Join(dir, "watcher.pid"))
	if pid <= 0 {
		return false
	}
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	return p.Kill() == nil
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
	for _, a := range os.Args[1:] {
		switch a = strings.ToLower(a); a {
		case "--hook":
			hook = true
		case "open", "start", "stop", "status", "serve", "version", "--version":
			cmd = a
		}
	}
	if hook && cmd == "open" {
		cmd = "start"
	}
	switch cmd {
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
