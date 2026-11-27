// clash-proc-monitor polls the mihomo (Clash) /connections API, aggregates the
// traffic deltas per minute by process / host / rule / chain / IP, keeps the
// recent window in memory, persists minute buckets as JSONL, and serves a small
// built-in web dashboard.
package main

import (
	"embed"
	"encoding/csv"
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
	Network       string   `json:"network"`
	Type          string   `json:"type"`
}

type conn struct {
	ID       string   `json:"id"`
	Upload   int64    `json:"upload"`
	Download int64    `json:"download"`
	// Chains is the outbound chain: ["DIRECT"] for direct connections,
	// ["<节点名>", "<策略组>"] when it goes through the proxy.
	Chains   []string `json:"chains"`
	Rule     string   `json:"rule"`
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

// row is one minute-level bucket, also the JSONL record shape.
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

type seenConn struct {
	up   int64
	down int64
}

type aggregator struct {
	mu      sync.Mutex
	buckets map[key]*stat
	seen    map[string]*seenConn
	retain  time.Duration
}

func newAggregator(retain time.Duration) *aggregator {
	return &aggregator{
		buckets: make(map[key]*stat),
		seen:    make(map[string]*seenConn),
		retain:  retain,
	}
}

// cutoff returns the oldest minute still held in memory.
func (a *aggregator) cutoff() int64 {
	return time.Now().Add(-a.retain).Unix() / 60 * 60
}

// ingest folds one /connections response into minute buckets.
func (a *aggregator) ingest(cs []conn) {
	now := time.Now().Unix() / 60 * 60
	a.mu.Lock()
	defer a.mu.Unlock()

	alive := make(map[string]struct{}, len(cs))
	for _, c := range cs {
		alive[c.ID] = struct{}{}
		prev := a.seen[c.ID]
		if prev == nil {
			prev = &seenConn{}
			a.seen[c.ID] = prev
		}
		dUp := c.Upload - prev.up
		dDown := c.Download - prev.down
		if dUp < 0 {
			dUp = 0 // counter reset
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
		// chains[0] is the real outbound: "DIRECT" or a node name.
		chain := ""
		if len(c.Chains) > 0 {
			chain = c.Chains[0]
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

	for id := range a.seen {
		if _, ok := alive[id]; !ok {
			delete(a.seen, id)
		}
	}
}

// rowsInRange returns memory buckets inside [from,to] (unix seconds, minute aligned).
func (a *aggregator) rowsInRange(from, to int64) []row {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]row, 0, len(a.buckets))
	for k, v := range a.buckets {
		if k.Minute < from || k.Minute > to {
			continue
		}
		out = append(out, row{
			Minute: k.Minute, Proc: k.Proc, Host: k.Host,
			Rule: k.Rule, Chain: k.Chain, IP: k.IP,
			Up: v.Up, Down: v.Down,
		})
	}
	return out
}

func (a *aggregator) prune() {
	limit := a.cutoff()
	a.mu.Lock()
	defer a.mu.Unlock()
	for k := range a.buckets {
		if k.Minute < limit {
			delete(a.buckets, k)
		}
	}
}

// ---- persistence ----

type store struct {
	dir string
	mu  sync.Mutex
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

// rowsInRange reads historical rows from JSONL files covering [from,to].
func (s *store) rowsInRange(from, to int64, limit int) ([]row, bool) {
	if to < from {
		return nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	var out []row
	truncated := false
	day := time.Unix(from, 0).Truncate(24 * time.Hour)
	for {
		if day.Unix() > to {
			break
		}
		path := filepath.Join(s.dir, day.Format("2006-01-02")+".jsonl")
		if f, err := os.Open(path); err == nil {
			dec := json.NewDecoder(f)
			for {
				var r row
				if err := dec.Decode(&r); err != nil {
					break
				}
				if r.Minute < from || r.Minute > to {
					continue
				}
				out = append(out, r)
				if limit > 0 && len(out) >= limit {
					truncated = true
					break
				}
			}
			f.Close()
		}
		if truncated {
			break
		}
		day = day.Add(24 * time.Hour)
	}
	return out, truncated
}

// ---- aggregation over rows ----

type aggItem struct {
	Label    string `json:"label"`
	Upload   int64  `json:"upload"`
	Download int64  `json:"download"`
	Total    int64  `json:"total"`
	Minutes  int    `json:"minutes"`
}

func labelOf(r row, dim string) string {
	var v string
	switch dim {
	case "proc":
		v = r.Proc
	case "host":
		v = r.Host
	case "rule":
		v = r.Rule
	case "chain":
		v = r.Chain
	case "ip":
		v = r.IP
	default:
		v = r.Host
	}
	if v == "" {
		v = "(empty)"
	}
	return v
}

// aggregate groups rows by dim, optionally keeping only rows whose filterDim equals filterVal.
func aggregate(rows []row, dim, filterDim, filterVal string) []aggItem {
	acc := make(map[string]*aggItem)
	minutes := make(map[string]map[int64]struct{})
	for _, r := range rows {
		if filterDim != "" && labelOf(r, filterDim) != filterVal {
			continue
		}
		label := labelOf(r, dim)
		it := acc[label]
		if it == nil {
			it = &aggItem{Label: label}
			acc[label] = it
			minutes[label] = make(map[int64]struct{})
		}
		it.Upload += r.Up
		it.Download += r.Down
		minutes[label][r.Minute] = struct{}{}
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

// dropDirect removes connections whose outbound chain is DIRECT, i.e. traffic
// that never touched the subscription.
func dropDirect(rows []row) []row {
	out := make([]row, 0, len(rows))
	for _, r := range rows {
		if strings.EqualFold(r.Chain, "DIRECT") {
			continue
		}
		out = append(out, r)
	}
	return out
}

func isTrue(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

func sumRows(rows []row) (up, down int64) {
	for _, r := range rows {
		up += r.Up
		down += r.Down
	}
	return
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
			rows := agg.rowsInRange(agg.cutoff(), time.Now().Unix())
			if err := st.appendRows(rows); err != nil {
				log.Printf("flush error: %v", err)
			}
			agg.prune()
		}
	}()

	// collect merges memory (recent) with JSONL (older than the memory window).
	collect := func(from, to int64) ([]row, bool) {
		cut := agg.cutoff()
		var rows []row
		truncated := false
		if from < cut {
			histTo := cut - 1
			if to < histTo {
				histTo = to
			}
			h, tr := st.rowsInRange(from, histTo, 2_000_000)
			rows = append(rows, h...)
			truncated = truncated || tr
		}
		memFrom := from
		if memFrom < cut {
			memFrom = cut
		}
		if to >= memFrom {
			rows = append(rows, agg.rowsInRange(memFrom, to)...)
		}
		return rows, truncated
	}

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
			"memory_cutoff": agg.cutoff(),
		})
	})

	// /api/aggregate?start&end&dimension&limit
	mux.HandleFunc("/api/aggregate", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		from, to := parseRange(q)
		dim := dimOrDefault(q.Get("dimension"))
		rows, truncated := collect(from, to)
		exclude := isTrue(q.Get("exclude_direct"))
		if exclude {
			rows = dropDirect(rows)
		}
		items := aggregate(rows, dim, "", "")
		items = applyLimit(items, q.Get("limit"))
		up, down := sumRows(rows)
		writeJSON(w, map[string]any{
			"start": from, "end": to, "dimension": dim, "exclude_direct": exclude,
			"upload": up, "download": down, "total": up + down,
			"truncated": truncated, "items": items,
		})
	})

	// /api/drill?start&end&primary&value&secondary&limit
	mux.HandleFunc("/api/drill", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		from, to := parseRange(q)
		primary := q.Get("primary")
		value := q.Get("value")
		secondary := dimOrDefault(q.Get("secondary"))
		if primary == "" || value == "" {
			http.Error(w, `{"error":"primary and value are required"}`, http.StatusBadRequest)
			return
		}
		rows, truncated := collect(from, to)
		exclude := isTrue(q.Get("exclude_direct"))
		filtered := make([]row, 0, len(rows))
		for _, x := range rows {
			if exclude && strings.EqualFold(x.Chain, "DIRECT") {
				continue
			}
			if labelOf(x, primary) == value {
				filtered = append(filtered, x)
			}
		}
		items := aggregate(filtered, secondary, "", "")
		items = applyLimit(items, q.Get("limit"))
		up, down := sumRows(filtered)
		writeJSON(w, map[string]any{
			"start": from, "end": to, "primary": primary, "value": value,
			"secondary": secondary, "exclude_direct": exclude,
			"upload": up, "download": down, "total": up + down,
			"truncated": truncated, "items": items,
		})
	})

	// /api/export?start&end&dimension&primary&value  -> CSV
	mux.HandleFunc("/api/export", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		from, to := parseRange(q)
		dim := dimOrDefault(q.Get("dimension"))
		primary := q.Get("primary")
		value := q.Get("value")
		rows, _ := collect(from, to)
		if isTrue(q.Get("exclude_direct")) {
			rows = dropDirect(rows)
		}
		items := aggregate(rows, dim, primary, value)

		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="traffic-%s-%s.csv"`,
			dim, time.Now().Format("20060102-1504")))
		w.Write([]byte{0xEF, 0xBB, 0xBF}) // BOM so Excel reads UTF-8
		cw := csv.NewWriter(w)
		cw.Write([]string{"label", "upload_bytes", "download_bytes", "total_bytes", "minutes"})
		for _, it := range items {
			cw.Write([]string{it.Label, strconv.FormatInt(it.Upload, 10), strconv.FormatInt(it.Download, 10),
				strconv.FormatInt(it.Total, 10), strconv.Itoa(it.Minutes)})
		}
		cw.Flush()
	})

	log.Printf("clash-proc-monitor listening on http://%s/ (mihomo=%s, poll=%s, retain=%s)",
		*listen, mi.base, *interval, *retain)
	if err := http.ListenAndServe(*listen, mux); err != nil {
		log.Fatal(err)
	}
}

func parseRange(q map[string][]string) (from, to int64) {
	now := time.Now().Unix()
	get := func(k string) string {
		if v, ok := q[k]; ok && len(v) > 0 {
			return v[0]
		}
		return ""
	}
	to = parseTS(get("end"), now)
	from = parseTS(get("start"), to-3600)
	if from > to {
		from, to = to, from
	}
	return
}

func dimOrDefault(d string) string {
	switch d {
	case "proc", "host", "rule", "chain", "ip":
		return d
	}
	return "host"
}

func applyLimit(items []aggItem, s string) []aggItem {
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 || len(items) <= n {
		return items
	}
	return items[:n]
}

func parseTS(s string, def int64) int64 {
	if s == "" {
		return def
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return def
	}
	if v > 1e12 {
		return v / 1000
	}
	return v
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	json.NewEncoder(w).Encode(v)
}
