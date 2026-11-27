// clash-proc-monitor polls the mihomo (Clash) /connections API, aggregates the
// traffic deltas per minute by process / host / rule / chain / IP, keeps the
// recent window in memory, persists minute buckets as JSONL, and serves a small
// built-in web dashboard.
package main

import (
	"embed"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed web/index.html
var webFS embed.FS

type metadata struct {
	Host          string   `json:"host"`
	DestinationIP string   `json:"destinationIP"`
	Process       string   `json:"process"`
	ProcessPath   string   `json:"processPath"`
	Rule          string   `json:"rule"`
	RulePayload   string   `json:"rulePayload"`
	Chains        []string `json:"chains"`
	Network       string   `json:"network"`
	Type          string   `json:"type"`
}

type conn struct {
	ID       string   `json:"id"`
	Upload   int64    `json:"upload"`
	Download int64    `json:"download"`
	Metadata metadata `json:"metadata"`
}

type connResp struct {
	Connections []conn `json:"connections"`
}

type key struct {
	Minute int64
	Proc   string
	Host   string
	Rule   string
	Chain  string
	IP     string
}

type stat struct {
	Up   int64
	Down int64
}

type aggregator struct {
	mu      sync.Mutex
	buckets map[key]*stat
	seen    map[string]*seenConn // per-connection last counters
	retain  time.Duration
}

type seenConn struct {
	up   int64
	down int64
}

func newAggregator(retain time.Duration) *aggregator {
	return &aggregator{
		buckets: make(map[key]*stat),
		seen:    make(map[string]*seenConn),
		retain:  retain,
	}
}

// ingest folds one /connections response into minute buckets.
func (a *aggregator) ingest(cs []conn) {
	now := time.Now().Unix() / 60 * 60 // minute aligned, unix seconds
	a.mu.Lock()
	defer a.mu.Unlock()

	alive := make(map[string]struct{}, len(cs))
	for _, c := range cs {
		alive[c.ID] = struct{}{}
		prev, ok := a.seen[c.ID]
		if !ok {
			prev = &seenConn{}
			a.seen[c.ID] = prev
		}
		dUp := c.Upload - prev.up
		dDown := c.Download - prev.down
		// counter reset or glitch: ignore negative deltas
		if dUp < 0 {
			dUp = 0
		}
		if dDown < 0 {
			dDown = 0
		}
		prev.up, prev.down = c.Upload, c.Download
		if dUp == 0 && dDown == 0 {
			continue
		}

		proc := c.Metadata.Process
		if proc == "" {
			proc = "unknown"
		}
		chain := ""
		if n := len(c.Metadata.Chains); n > 0 {
			chain = c.Metadata.Chains[n-1]
		}
		k := key{
			Minute: now,
			Proc:   proc,
			Host:   c.Metadata.Host,
			Rule:   c.Metadata.Rule,
			Chain:  chain,
			IP:     c.Metadata.DestinationIP,
		}
		s := a.buckets[k]
		if s == nil {
			s = &stat{}
			a.buckets[k] = s
		}
		s.Up += dUp
		s.Down += dDown
	}

	// drop state of finished connections
	for id := range a.seen {
		if _, ok := alive[id]; !ok {
			delete(a.seen, id)
		}
	}
}

type row struct {
	Minute int64  `json:"t"`
	Proc   string `json:"proc"`
	Host   string `json:"host"`
	Rule   string `json:"rule"`
	Chain  string `json:"chain"`
	IP     string `json:"ip"`
	Up     int64  `json:"up"`
	Down   int64  `json:"down"`
}

// snapshot returns a copy of buckets as rows (for flushing).
func (a *aggregator) snapshot() []row {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]row, 0, len(a.buckets))
	for k, v := range a.buckets {
		out = append(out, row{
			Minute: k.Minute, Proc: k.Proc, Host: k.Host,
			Rule: k.Rule, Chain: k.Chain, IP: k.IP,
			Up: v.Up, Down: v.Down,
		})
	}
	return out
}

func (a *aggregator) prune() {
	limit := time.Now().Add(-a.retain).Unix() / 60 * 60
	a.mu.Lock()
	defer a.mu.Unlock()
	for k := range a.buckets {
		if k.Minute < limit {
			delete(a.buckets, k)
		}
	}
}

type aggItem struct {
	Label    string `json:"label"`
	Upload   int64  `json:"upload"`
	Download int64  `json:"download"`
	Total    int64  `json:"total"`
	Minutes  int    `json:"minutes"`
}

// query aggregates buckets in [from,to] (unix seconds) by dimension.
func (a *aggregator) query(from, to int64, dim string) []aggItem {
	a.mu.Lock()
	defer a.mu.Unlock()

	acc := make(map[string]*aggItem)
	minutes := make(map[string]map[int64]struct{})
	for k, v := range a.buckets {
		if k.Minute < from || k.Minute > to {
			continue
		}
		var label string
		switch dim {
		case "proc":
			label = k.Proc
		case "host":
			label = k.Host
		case "rule":
			label = k.Rule
		case "chain":
			label = k.Chain
		case "ip":
			label = k.IP
		default:
			label = k.Host
		}
		if label == "" {
			label = "(empty)"
		}
		it := acc[label]
		if it == nil {
			it = &aggItem{Label: label}
			acc[label] = it
			minutes[label] = make(map[int64]struct{})
		}
		it.Upload += v.Up
		it.Download += v.Down
		minutes[label][k.Minute] = struct{}{}
	}

	out := make([]aggItem, 0, len(acc))
	for label, it := range acc {
		it.Total = it.Upload + it.Download
		it.Minutes = len(minutes[label])
		out = append(out, *it)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Total > out[j].Total })
	return out
}

func (a *aggregator) totals(from, to int64) (up, down int64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for k, v := range a.buckets {
		if k.Minute < from || k.Minute > to {
			continue
		}
		up += v.Up
		down += v.Down
	}
	return
}

// ---- persistence ----

type store struct {
	dir string
	mu  sync.Mutex
}

func (s *store) fileFor(t time.Time) string {
	return filepath.Join(s.dir, t.Format("2006-01-02")+".jsonl")
}

func (s *store) appendRows(rows []row) error {
	if len(rows) == 0 {
		return nil
	}
	byDay := make(map[string][]row)
	for _, r := range rows {
		day := time.Unix(r.Minute, 0).Format("2006-01-02")
		byDay[day] = append(byDay[day], r)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return err
	}
	for day, rs := range byDay {
		f, err := os.OpenFile(filepath.Join(s.dir, day+".jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		enc := json.NewEncoder(f)
		for _, r := range rs {
			if err := enc.Encode(r); err != nil {
				f.Close()
				return err
			}
		}
		f.Close()
	}
	return nil
}

// ---- HTTP client ----

type mihomo struct {
	base   string
	secret string
	hc     *http.Client
}

func (m *mihomo) connections() ([]conn, error) {
	req, err := http.NewRequest(http.MethodGet, m.base+"/connections", nil)
	if err != nil {
		return nil, err
	}
	if m.secret != "" {
		req.Header.Set("Authorization", "Bearer "+m.secret)
	}
	resp, err := m.hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
		return nil, fmt.Errorf("mihomo %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}
	var cr connResp
	if err := json.NewDecoder(resp.Body).Decode(&cr); err != nil {
		return nil, err
	}
	return cr.Connections, nil
}

// ---- main ----

func main() {
	listen := flag.String("listen", "127.0.0.1:18081", "dashboard listen address")
	api := flag.String("mihomo", "http://127.0.0.1:9097", "mihomo external controller base URL")
	secret := flag.String("secret", os.Getenv("MIHOMO_SECRET"), "mihomo API secret")
	interval := flag.Duration("interval", 3*time.Second, "poll interval")
	flush := flag.Duration("flush", time.Minute, "flush interval")
	retain := flag.Duration("retain", 48*time.Hour, "in-memory retention")
	dir := flag.String("data", "data", "data directory")
	flag.Parse()

	agg := newAggregator(*retain)
	st := &store{dir: *dir}
	mi := &mihomo{base: strings.TrimRight(*api, "/"), secret: *secret, hc: &http.Client{Timeout: 8 * time.Second}}

	go func() {
		errCount := 0
		for {
			cs, err := mi.connections()
			if err != nil {
				errCount++
				if errCount == 1 || errCount%20 == 0 {
					log.Printf("poll error (%d): %v", errCount, err)
				}
			} else {
				if errCount > 0 {
					log.Printf("poll recovered after %d errors", errCount)
					errCount = 0
				}
				agg.ingest(cs)
			}
			time.Sleep(*interval)
		}
	}()

	go func() {
		for {
			time.Sleep(*flush)
			rows := agg.snapshot()
			if err := st.appendRows(rows); err != nil {
				log.Printf("flush error: %v", err)
			}
			agg.prune()
		}
	}()

	index, _ := webFS.ReadFile("web/index.html")

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(index)
	})
	mux.HandleFunc("/api/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{
			"ok": true, "mihomo": mi.base, "time": time.Now().Format(time.RFC3339),
		})
	})
	mux.HandleFunc("/api/aggregate", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		now := time.Now()
		to := parseTS(q.Get("end"), now.Unix())
		from := parseTS(q.Get("start"), to-3600)
		if from > to {
			from, to = to, from
		}
		dim := q.Get("dimension")
		items := agg.query(from, to, dim)
		limit, _ := strconv.Atoi(q.Get("limit"))
		if limit > 0 && len(items) > limit {
			items = items[:limit]
		}
		up, down := agg.totals(from, to)
		writeJSON(w, map[string]any{
			"start": from, "end": to, "dimension": dim,
			"upload": up, "download": down, "total": up + down,
			"items": items,
		})
	})

	log.Printf("clash-proc-monitor listening on http://%s/ (mihomo=%s, poll=%s)", *listen, mi.base, *interval)
	if err := http.ListenAndServe(*listen, mux); err != nil {
		log.Fatal(err)
	}
}

func parseTS(s string, def int64) int64 {
	if s == "" {
		return def
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return def
	}
	if v > 1e12 { // milliseconds
		return v / 1000
	}
	return v
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	json.NewEncoder(w).Encode(v)
}
