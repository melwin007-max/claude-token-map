// Hub mode: receive token usage from Claude Code on other computers (and cloud sessions)
// through Claude Code's built-in OpenTelemetry export (OTLP over HTTP, JSON encoding).
//
// Off by default. When on, the watcher also listens on the network, but only POST /v1/logs
// (and /v1/metrics, /v1/traces, which are accepted and ignored) is reachable from other
// computers, and only with the shared secret. The dashboard itself stays on this computer.
// Only numbers and ids are kept: no prompts, replies, code or file contents.
package main

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type hubConf struct {
	On     bool   `json:"on"`
	Secret string `json:"secret"`
}

var hub hubConf

func hubFile() string { return filepath.Join(dir, "hub.json") }

// loadHub reads ~/.claude/token-map/hub.json; TOKEN_MAP_HUB and TOKEN_MAP_SECRET override it.
func loadHub() hubConf {
	var c hubConf
	if b, err := os.ReadFile(hubFile()); err == nil {
		json.Unmarshal(b, &c)
	}
	if v := os.Getenv("TOKEN_MAP_SECRET"); v != "" {
		c.Secret = v
	}
	switch strings.ToLower(os.Getenv("TOKEN_MAP_HUB")) {
	case "1", "on", "true":
		c.On = true
	case "0", "off", "false":
		c.On = false
	}
	if len(c.Secret) < 16 { // never run an open hub
		c.On = false
	}
	return c
}

func saveHub(c hubConf) error {
	os.MkdirAll(dir, 0o755)
	b, _ := json.MarshalIndent(c, "", "  ")
	return os.WriteFile(hubFile(), b, 0o600)
}

func newSecret() string {
	b := make([]byte, 18)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// bindAddr: loopback only, unless hub mode is on (or TOKEN_MAP_BIND says otherwise).
func bindAddr() string {
	if b := os.Getenv("TOKEN_MAP_BIND"); b != "" {
		return b
	}
	if hub.On {
		return "0.0.0.0"
	}
	return "127.0.0.1"
}

func isLoopback(r *http.Request) bool {
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		h = r.RemoteAddr
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// ---------- OTLP/JSON ----------

type otlpAny struct {
	S *string         `json:"stringValue"`
	I json.RawMessage `json:"intValue"` // a string in OTLP/JSON, but accept a number too
	D *float64        `json:"doubleValue"`
	B *bool           `json:"boolValue"`
}

func (v otlpAny) str() string {
	switch {
	case v.S != nil:
		return *v.S
	case len(v.I) > 0:
		return strings.Trim(string(v.I), `"`)
	case v.D != nil:
		return strconv.FormatFloat(*v.D, 'f', -1, 64)
	case v.B != nil:
		return strconv.FormatBool(*v.B)
	}
	return ""
}

func (v otlpAny) num() int64 {
	if v.D != nil {
		return int64(*v.D)
	}
	n, err := strconv.ParseFloat(v.str(), 64)
	if err != nil {
		return 0
	}
	return int64(n)
}

type otlpKV struct {
	Key   string  `json:"key"`
	Value otlpAny `json:"value"`
}

type otlpLogs struct {
	ResourceLogs []struct {
		Resource struct {
			Attributes []otlpKV `json:"attributes"`
		} `json:"resource"`
		ScopeLogs []struct {
			LogRecords []struct {
				Time       string   `json:"timeUnixNano"`
				Observed   string   `json:"observedTimeUnixNano"`
				Body       otlpAny  `json:"body"`
				Attributes []otlpKV `json:"attributes"`
			} `json:"logRecords"`
		} `json:"scopeLogs"`
	} `json:"resourceLogs"`
}

type attrs map[string]otlpAny

func (a attrs) s(k string) string { return a[k].str() }
func (a attrs) n(k string) int64  { return a[k].num() }

func nanoMs(ns string) int64 {
	n, err := strconv.ParseInt(strings.Trim(ns, `"`), 10, 64)
	if err != nil || n <= 0 {
		return 0
	}
	return n / 1e6
}

// ingestLogs turns Claude Code's api_request / subagent_completed events into remote sessions.
// It returns the ids of the sessions that changed.
func ingestLogs(body []byte) ([]string, error) {
	var doc otlpLogs
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, err
	}
	changed := map[string]bool{}
	mu.Lock()
	defer mu.Unlock()
	for _, rl := range doc.ResourceLogs {
		for _, sl := range rl.ScopeLogs {
			for _, lr := range sl.LogRecords {
				a := attrs{}
				for _, kv := range rl.Resource.Attributes {
					a[kv.Key] = kv.Value
				}
				for _, kv := range lr.Attributes {
					a[kv.Key] = kv.Value
				}
				name := strings.TrimPrefix(firstNonEmpty(a.s("event.name"), lr.Body.str()), "claude_code.")
				sid := a.s("session.id")
				if sid == "" {
					continue
				}
				ts := nanoMs(lr.Time)
				if ts == 0 {
					if t, err := time.Parse(time.RFC3339Nano, a.s("event.timestamp")); err == nil {
						ts = t.UnixMilli()
					} else if ts = nanoMs(lr.Observed); ts == 0 {
						ts = time.Now().UnixMilli()
					}
				}
				switch name {
				case "api_request":
					if onRemoteCall(sid, a, ts) {
						changed[sid] = true
					}
				case "subagent_completed":
					if s := sessions[sid]; s != nil && s.remote {
						if id := a.s("agent_id"); id != "" {
							s.agent(id).finished = true
							changed[sid] = true
						}
					}
				}
			}
		}
	}
	ids := make([]string, 0, len(changed))
	for k := range changed {
		ids = append(ids, k)
	}
	return ids, nil
}

// onRemoteCall records one model call reported by telemetry. Caller holds mu.
func onRemoteCall(sid string, a attrs, ts int64) bool {
	switch qs := a.s("query_source"); {
	case qs == "auxiliary", strings.HasPrefix(qs, "plugin_model"):
		return false // background calls (titles, classifiers…) aren't part of the conversation
	}
	s := sessions[sid]
	if s != nil && !s.remote {
		return false // this computer already reads the session's own file
	}
	if s == nil {
		s = newSession(sid, firstNonEmpty(a.s("vcs.repository.name"), firstNonEmpty(a.s("host.name"), "remote")))
		s.remote = true
		s.started = time.UnixMilli(ts).UTC().Format(time.RFC3339Nano)
		sessions[sid] = s
	}
	s.host = firstNonEmpty(a.s("host.name"), s.host)
	s.entry = firstNonEmpty(a.s("app.entrypoint"), s.entry)
	s.src = "remote"
	if a.s("ccr.session.id") != "" {
		s.src = "cloud"
	}
	if s.title == "" {
		s.title = map[bool]string{true: "Cloud session", false: "Session"}[s.src == "cloud"]
		if s.host != "" {
			s.title += " on " + s.host
		}
	}
	ctx := a.n("input_tokens") + a.n("cache_read_tokens") + a.n("cache_creation_tokens")
	u := use{ctx: ctx, out: a.n("output_tokens"), day: time.UnixMilli(ts).Local().Format("2006-01-02"), hour: ts / 3600000}
	aid := a.s("agent_id")
	key := firstNonEmpty(a.s("request_id"), a.s("client_request_id"))
	if key == "" {
		key = strconv.FormatInt(ts, 10) + "/" + aid + "/" + a.s("event.sequence")
	}
	if aid != "" {
		key = "sub:" + aid + ":" + key
	}
	prev, had := s.ids[key]
	if had {
		s.add(prev, -1)
	}
	s.ids[key] = u
	s.add(u, 1)
	if ts > s.last {
		s.last = ts
	}
	if aid != "" {
		s.subRuns[aid] = true
		g := s.agent(aid)
		g.parent = firstNonEmpty(a.s("parent_agent_id"), g.parent)
		g.typ = firstNonEmpty(a.s("agent.name"), g.typ)
		if m := a.s("model"); m != "" {
			g.model = m
		}
		if g.started == "" {
			g.started = time.UnixMilli(ts).UTC().Format(time.RFC3339Nano)
		}
		if !had {
			g.calls++
		}
		g.proc += u.ctx + u.out - (prev.ctx + prev.out)
		g.out += u.out - prev.out
		g.ctx = u.ctx + u.out
		if g.ctx > g.peak {
			g.peak = g.ctx
		}
		if ts > g.last {
			g.last = ts
		}
		return true
	}
	if m := a.s("model"); m != "" {
		s.model = m
	}
	total := u.ctx + u.out
	if !had {
		s.calls++
		s.spark = append(s.spark, total)
		if len(s.spark) > 120 {
			s.spark = s.spark[1:]
		}
	}
	s.ctx = total
	if total > s.peak {
		s.peak = total
	}
	return true
}

// ---------- HTTP ----------

var (
	failMu sync.Mutex
	fails  = map[string][]time.Time{}
)

// tooManyFails: more than 20 wrong secrets from one address in 10 minutes locks it out for a while.
func tooManyFails(ip string, add bool) bool {
	failMu.Lock()
	defer failMu.Unlock()
	cut := time.Now().Add(-10 * time.Minute)
	l := fails[ip][:0]
	for _, t := range fails[ip] {
		if t.After(cut) {
			l = append(l, t)
		}
	}
	if add {
		l = append(l, time.Now())
	}
	fails[ip] = l
	return len(l) > 20
}

func hubHandler(w http.ResponseWriter, r *http.Request) {
	if !hub.On {
		http.NotFound(w, r)
		return
	}
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	if tooManyFails(ip, false) {
		http.Error(w, "Too many wrong secrets; try again later", http.StatusTooManyRequests)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	got := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	if subtle.ConstantTimeCompare([]byte(got), []byte(hub.Secret)) != 1 {
		tooManyFails(ip, true)
		http.Error(w, "Wrong or missing secret", http.StatusUnauthorized)
		return
	}
	if ct := r.Header.Get("Content-Type"); strings.Contains(ct, "protobuf") {
		http.Error(w, "The token map hub accepts OTLP JSON only: set OTEL_EXPORTER_OTLP_LOGS_PROTOCOL=http/json", http.StatusUnsupportedMediaType)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 8<<20))
	if err != nil {
		http.Error(w, "Too large", http.StatusRequestEntityTooLarge)
		return
	}
	if r.URL.Path == "/v1/logs" {
		ids, err := ingestLogs(body)
		if err != nil {
			http.Error(w, "Not OTLP JSON", http.StatusBadRequest)
			return
		}
		if len(ids) > 0 {
			b, _ := json.Marshal(map[string]any{"changed": ids})
			broadcast(b)
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write([]byte("{}"))
}

// ---------- commands ----------

func lanIPs() []string {
	var out []string
	as, _ := net.InterfaceAddrs()
	for _, a := range as {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && !n.IP.IsLoopback() && !n.IP.IsLinkLocalUnicast() {
			out = append(out, n.IP.String())
		}
	}
	return out
}

func hubCmd(arg string) {
	c := loadHub()
	switch arg {
	case "on":
		if len(c.Secret) < 16 {
			c.Secret = newSecret()
		}
		c.On = true
		if err := saveHub(c); err != nil {
			fmt.Println("Could not save the hub setting:", err)
			return
		}
	case "off":
		c.On = false
		if err := saveHub(c); err != nil {
			fmt.Println("Could not save the hub setting:", err)
			return
		}
	}
	if arg == "on" || arg == "off" { // restart so the new setting (and network binding) takes effect
		stop()
		hub = c
		if !start() {
			fmt.Println("Token map did not start. See", filepath.Join(dir, "watcher.log"))
			return
		}
	}
	if !c.On {
		fmt.Println("Hub mode is off: the token map only listens on this computer.")
		fmt.Println("Turn it on with /token-map hub on to collect usage from other computers.")
		return
	}
	ips := lanIPs()
	addr := "http://<this-computer's-address>:" + strconv.Itoa(port)
	if len(ips) > 0 {
		addr = "http://" + ips[0] + ":" + strconv.Itoa(port)
	}
	fmt.Println("Hub mode is on. This computer now accepts token usage from other computers on port", port, "(the dashboard itself stays private to this computer).")
	if len(ips) > 1 {
		fmt.Println("This computer's addresses:", strings.Join(ips, ", "))
	}
	fmt.Println("On each other computer, run this in Claude Code, then restart Claude Code there:")
	fmt.Printf("  /token-map connect %s %s\n", addr, c.Secret)
	fmt.Println("Keep the secret private. Your firewall may ask to allow the token map; allow it on private networks only.")
	fmt.Println("For cloud sessions, the hub needs a public https address (for example through a tunnel); see the README.")
}

// connect / disconnect: point this computer's Claude Code telemetry at a hub, through the env block
// of ~/.claude/settings.json. Only the logs signal is used, so metrics or other exporters are untouched.
type connRec struct {
	Set   map[string]string `json:"set"`
	Added string            `json:"addedResourceAttr"`
}

func connFile() string     { return filepath.Join(dir, "connect.json") }
func settingsFile() string { return filepath.Join(cfgDir, "settings.json") }

func readSettings() (map[string]any, error) {
	m := map[string]any{}
	b, err := os.ReadFile(settingsFile())
	if os.IsNotExist(err) {
		return m, nil
	}
	if err != nil {
		return nil, err
	}
	if len(strings.TrimSpace(string(b))) == 0 {
		return m, nil
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("%s is not valid JSON (%v); not changing it", settingsFile(), err)
	}
	return m, nil
}

func writeSettings(m map[string]any) error {
	if b, err := os.ReadFile(settingsFile()); err == nil {
		bak := settingsFile() + ".token-map.bak"
		if _, err := os.Stat(bak); os.IsNotExist(err) {
			os.WriteFile(bak, b, 0o600)
		}
	}
	b, _ := json.MarshalIndent(m, "", "  ")
	os.MkdirAll(cfgDir, 0o755)
	return os.WriteFile(settingsFile(), append(b, '\n'), 0o600)
}

func envBlock(m map[string]any) map[string]any {
	e, _ := m["env"].(map[string]any)
	if e == nil {
		e = map[string]any{}
		m["env"] = e
	}
	return e
}

func connectCmd(hubURL, secret string) {
	hubURL = strings.TrimRight(strings.TrimSpace(hubURL), "/")
	if !(strings.HasPrefix(hubURL, "http://") || strings.HasPrefix(hubURL, "https://")) || len(secret) < 16 {
		fmt.Println("Usage: /token-map connect <hub address, e.g. http://192.168.1.20:4321> <secret>")
		fmt.Println("The hub computer prints both when you run /token-map hub on there.")
		return
	}
	m, err := readSettings()
	if err != nil {
		fmt.Println("Could not connect:", err)
		return
	}
	var old connRec
	if b, err := os.ReadFile(connFile()); err == nil {
		json.Unmarshal(b, &old)
	}
	env := envBlock(m)
	// don't take over telemetry someone else set up
	for _, k := range []string{"OTEL_LOGS_EXPORTER", "OTEL_EXPORTER_OTLP_ENDPOINT", "OTEL_EXPORTER_OTLP_LOGS_ENDPOINT"} {
		v, ok := env[k].(string)
		if (ok && v != old.Set[k]) || (!ok && os.Getenv(k) != "") {
			fmt.Printf("Not connecting: Claude Code telemetry is already set up on this computer (%s). The token map won't change it.\n", k)
			return
		}
	}
	host, _ := os.Hostname()
	host = strings.NewReplacer(",", "-", "=", "-", " ", "-").Replace(host)
	set := map[string]string{
		"CLAUDE_CODE_ENABLE_TELEMETRY":     "1",
		"OTEL_LOGS_EXPORTER":               "otlp",
		"OTEL_EXPORTER_OTLP_LOGS_PROTOCOL": "http/json",
		"OTEL_EXPORTER_OTLP_LOGS_ENDPOINT": hubURL + "/v1/logs",
		"OTEL_EXPORTER_OTLP_LOGS_HEADERS":  "Authorization=Bearer " + secret,
		"OTEL_LOG_USER_PROMPTS":            "0",
		"OTEL_LOG_ASSISTANT_RESPONSES":     "0",
	}
	if v, ok := env["OTEL_METRICS_EXPORTER"]; (!ok && os.Getenv("OTEL_METRICS_EXPORTER") == "") || (ok && v == old.Set["OTEL_METRICS_EXPORTER"]) {
		set["OTEL_METRICS_EXPORTER"] = "none"
	}
	for k, v := range set {
		env[k] = v
	}
	rec := connRec{Set: set}
	if host != "" {
		ra, _ := env["OTEL_RESOURCE_ATTRIBUTES"].(string)
		if old.Added != "" {
			ra = strings.TrimSuffix(strings.TrimSuffix(ra, old.Added), ",")
		}
		if !strings.Contains(ra, "host.name=") {
			rec.Added = "host.name=" + host
			if ra != "" {
				ra += ","
			}
			env["OTEL_RESOURCE_ATTRIBUTES"] = ra + rec.Added
		}
	}
	if err := writeSettings(m); err != nil {
		fmt.Println("Could not write", settingsFile()+":", err)
		return
	}
	os.MkdirAll(dir, 0o755)
	b, _ := json.MarshalIndent(rec, "", "  ")
	os.WriteFile(connFile(), b, 0o600)
	fmt.Printf("Connected. New Claude Code sessions on this computer will send their token usage to %s (numbers only: no prompts, replies or code).\n", hubURL)
	fmt.Println("Restart Claude Code for it to start. Undo with /token-map disconnect.")
	if strings.HasPrefix(hubURL, "http://") {
		if h, _, err := net.SplitHostPort(strings.TrimPrefix(hubURL, "http://")); err == nil {
			if ip := net.ParseIP(h); ip == nil || !(ip.IsPrivate() || ip.IsLoopback()) {
				fmt.Println("Note: this address isn't on your private network and uses http, so the secret travels unencrypted. Use an https address for anything outside your own network.")
			}
		}
	}
}

func disconnectCmd() {
	var rec connRec
	b, err := os.ReadFile(connFile())
	if err != nil || json.Unmarshal(b, &rec) != nil {
		fmt.Println("This computer isn't connected to a token map hub.")
		return
	}
	m, err := readSettings()
	if err != nil {
		fmt.Println("Could not disconnect:", err)
		return
	}
	env := envBlock(m)
	for k, v := range rec.Set {
		if cur, ok := env[k].(string); ok && cur == v {
			delete(env, k)
		}
	}
	if rec.Added != "" {
		if ra, ok := env["OTEL_RESOURCE_ATTRIBUTES"].(string); ok {
			ra = strings.TrimSuffix(strings.TrimSuffix(ra, rec.Added), ",")
			if ra == "" {
				delete(env, "OTEL_RESOURCE_ATTRIBUTES")
			} else {
				env["OTEL_RESOURCE_ATTRIBUTES"] = ra
			}
		}
	}
	if len(env) == 0 {
		delete(m, "env")
	}
	if err := writeSettings(m); err != nil {
		fmt.Println("Could not write", settingsFile()+":", err)
		return
	}
	os.Remove(connFile())
	fmt.Println("Disconnected. New Claude Code sessions on this computer no longer send usage to the hub. Restart Claude Code for it to take effect.")
}
