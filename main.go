// clash-proc-monitor polls the mihomo (Clash) /connections API, aggregates the
// traffic deltas per minute by device / subscription / process / host / rule /
// chain / IP, and serves a small built-in web dashboard.
//
// Storage is either local JSONL files (default) or a MySQL database, which lets
// several machines report into one place.
package main

import (
	"bufio"
	"database/sql"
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
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "github.com/go-sql-driver/mysql"
	_ "time/tzdata"
)

//go:embed web/index.html web/favicon.ico
var webFS embed.FS

type metadata struct {
	Host          string `json:"host"`
	DestinationIP string `json:"destinationIP"`
	Process       string `json:"process"`
	ProcessPath   string `json:"processPath"`
	Rule          string `json:"rule"`
	RulePayload   string `json:"rulePayload"`
	Network       string `json:"network"`
	Type          string `json:"type"`
}

type conn struct {
	ID       string `json:"id"`
	Upload   int64  `json:"upload"`
	Download int64  `json:"download"`
	// Chains is the outbound chain: ["DIRECT"] for direct connections,
	// ["<node>", "<group>"] when it goes through the proxy.
	Chains   []string `json:"chains"`
	Metadata metadata `json:"metadata"`
}

type connResp struct {
	Connections []conn `json:"connections"`
}

type key struct {
	Minute int64
	Device string
	Sub    string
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
	Device string `json:"device"`
	Sub    string `json:"sub"`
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
	dirty   map[key]struct{}
	retain  time.Duration
	primed  bool // 第一轮只登记基线，避免把启动前连接的累计值算成增量
}

func newAggregator(retain time.Duration) *aggregator {
	return &aggregator{
		buckets: make(map[key]*stat),
		seen:    make(map[string]*seenConn),
		dirty:   make(map[key]struct{}),
		retain:  retain,
	}
}

func (a *aggregator) cutoff() int64 {
	return time.Now().Add(-a.retain).Unix() / 60 * 60
}

// ingest folds one /connections response into minute buckets.
func (a *aggregator) ingest(cs []conn, device, sub string) {
	now := time.Now().Unix() / 60 * 60
	a.mu.Lock()
	defer a.mu.Unlock()

	if !a.primed {
		// 启动前就存在的连接只登记基线，不把它们的累计值当成一轮增量。
		// 否则每次重启都会把长连接的整段历史重新计一遍（会把总量顶高好几倍）。
		for _, c := range cs {
			a.seen[c.ID] = &seenConn{up: c.Upload, down: c.Download}
		}
		a.primed = true
		return
	}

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
		chain := ""
		if len(c.Chains) > 0 {
			chain = c.Chains[0]
		}
		k := key{
			Minute: now,
			Device: device,
			Sub:    sub,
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
		a.dirty[k] = struct{}{}
	}

	for id := range a.seen {
		if _, ok := alive[id]; !ok {
			delete(a.seen, id)
		}
	}
}

// takeDirty returns the buckets changed since the last flush and clears the flags.
func (a *aggregator) takeDirty() []row {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]row, 0, len(a.dirty))
	for k := range a.dirty {
		v := a.buckets[k]
		if v == nil {
			continue
		}
		out = append(out, row{
			Minute: k.Minute, Device: k.Device, Sub: k.Sub, Proc: k.Proc,
			Host: k.Host, Rule: k.Rule, Chain: k.Chain, IP: k.IP,
			Up: v.Up, Down: v.Down,
		})
	}
	for k := range a.dirty {
		delete(a.dirty, k)
	}
	return out
}

func (a *aggregator) rowsInRange(from, to int64) []row {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]row, 0, len(a.buckets))
	for k, v := range a.buckets {
		if k.Minute < from || k.Minute > to {
			continue
		}
		out = append(out, row{
			Minute: k.Minute, Device: k.Device, Sub: k.Sub, Proc: k.Proc,
			Host: k.Host, Rule: k.Rule, Chain: k.Chain, IP: k.IP,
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
			delete(a.dirty, k)
		}
	}
}

// ---- JSONL store ----

type jsonlStore struct {
	dir string
	mu  sync.Mutex
}

func (s *jsonlStore) write(rows []row) error {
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

// read returns historical rows in [from,to]. Later duplicates win, so repeated
// flushes of the same bucket do not double count.
func (s *jsonlStore) read(from, to int64, limit int) ([]row, bool) {
	if to < from {
		return nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	seen := make(map[key]row)
	truncated := false
	day := time.Unix(from, 0).Truncate(24 * time.Hour)
	for day.Unix() <= to && !truncated {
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
				seen[key{Minute: r.Minute, Device: r.Device, Sub: r.Sub, Proc: r.Proc,
					Host: r.Host, Rule: r.Rule, Chain: r.Chain, IP: r.IP}] = r
				if limit > 0 && len(seen) >= limit {
					truncated = true
					break
				}
			}
			f.Close()
		}
		day = day.Add(24 * time.Hour)
	}
	out := make([]row, 0, len(seen))
	for _, r := range seen {
		out = append(out, r)
	}
	return out, truncated
}

// ---- MySQL store ----

type mysqlStore struct {
	db        *sql.DB
	pruneDays int // 已卷入汇总的分钟行保留天数；0 表示不清理
}

const (
	// 两级汇总：粒度与 CHART_STEP 对齐，且保留全部维度（含 rule / ip / chain），
	// 所有过滤、倍率、关联列和分段曲线与分钟表口径完全一致。
	rollup10BucketSec = 600
	rollup60BucketSec = 3600
	// 近 2h10m 留在分钟表（1h 视图 step=60s 需要分钟粒度，多留一个桶做时钟缓冲）；
	// 2h10m..48h 用 10m 桶（today=600s / 24h=1800s）；更早用 60m 桶。
	// 7800 / 172800 都是各自桶长的整数倍，不会切碎桶。
	rollup10HotSec = 7800
	rollup60HotSec = 48 * 3600
	rollupEvery    = 2 * time.Minute
)

func rollupCutoff10(now time.Time) int64 {
	return now.Unix()/rollup10BucketSec*rollup10BucketSec - rollup10HotSec
}

func rollupCutoff60(now time.Time) int64 {
	return now.Unix()/rollup60BucketSec*rollup60BucketSec - rollup60HotSec
}

func openMySQL(dsn string) (*mysqlStore, error) {
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	db.SetConnMaxLifetime(5 * time.Minute)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	return &mysqlStore{db: db}, nil
}

func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

func (m *mysqlStore) write(rows []row) error {
	const chunk = 200
	for i := 0; i < len(rows); i += chunk {
		end := i + chunk
		if end > len(rows) {
			end = len(rows)
		}
		var sb strings.Builder
		sb.WriteString("INSERT INTO traffic_minute (ts,device,sub,proc,host,rule,chain,ip,up,down) VALUES ")
		args := make([]any, 0, (end-i)*10)
		for j := i; j < end; j++ {
			if j > i {
				sb.WriteString(",")
			}
			sb.WriteString("(?,?,?,?,?,?,?,?,?,?)")
			r := rows[j]
			args = append(args,
				r.Minute, cut(r.Device, 64), cut(r.Sub, 128), cut(r.Proc, 128),
				cut(r.Host, 255), cut(r.Rule, 128), cut(r.Chain, 128), cut(r.IP, 64),
				r.Up, r.Down)
		}
		sb.WriteString(" ON DUPLICATE KEY UPDATE up=VALUES(up), down=VALUES(down)")
		if _, err := m.db.Exec(sb.String(), args...); err != nil {
			return err
		}
	}
	return nil
}

// rollup folds closed buckets into 10m and then 60m rows. Source tables are
// never deleted, so this stays idempotent and recoverable; each incremental
// range starts one bucket before MAX(ts) to catch late flushes.
func (m *mysqlStore) rollup(now time.Time) error {
	cut10, cut60 := rollupCutoff10(now), rollupCutoff60(now)
	var max10, max60 sql.NullInt64
	if err := m.db.QueryRow(`SELECT COALESCE(MAX(ts), 0) FROM traffic_10m`).Scan(&max10); err != nil {
		return err
	}
	if err := m.db.QueryRow(`SELECT COALESCE(MAX(ts), 0) FROM traffic_60m`).Scan(&max60); err != nil {
		return err
	}
	from10, from60 := int64(0), int64(0)
	if max10.Int64 > 0 {
		from10 = max10.Int64 - rollup10BucketSec
	}
	if max60.Int64 > 0 {
		from60 = max60.Int64 - rollup60BucketSec
	}
	if _, err := m.db.Exec(`INSERT INTO traffic_10m (ts,device,sub,proc,host,rule,chain,ip,up,down,minutes)
		SELECT FLOOR(ts/600)*600, device, sub, proc, host, rule, chain, ip,
		       SUM(up), SUM(down), COUNT(DISTINCT ts)
		FROM traffic_minute WHERE ts >= ? AND ts < ?
		GROUP BY FLOOR(ts/600)*600, device, sub, proc, host, rule, chain, ip
		ON DUPLICATE KEY UPDATE up=VALUES(up), down=VALUES(down), minutes=VALUES(minutes)`, from10, cut10); err != nil {
		return err
	}
	if _, err := m.db.Exec(`INSERT INTO traffic_60m (ts,device,sub,proc,host,rule,chain,ip,up,down,minutes)
		SELECT FLOOR(ts/3600)*3600, device, sub, proc, host, rule, chain, ip,
		       SUM(up), SUM(down), SUM(minutes)
		FROM traffic_10m WHERE ts >= ? AND ts < ?
		GROUP BY FLOOR(ts/3600)*3600, device, sub, proc, host, rule, chain, ip
		ON DUPLICATE KEY UPDATE up=VALUES(up), down=VALUES(down), minutes=VALUES(minutes)`, from60, cut60); err != nil {
		return err
	}
	// 汇总成功后才清理旧分钟行；保留 pruneDays 天原始明细做安全垫。
	// 前提：所有客户端都已使用 traffic_all 视图（旧客户端只查 traffic_minute）。
	if m.pruneDays > 0 && max10.Int64 > 0 {
		keepFrom := cut10 - int64(m.pruneDays)*86400
		_, err := m.db.Exec(`DELETE FROM traffic_minute WHERE ts < ?`, keepFrom)
		return err
	}
	return nil
}

func (m *mysqlStore) rollupLoop() {
	for {
		if err := m.rollup(time.Now()); err != nil {
			log.Printf("rollup error: %v", err)
		}
		time.Sleep(rollupEvery)
	}
}

var columnOf = map[string]string{
	"proc": "proc", "host": "host", "rule": "rule",
	"chain": "chain", "ip": "ip", "sub": "sub", "device": "device",
}

// 时间桶伪维度：不按列分组，而是按本地日历折算成天 / ISO 周 / 月。
const (
	dimDay   = "day"
	dimWeek  = "week"
	dimMonth = "month"
)

// isBucket 判断维度是否时间桶（这几个维度不参与 key，查询时现算）。
func isBucket(dim string) bool {
	switch dim {
	case dimDay, dimWeek, dimMonth:
		return true
	}
	return false
}

// bucketExpr 把 ts（分钟时间戳）按本地日历折算成桶标签。偏移量取自进程时区，
// 因此不依赖 MySQL 会话时区，和 JSONL 路径的 bucketLabel 结果一致。
func bucketExpr(dim string) string {
	_, off := time.Now().Zone()
	local := fmt.Sprintf("DATE_ADD('1970-01-01', INTERVAL FLOOR((ts + %d) / 86400) DAY)", off)
	switch dim {
	case dimWeek:
		// ISO 周（周一起算），和 Go 的 time.ISOWeek() 对齐
		return fmt.Sprintf("DATE_FORMAT(%s, '%%x-W%%v')", local)
	case dimMonth:
		return fmt.Sprintf("DATE_FORMAT(%s, '%%Y-%%m')", local)
	default:
		return fmt.Sprintf("CAST(CAST(%s AS DATE) AS CHAR)", local)
	}
}

// bucketLabel 是 bucketExpr 的 Go 版本，两种存储路径的标签格式必须一致。
func bucketLabel(minute int64, dim string) string {
	t := time.Unix(minute, 0)
	switch dim {
	case dimWeek:
		y, w := t.ISOWeek()
		return fmt.Sprintf("%04d-W%02d", y, w)
	case dimMonth:
		return t.Format("2006-01")
	default:
		return t.Format("2006-01-02")
	}
}

// filter narrows a query to one dimension, e.g. device IN ("LAPTOP-CJQ","PC").
type filter struct {
	Dim  string
	Vals []string
}

// inExpr builds "col IN (?,?,?)" and appends the values to args.
func inExpr(col string, vals []string, args *[]any) string {
	ph := make([]string, len(vals))
	for i, v := range vals {
		ph[i] = "?"
		*args = append(*args, v)
	}
	return col + " IN (" + strings.Join(ph, ",") + ")"
}

// multExpr 从节点名里取「倍率:X」（如「新加坡-PRO-FW-SG1-流量倍率:1」），
// 取不到或解析失败按 1 处理。放在 SQL 里算，省掉把节点名映射带进 Go 的麻烦。
const multExpr = `(CASE
	WHEN chain LIKE '%倍率:%'  THEN COALESCE(NULLIF(CAST(SUBSTRING_INDEX(chain, '倍率:', -1) AS DECIMAL(12,4)), 0), 1)
	WHEN chain LIKE '%倍率：%' THEN COALESCE(NULLIF(CAST(SUBSTRING_INDEX(chain, '倍率：', -1) AS DECIMAL(12,4)), 0), 1)
	ELSE 1 END)`

// multRe 是 multExpr 的 Go 版本，给 JSONL / 内存路径用；两边的解析规则要保持一致。
var multRe = regexp.MustCompile(`倍率\s*[:：]?\s*(\d+(?:\.\d+)?)`)

// multiplierOf 返回节点名里标明的流量倍率，认不出来就是 1。
func multiplierOf(chain string) float64 {
	m := multRe.FindStringSubmatch(chain)
	if m == nil {
		return 1
	}
	v, err := strconv.ParseFloat(m[1], 64)
	if err != nil || v <= 0 {
		return 1
	}
	return v
}

// buildWhere 拼出 [from,to] + 过滤器的 WHERE 子句（query / series 共用）。
func buildWhere(from, to int64, filters []filter, excludeDirect bool) (string, []any) {
	where := []string{"ts >= ?", "ts <= ?"}
	args := []any{from, to}
	if excludeDirect {
		where = append(where, "chain <> 'DIRECT'")
	}
	for _, f := range filters {
		if len(f.Vals) == 0 {
			continue
		}
		if isBucket(f.Dim) {
			where = append(where, inExpr(bucketExpr(f.Dim), f.Vals, &args))
			continue
		}
		fc, ok := columnOf[f.Dim]
		if !ok {
			continue
		}
		where = append(where, inExpr(fc, f.Vals, &args))
	}
	return strings.Join(where, " AND "), args
}

func (m *mysqlStore) query(dim string, filters []filter, excludeDirect bool, from, to int64, limit int) ([]aggItem, int64, int64, int64, int64, bool, error) {
	col, ok := columnOf[dim]
	if isBucket(dim) {
		col = bucketExpr(dim)
	} else if !ok {
		col = "host"
	}
	cond, args := buildWhere(from, to, filters, excludeDirect)
	w := multExpr

	if limit <= 0 {
		limit = 200
	}
	// 一条 SQL 同时算出分组、全窗口总量和两者各自的折算 / 原始两套数：
	// 窗口函数作用在 GROUP BY 之后、ORDER BY / LIMIT 之前，总量覆盖全部标签。
	q := fmt.Sprintf(`SELECT %s AS label,
		CAST(ROUND(SUM(up * %s)) AS SIGNED) AS u, CAST(ROUND(SUM(down * %s)) AS SIGNED) AS d,
		CAST(ROUND(SUM(up)) AS SIGNED) AS ru, CAST(ROUND(SUM(down)) AS SIGNED) AS rd,
		SUM(minutes) AS m,
		CAST(ROUND(COALESCE(SUM(SUM(up * %s)) OVER (),0)) AS SIGNED) AS tu,
		CAST(ROUND(COALESCE(SUM(SUM(down * %s)) OVER (),0)) AS SIGNED) AS td,
		CAST(ROUND(COALESCE(SUM(SUM(up)) OVER (),0)) AS SIGNED) AS tru,
		CAST(ROUND(COALESCE(SUM(SUM(down)) OVER (),0)) AS SIGNED) AS trd
		FROM traffic_all WHERE %s GROUP BY label ORDER BY (SUM(up * %s)+SUM(down * %s)) DESC LIMIT %d`,
		col, w, w, w, w, cond, w, w, limit)
	rows, err := m.db.Query(q, args...)
	if err != nil {
		return nil, 0, 0, 0, 0, false, err
	}
	defer rows.Close()

	var up, down, rawUp, rawDown int64
	items := make([]aggItem, 0, limit)
	for rows.Next() {
		var label sql.NullString
		var u, d, ru, rd, m, tu, td, tru, trd sql.NullInt64
		if err := rows.Scan(&label, &u, &d, &ru, &rd, &m, &tu, &td, &tru, &trd); err != nil {
			return nil, 0, 0, 0, 0, false, err
		}
		up, down, rawUp, rawDown = tu.Int64, td.Int64, tru.Int64, trd.Int64
		l := label.String
		if l == "" {
			l = "(empty)"
		}
		items = append(items, aggItem{
			Label: l, Upload: u.Int64, Download: d.Int64,
			Total: u.Int64 + d.Int64,
			RawUpload: ru.Int64, RawDownload: rd.Int64, RawTotal: ru.Int64 + rd.Int64,
			Minutes: int(m.Int64),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, 0, 0, 0, 0, false, err
	}
	// 域名 → 进程、进程 → 域名的关联列表，给面板的附加列用（按折算流量降序）。
	related, err := m.relatedNames(dim, cond, args, w)
	if err != nil {
		return nil, 0, 0, 0, 0, false, err
	}
	for i := range items {
		if dim == "host" {
			items[i].Procs = related[items[i].Label]
		} else if dim == "proc" {
			items[i].Hosts = related[items[i].Label]
		}
	}
	return items, up, down, rawUp, rawDown, false, nil
}

// relatedNames 为 dim=host 取每个域名对应的进程、为 dim=proc 取每个进程对应的域名，
// 按流量降序；空值记成 (empty)，和 JSONL 路径的 aggregate 同一口径。
func (m *mysqlStore) relatedNames(dim, cond string, args []any, w string) (map[string][]string, error) {
	var selfCol, otherCol string
	switch dim {
	case "host":
		selfCol, otherCol = "`host`", "`proc`"
	case "proc":
		selfCol, otherCol = "`proc`", "`host`"
	default:
		return nil, nil
	}
	q := fmt.Sprintf(`SELECT COALESCE(NULLIF(%s,''),'(empty)') AS l,
		COALESCE(NULLIF(%s,''),'(empty)') AS v,
		CAST(ROUND(SUM((up + down) * %s)) AS SIGNED) AS t
		FROM traffic_all WHERE %s GROUP BY l, v ORDER BY l, t DESC`, selfCol, otherCol, w, cond)
	rows, err := m.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string][]string)
	for rows.Next() {
		var l, v string
		var t sql.NullInt64
		if err := rows.Scan(&l, &v, &t); err != nil {
			return nil, err
		}
		out[l] = append(out[l], v)
	}
	return out, rows.Err()
}

// series 按 step 秒把分钟行折叠成柱子，同时算折算值和原始值两套数。
// dim 非空时额外按该维度值把每根柱子切成若干段（占比），前端按段上色。
func (m *mysqlStore) series(filters []filter, excludeDirect bool, from, to, step int64, n int, dim string) ([]seriesPoint, error) {
	cond, args := buildWhere(from, to, filters, excludeDirect)
	w := multExpr
	pts := make([]seriesPoint, n)
	for i := range pts {
		pts[i].TS = from + int64(i)*step
	}

	col := seriesDimCol(dim)
	if col == "" {
		q := `SELECT (ts - ?) DIV ? AS b,
		CAST(ROUND(COALESCE(SUM(up * ` + w + `),0)) AS SIGNED),
		CAST(ROUND(COALESCE(SUM(down * ` + w + `),0)) AS SIGNED),
		CAST(ROUND(COALESCE(SUM(up),0)) AS SIGNED),
		CAST(ROUND(COALESCE(SUM(down),0)) AS SIGNED),
		CAST(ROUND(COALESCE(SUM(CASE WHEN chain = 'DIRECT' THEN 0 ELSE up * ` + w + ` END),0)) AS SIGNED),
		CAST(ROUND(COALESCE(SUM(CASE WHEN chain = 'DIRECT' THEN 0 ELSE down * ` + w + ` END),0)) AS SIGNED)
		FROM traffic_all WHERE ` + cond + ` GROUP BY b ORDER BY b`
		rows, err := m.db.Query(q, append([]any{from, step}, args...)...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var b, u, d, ru, rd, pu, pd int64
			if err := rows.Scan(&b, &u, &d, &ru, &rd, &pu, &pd); err != nil {
				return nil, err
			}
			if b < 0 || int(b) >= n {
				continue
			}
			pts[b].Up, pts[b].Down = u, d
			pts[b].RawUp, pts[b].RawDown = ru, rd
			pts[b].ProxyUp, pts[b].ProxyDown = pu, pd
		}
		return pts, rows.Err()
	}

	// CTE 先取整个窗口里折算流量最大的 maxSeriesSegs 个维度值，再在一条 SQL 里
	// 按时间桶 × 维度值分段；其余折进 seriesOtherSeg（IP 这类维度有上千个值）。
	label := `CASE WHEN COALESCE(` + col + `,'') = '' THEN '(empty)'
		WHEN ` + col + ` IN (SELECT l FROM tops) THEN ` + col + `
		ELSE '' END`
	q := `WITH tops AS (
		SELECT COALESCE(NULLIF(` + col + `,''),'(empty)') AS l,
		       CAST(ROUND(COALESCE(SUM(up * ` + w + `) + SUM(down * ` + w + `),0)) AS SIGNED) AS t
		FROM traffic_all WHERE ` + cond + ` GROUP BY l ORDER BY t DESC LIMIT ` + strconv.Itoa(maxSeriesSegs) + `
	)
	SELECT (ts - ?) DIV ? AS b, ` + label + ` AS l,
		CAST(ROUND(COALESCE(SUM(up * ` + w + `),0)) AS SIGNED),
		CAST(ROUND(COALESCE(SUM(down * ` + w + `),0)) AS SIGNED),
		CAST(ROUND(COALESCE(SUM(up),0)) AS SIGNED),
		CAST(ROUND(COALESCE(SUM(down),0)) AS SIGNED),
		CAST(ROUND(COALESCE(SUM(CASE WHEN chain = 'DIRECT' THEN 0 ELSE up * ` + w + ` END),0)) AS SIGNED),
		CAST(ROUND(COALESCE(SUM(CASE WHEN chain = 'DIRECT' THEN 0 ELSE down * ` + w + ` END),0)) AS SIGNED)
		FROM traffic_all WHERE ` + cond + ` GROUP BY b, l ORDER BY b`
	// 占位符顺序：CTE 里的 WHERE 条件 → SELECT 的 from, step → 主查询的 WHERE 条件。
	qargs := make([]any, 0, 2+2*len(args))
	qargs = append(qargs, args...)
	qargs = append(qargs, from, step)
	qargs = append(qargs, args...)
	rows, err := m.db.Query(q, qargs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var b, u, d, ru, rd, pu, pd int64
		var l sql.NullString
		if err := rows.Scan(&b, &l, &u, &d, &ru, &rd, &pu, &pd); err != nil {
			return nil, err
		}
		if b < 0 || int(b) >= n {
			continue
		}
		name := l.String
		if name == "" {
			name = seriesOtherSeg
		}
		p := &pts[b]
		p.Up, p.Down = p.Up+u, p.Down+d
		p.RawUp, p.RawDown = p.RawUp+ru, p.RawDown+rd
		p.ProxyUp, p.ProxyDown = p.ProxyUp+pu, p.ProxyDown+pd
		p.Segs = append(p.Segs, seriesSeg{Label: name, Up: u, Down: d, RawUp: ru, RawDown: rd})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range pts {
		sortSegs(pts[i].Segs)
	}
	return pts, nil
}

// ---- aggregation over rows (JSONL / memory path) ----

// upstream fields 是主口径（按节点倍率折算），raw_* 是未折算的原始流量。
type aggItem struct {
	Label       string   `json:"label"`
	Upload      int64    `json:"upload"`
	Download    int64    `json:"download"`
	Total       int64    `json:"total"`
	RawUpload   int64    `json:"raw_upload"`
	RawDownload int64    `json:"raw_download"`
	RawTotal    int64    `json:"raw_total"`
	Minutes     int      `json:"minutes"`
	Procs       []string `json:"procs,omitempty"` // 仅 dim=host：该域名对应的进程，按流量降序
	Hosts       []string `json:"hosts,omitempty"` // 仅 dim=proc：该进程对应的域名，按流量降序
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
	case "sub":
		v = r.Sub
	case "device":
		v = r.Device
	case dimDay, dimWeek, dimMonth:
		v = bucketLabel(r.Minute, dim)
	default:
		v = r.Host
	}
	if v == "" {
		v = "(empty)"
	}
	return v
}

func matchFilters(r row, filters []filter) bool {
	for _, f := range filters {
		if len(f.Vals) == 0 {
			continue
		}
		v := labelOf(r, f.Dim)
		hit := false
		for _, want := range f.Vals {
			if v == want {
				hit = true
				break
			}
		}
		if !hit {
			return false
		}
	}
	return true
}

// sortedNames 把「主维度值 → 关联值 → 流量」拍平成按流量降序的名字列表。
func sortedNames(m map[string]int64) []string {
	out := make([]string, 0, len(m))
	for p := range m {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		if m[out[i]] != m[out[j]] {
			return m[out[i]] > m[out[j]]
		}
		return out[i] < out[j]
	})
	return out
}

func aggregate(rows []row, dim string, filters []filter) []aggItem {
	acc := make(map[string]*aggItem)
	minutes := make(map[string]map[int64]struct{})
	// 域名维度带进程列表，进程维度带域名列表，其它维度不带。
	var related map[string]map[string]int64
	if dim == "host" || dim == "proc" {
		related = make(map[string]map[string]int64)
	}
	for _, r := range rows {
		if !matchFilters(r, filters) {
			continue
		}
		up, down := r.Up, r.Down
		if m := multiplierOf(r.Chain); m != 1 {
			up, down = int64(float64(up)*m), int64(float64(down)*m)
		}
		label := labelOf(r, dim)
		it := acc[label]
		if it == nil {
			it = &aggItem{Label: label}
			acc[label] = it
			minutes[label] = make(map[int64]struct{})
		}
		it.Upload += up
		it.Download += down
		it.RawUpload += r.Up
		it.RawDownload += r.Down
		minutes[label][r.Minute] = struct{}{}
		if related != nil {
			v := r.Proc
			if dim == "proc" {
				v = r.Host
			}
			if v == "" {
				v = "(empty)"
			}
			if related[label] == nil {
				related[label] = make(map[string]int64)
			}
			related[label][v] += up + down
		}
	}
	out := make([]aggItem, 0, len(acc))
	for label, it := range acc {
		it.Total = it.Upload + it.Download
		it.RawTotal = it.RawUpload + it.RawDownload
		it.Minutes = len(minutes[label])
		if related != nil {
			names := sortedNames(related[label])
			if dim == "host" {
				it.Procs = names
			} else {
				it.Hosts = names
			}
		}
		out = append(out, *it)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Total > out[j].Total })
	return out
}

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

// sumRows 返回两套总量：折算后的 up/down 和未折算的 rawUp/rawDown。
func sumRows(rows []row) (up, down, rawUp, rawDown int64) {
	for _, r := range rows {
		wUp, wDown := r.Up, r.Down
		if m := multiplierOf(r.Chain); m != 1 {
			wUp = int64(float64(wUp) * m)
			wDown = int64(float64(wDown) * m)
		}
		up += wUp
		down += wDown
		rawUp += r.Up
		rawDown += r.Down
	}
	return
}

// ---- 时间序列（面板的柱状图） ----

// seriesSeg 是一根柱子里某个维度值（进程 / 域名 / 规则 / 节点 / IP）的流量。
// 只用于面板按占比堆叠上色，柱子的总高度仍然是 Up+Down（折算值）；Raw* 是原始值。
type seriesSeg struct {
	Label   string `json:"label"`
	Up      int64  `json:"up"`
	Down    int64  `json:"down"`
	RawUp   int64  `json:"raw_up"`
	RawDown int64  `json:"raw_down"`
}

// seriesPoint 是一根柱子：TS 是桶起点（秒），Up/Down 是折算后的流量（含直连），
// RawUp/RawDown 是未折算的原始流量，ProxyUp/ProxyDown 只算走代理的部分（折算值）；
// Segs 是 dim 维度的分段，dim 为空时不下发。
type seriesPoint struct {
	TS        int64       `json:"t"`
	Up        int64       `json:"up"`
	Down      int64       `json:"down"`
	RawUp     int64       `json:"raw_up"`
	RawDown   int64       `json:"raw_down"`
	ProxyUp   int64       `json:"proxy_up"`
	ProxyDown int64       `json:"proxy_down"`
	Segs      []seriesSeg `json:"segs,omitempty"`
}

const (
	minSeriesStep    = 60    // 最细一分钟一根柱
	maxSeriesStep    = 86400 // 再粗就到一天了
	maxSeriesBuckets = 1200  // 前端画不了那么多柱，超了就自动放粗
	maxSeriesSegs    = 8     // 一根柱最多分几段，剩下的合并成「其他」（色板放不下更多）
	seriesOtherSeg   = "其他"
)

// seriesDimCol 把请求里的 dim 收敛成分段用的列；时间桶伪维度和未知维度不分段。
func seriesDimCol(dim string) string {
	if dim == "" || isBucket(dim) {
		return ""
	}
	return columnOf[dim]
}

// sortSegs 把一根柱子的分段按流量从大到小排；前端按同样的顺序从下往上堆叠。
func sortSegs(segs []seriesSeg) {
	sort.Slice(segs, func(i, j int) bool {
		ti, tj := segs[i].Up+segs[i].Down, segs[j].Up+segs[j].Down
		if ti != tj {
			return ti > tj
		}
		return segs[i].Label < segs[j].Label
	})
}

// seriesStep 把请求粒度规整到整分钟，并保证柱子数量不超过 maxSeriesBuckets。
func seriesStep(step, from, to int64) int64 {
	if step <= 0 {
		step = 300
	}
	step = step / minSeriesStep * minSeriesStep
	if step < minSeriesStep {
		step = minSeriesStep
	}
	if span := to - from; span > 0 {
		if need := span / maxSeriesBuckets / minSeriesStep * minSeriesStep; need > step {
			step = need
		}
	}
	if step > maxSeriesStep {
		step = maxSeriesStep
	}
	return step
}

// foldSeries 把分钟行折叠成固定长度的柱子序列；from 必须是 step 的整数倍
// （handler 里先对齐过），这样和 MySQL 的 (ts - from) DIV step 完全一致。
// dim 非空时按该维度值分段，段的取舍规则和 MySQL 的 tops CTE 保持一致。
func foldSeries(rows []row, filters []filter, excludeDirect bool, from, step int64, n int, dim string) []seriesPoint {
	pts := make([]seriesPoint, n)
	if n <= 0 || step <= 0 {
		return pts
	}
	for i := range pts {
		pts[i].TS = from + int64(i)*step
	}
	var segs []map[string]*seriesSeg
	totals := map[string]int64{}
	if dim != "" {
		segs = make([]map[string]*seriesSeg, n)
	}
	for _, r := range rows {
		if !matchFilters(r, filters) {
			continue
		}
		direct := strings.EqualFold(r.Chain, "DIRECT")
		if excludeDirect && direct {
			continue
		}
		up, down := r.Up, r.Down
		if m := multiplierOf(r.Chain); m != 1 {
			up, down = int64(float64(up)*m), int64(float64(down)*m)
		}
		i := int((r.Minute - from) / step)
		if i < 0 || i >= n {
			continue
		}
		pts[i].Up += up
		pts[i].Down += down
		pts[i].RawUp += r.Up
		pts[i].RawDown += r.Down
		if !direct {
			pts[i].ProxyUp += up
			pts[i].ProxyDown += down
		}
		if dim == "" {
			continue
		}
		l := labelOf(r, dim)
		if segs[i] == nil {
			segs[i] = map[string]*seriesSeg{}
		}
		s := segs[i][l]
		if s == nil {
			s = &seriesSeg{Label: l}
			segs[i][l] = s
		}
		s.Up += up
		s.Down += down
		s.RawUp += r.Up
		s.RawDown += r.Down
		totals[l] += up + down
	}
	if dim != "" {
		keep := seriesTopLabels(totals)
		for i := range pts {
			pts[i].Segs = foldSegs(segs[i], keep)
		}
	}
	return pts
}

// seriesTopLabels 取流量最大的 maxSeriesSegs 个 label，其余合并成「其他」。
func seriesTopLabels(totals map[string]int64) map[string]bool {
	type kv struct {
		label string
		total int64
	}
	list := make([]kv, 0, len(totals))
	for l, t := range totals {
		list = append(list, kv{l, t})
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].total != list[j].total {
			return list[i].total > list[j].total
		}
		return list[i].label < list[j].label
	})
	if len(list) > maxSeriesSegs {
		list = list[:maxSeriesSegs]
	}
	keep := make(map[string]bool, len(list))
	for _, e := range list {
		keep[e.label] = true
	}
	return keep
}

// foldSegs 把一桶里的分段折成最终下发的列表：top N 原样保留，剩下的加进「其他」。
func foldSegs(m map[string]*seriesSeg, keep map[string]bool) []seriesSeg {
	out := make([]seriesSeg, 0, len(m))
	var other seriesSeg
	for l, s := range m {
		if keep[l] {
			out = append(out, *s)
			continue
		}
		other.Up += s.Up
		other.Down += s.Down
		other.RawUp += s.RawUp
		other.RawDown += s.RawDown
	}
	if other.Up != 0 || other.Down != 0 {
		other.Label = seriesOtherSeg
		out = append(out, other)
	}
	sortSegs(out)
	return out
}

// ---- subscription name / traffic info resolver ----

// subInfo is a subscription's traffic info. total is the account quota and
// upload+download is the provider-side usage. The YAML copy (Clash Verge's
// profiles.yaml) is only refreshed when Verge updates the subscription, so a
// background poll reads the live subscription-userinfo header too.
type subInfo struct {
	name     string
	uid      string
	url      string // subscription URL, never logged or sent to the dashboard
	total    int64
	upload   int64
	download int64
	expire   int64
	updated  int64
	live     bool
}

func (i subInfo) used() int64 { return i.upload + i.download }

type subResolver struct {
	path string
	mu   sync.Mutex
	// infos is the YAML baseline by profile name; live holds fresher header
	// values. Keeping them apart means refresh() can't overwrite a live read.
	infos map[string]subInfo
	live  map[string]subInfo
	cur   subInfo
	at    time.Time
}

// get returns the active Clash Verge profile name.
func (s *subResolver) get() string { return s.current().name }

// names returns every subscription name parsed from profiles.yaml, including
// configured-but-inactive ones that have no rows in the database. The dashboard
// dropdown uses this so all configured subscriptions stay selectable; only the
// name is exposed, never the URL (which carries the token).
func (s *subResolver) names() []string {
	if s.path == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refresh()
	out := make([]string, 0, len(s.infos))
	for name := range s.infos {
		if name != "" {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// localRules returns every prepend rule configured on this machine, collected
// from all rule-extension YAMLs under profiles.yaml's directory. Using a set
// means the same rule in two subscription files is only reported once. No lock
// is needed: s.path is set once at startup, and the files are read fresh.
func (s *subResolver) localRules() []string {
	if s.path == "" {
		return nil
	}
	files, err := filepath.Glob(filepath.Join(filepath.Dir(s.path), "profiles", "*.yaml"))
	if err != nil {
		return nil
	}
	set := map[string]bool{}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		for _, e := range parseRuleDoc(string(data)) {
			if e.Rule != "" {
				set[e.Rule] = true
			}
		}
	}
	out := make([]string, 0, len(set))
	for rule := range set {
		out = append(out, rule)
	}
	sort.Strings(out)
	return out
}

func (s *subResolver) pick(i subInfo) subInfo {
	if l, ok := s.live[i.name]; ok && l.updated > i.updated {
		return l
	}
	return i
}

// current returns the info of the profile Verge is currently using.
func (s *subResolver) current() subInfo {
	if s.path == "" {
		return subInfo{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refresh()
	return s.pick(s.cur)
}

// info returns the info of the named subscription; empty name means current.
func (s *subResolver) info(name string) subInfo {
	if name == "" {
		return s.current()
	}
	if s.path == "" {
		return subInfo{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refresh()
	if i, ok := s.infos[name]; ok {
		return s.pick(i)
	}
	return s.pick(s.cur)
}

// refresh re-reads profiles.yaml at most every 30s. A failed read keeps the
// last good data but still bumps at, so a missing file doesn't cause a read
// storm (same behaviour as the old name-only resolver).
func (s *subResolver) refresh() {
	if s.infos != nil && time.Since(s.at) < 30*time.Second {
		return
	}
	s.at = time.Now()
	if s.infos == nil {
		s.infos = map[string]subInfo{}
	}
	if s.live == nil {
		s.live = map[string]subInfo{}
	}
	data, err := os.ReadFile(s.path)
	if err != nil {
		return
	}
	curUID, byUID, byName := parseProfiles(string(data))
	s.infos = byName
	if i, ok := byUID[curUID]; ok {
		s.cur = i
	} else if curUID != "" {
		s.cur = subInfo{uid: curUID, name: curUID}
	} else {
		s.cur = subInfo{}
	}
}

// pollLoop refreshes the provider-side usage straight from each subscription
// URL. Clash Verge only updates profiles.yaml when it re-downloads a profile,
// which can be hours or days old; the subscription endpoint itself returns the
// current subscription-userinfo header on every request.
func (s *subResolver) pollLoop(every time.Duration) {
	if s.path == "" || every <= 0 {
		return
	}
	for {
		s.pollLive()
		time.Sleep(every)
	}
}

func (s *subResolver) pollLive() {
	if s.path == "" {
		return
	}
	s.mu.Lock()
	s.refresh()
	targets := make([]subInfo, 0, len(s.infos))
	for _, i := range s.infos {
		if i.url != "" {
			targets = append(targets, i)
		}
	}
	s.mu.Unlock()

	ok := 0
	for _, i := range targets {
		fresh, err := fetchSubUserinfo(i.url)
		if err != nil {
			continue // 保留上一次成功的数，别让一次网络抖动把面板打回旧值
		}
		fresh.name, fresh.uid, fresh.url = i.name, i.uid, i.url
		s.mu.Lock()
		s.live[i.name] = fresh
		s.mu.Unlock()
		ok++
	}
	// 只记个数，绝不把带 token 的订阅 URL 或底层 HTTP 错误写进日志
	if len(targets) > 0 {
		log.Printf("sub quota: refreshed %d/%d subscription(s)", ok, len(targets))
	}
}

// fetchSubUserinfo does a plain GET and reads the subscription-userinfo header
// (the same thing Clash Verge uses). The body is closed immediately: only the
// header matters, and profile bodies can be hundreds of KB.
func fetchSubUserinfo(rawURL string) (subInfo, error) {
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		return subInfo{}, err
	}
	req.Header.Set("User-Agent", "clash-verge/v1.8.0")
	client := &http.Client{Timeout: 12 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return subInfo{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return subInfo{}, fmt.Errorf("status %d", resp.StatusCode)
	}
	// Header.Get is case-insensitive, so Subscription-Userinfo works too.
	h := resp.Header.Get("subscription-userinfo")
	if h == "" {
		return subInfo{}, fmt.Errorf("no subscription-userinfo header")
	}
	out := subInfo{live: true, updated: time.Now().Unix()}
	for _, part := range strings.Split(h, ";") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 {
			continue
		}
		v, _ := strconv.ParseInt(strings.TrimSpace(kv[1]), 10, 64)
		switch strings.ToLower(strings.TrimSpace(kv[0])) {
		case "upload":
			out.upload = v
		case "download":
			out.download = v
		case "total":
			out.total = v
		case "expire":
			out.expire = v
		}
	}
	if out.total <= 0 {
		return subInfo{}, fmt.Errorf("bad subscription-userinfo header")
	}
	return out, nil
}

// parseProfiles reads current / items[].name / items[].url / items[].extra
// from Verge's profiles.yaml. extra is indented deeper than the item-level
// keys, so the item's updated timestamp is only taken outside the extra block.
func parseProfiles(data string) (string, map[string]subInfo, map[string]subInfo) {
	num := func(s string) int64 {
		v, _ := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
		return v
	}
	curUID, uid := "", ""
	inExtra := false
	item := subInfo{}
	byUID, byName := map[string]subInfo{}, map[string]subInfo{}
	save := func() {
		if uid == "" {
			return
		}
		byUID[uid] = item
		if item.name != "" {
			byName[item.name] = item
		}
	}
	for _, line := range strings.Split(data, "\n") {
		t := strings.TrimSpace(line)
		indent := len(line) - len(strings.TrimLeft(line, " \t"))
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		if strings.HasPrefix(t, "current:") {
			curUID = strings.TrimSpace(strings.TrimPrefix(t, "current:"))
			continue
		}
		if strings.HasPrefix(t, "- uid:") {
			save()
			uid = strings.TrimSpace(strings.TrimPrefix(t, "- uid:"))
			item = subInfo{uid: uid}
			inExtra = false
			continue
		}
		if uid == "" {
			continue
		}
		if indent <= 2 && !strings.HasPrefix(t, "- ") {
			inExtra = false
		}
		switch {
		case strings.HasPrefix(t, "name:"):
			if n := strings.TrimSpace(strings.TrimPrefix(t, "name:")); n != "" && n != "null" {
				item.name = n
			}
		case strings.HasPrefix(t, "url:") && !inExtra:
			item.url = strings.TrimSpace(strings.TrimPrefix(t, "url:"))
		case t == "extra:" || strings.HasPrefix(t, "extra:"):
			inExtra = true
		case strings.HasPrefix(t, "updated:") && !inExtra:
			item.updated = num(strings.TrimPrefix(t, "updated:"))
		case inExtra && strings.HasPrefix(t, "upload:"):
			item.upload = num(strings.TrimPrefix(t, "upload:"))
		case inExtra && strings.HasPrefix(t, "download:"):
			item.download = num(strings.TrimPrefix(t, "download:"))
		case inExtra && strings.HasPrefix(t, "total:"):
			item.total = num(strings.TrimPrefix(t, "total:"))
		case inExtra && strings.HasPrefix(t, "expire:"):
			item.expire = num(strings.TrimPrefix(t, "expire:"))
		}
	}
	save()
	return curUID, byUID, byName
}

// ruleEntry is one prepend rule. Note is the trailing "# ..." text in the
// canonical list (docs/direct-rules.yaml); local Clash files usually have none.
type ruleEntry struct {
	Rule string `json:"rule"`
	Note string `json:"note"`
}

// parseRuleDoc pulls the prepend rules out of a Clash Verge rule-extension
// YAML. It deliberately does not need a YAML dependency: only "prepend:" and
// its "- '...'" items matter, and a trailing "#" is treated as a note so the
// canonical file can document each rule inline.
func parseRuleDoc(data string) []ruleEntry {
	var out []ruleEntry
	inPrepend := false
	for _, line := range strings.Split(data, "\n") {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		if !strings.HasPrefix(t, "-") {
			inPrepend = t == "prepend:"
			continue
		}
		if !inPrepend {
			continue
		}
		note := ""
		if i := strings.Index(t, "#"); i >= 0 {
			note = strings.TrimSpace(t[i+1:])
			t = strings.TrimSpace(t[:i])
		}
		t = strings.TrimSpace(strings.TrimPrefix(t, "-"))
		t = strings.Trim(t, "'\"")
		if t != "" {
			out = append(out, ruleEntry{Rule: t, Note: note})
		}
	}
	return out
}

// rulesFilePath resolves the canonical list. Default is docs/direct-rules.yaml
// next to the executable, so a git pull updates it without recompiling.
func rulesFilePath(path string) string {
	if path != "" {
		return path
	}
	if exe, err := os.Executable(); err == nil {
		return filepath.Join(filepath.Dir(exe), "docs", "direct-rules.yaml")
	}
	return filepath.Join("docs", "direct-rules.yaml")
}

// ---- mihomo client ----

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

// ---- config: flags + environment (.env) ----

// envName maps a flag name to its environment variable: -mysql-dsn -> CPM_MYSQL_DSN.
func envName(flagName string) string {
	return "CPM_" + strings.ToUpper(strings.ReplaceAll(flagName, "-", "_"))
}

// loadEnvFile reads a dotenv subset (KEY=VALUE, '#' comments, optional `export `,
// surrounding quotes stripped) and sets the variables that are not already in the
// environment, so an explicit export always wins over the file. A missing file is
// not an error. Returns how many variables were set.
//
// Values are literal: no %VAR% / $VAR expansion, no shell syntax.
func loadEnvFile(path string) (int, error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	defer f.Close()

	n := 0
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		if _, exists := os.LookupEnv(key); exists {
			continue
		}
		os.Setenv(key, strings.Trim(strings.TrimSpace(val), `"'`))
		n++
	}
	return n, sc.Err()
}

// applyEnvDefaults fills every flag that was not passed on the command line from
// the environment: CPM_<FLAG> (e.g. CPM_MYSQL_DSN), plus the established
// MIHOMO_SECRET for -secret. Precedence: explicit flag > env / .env > default.
func applyEnvDefaults() {
	given := make(map[string]bool)
	flag.Visit(func(f *flag.Flag) { given[f.Name] = true })

	flag.VisitAll(func(f *flag.Flag) {
		if given[f.Name] || f.Name == "env-file" {
			return
		}
		keys := []string{envName(f.Name)}
		if f.Name == "secret" {
			keys = append([]string{"MIHOMO_SECRET"}, keys...)
		}
		for _, k := range keys {
			v, ok := os.LookupEnv(k)
			if !ok || v == "" {
				continue
			}
			if err := f.Value.Set(v); err != nil {
				log.Fatalf("%s: bad value from %s: %v", f.Name, k, err)
			}
			return
		}
	})
}

// ---- main ----

func main() {
	envFile := flag.String("env-file", ".env", "dotenv file used for CPM_* defaults (empty disables)")
	listen := flag.String("listen", "127.0.0.1:18081", "dashboard listen address")
	api := flag.String("mihomo", "http://127.0.0.1:9097", "mihomo external controller base URL")
	secret := flag.String("secret", os.Getenv("MIHOMO_SECRET"), "mihomo API secret")
	interval := flag.Duration("interval", 100*time.Millisecond, "poll interval (shorter catches more short-lived connections)")
	flush := flag.Duration("flush", time.Minute, "flush interval")
	retain := flag.Duration("retain", 48*time.Hour, "in-memory retention")
	dir := flag.String("data", "data", "JSONL data directory (used when -mysql-dsn is empty)")
	device := flag.String("device", "", "device name reported to the dashboard (default: hostname)")
	subFile := flag.String("sub-file", "", "path to Clash Verge profiles.yaml to detect the active subscription")
	subPoll := flag.Duration("sub-poll", 5*time.Minute, "how often to read live quota from the subscription URL (0 disables; falls back to profiles.yaml)")
	dsn := flag.String("mysql-dsn", "", "MySQL DSN, e.g. user:pass@tcp(host:3306)/clash_traffic?parseTime=true")
	pruneMinuteDays := flag.Int("prune-minute-days", 7, "keep this many days of raw minute rows after rollup (0 disables; all clients must use traffic_all view)")
	quotaFlag := flag.String("quota", "", "monthly quota for the panel progress bar, e.g. 500GB / 1.5TB (binary units)")
	resetTZ := flag.String("reset-tz", "local", "quota reset boundary timezone: local, UTC, or an IANA name like Asia/Shanghai")
	rulesFile := flag.String("rules-file", "", "canonical direct-rule list (default: docs/direct-rules.yaml next to the exe; also CPM_RULES_FILE)")
	flag.Parse()

	// .env is loaded after parsing so -env-file can point somewhere else, then any
	// flag the user did not pass is filled from CPM_* / MIHOMO_SECRET.
	if *envFile != "" {
		n, err := loadEnvFile(*envFile)
		if err != nil {
			log.Fatalf("env-file: %v", err)
		}
		if n > 0 {
			log.Printf("env: loaded %d vars from %s", n, *envFile)
		}
	}
	applyEnvDefaults()

	devName := *device
	if devName == "" {
		host, _ := os.Hostname()
		devName = host
	}
	if devName == "" {
		devName = "unknown"
	}
	subs := &subResolver{path: *subFile}
	go subs.pollLoop(*subPoll)

	quota, err := parseQuota(*quotaFlag)
	if err != nil {
		log.Fatalf("quota: %v", err)
	}
	resetLoc, err := resetLocation(*resetTZ)
	if err != nil {
		log.Fatalf("reset-tz: %v", err)
	}

	agg := newAggregator(*retain)
	mi := &mihomo{base: strings.TrimRight(*api, "/"), secret: *secret, hc: &http.Client{Timeout: 8 * time.Second}}

	var my *mysqlStore
	if *dsn != "" {
		m, err := openMySQL(*dsn)
		if err != nil {
			log.Fatalf("mysql: %v", err)
		}
		my = m
		my.pruneDays = *pruneMinuteDays
		if *flush == time.Minute {
			*flush = 15 * time.Second
		}
		log.Printf("storage: mysql")
		go my.rollupLoop()
	} else {
		log.Printf("storage: jsonl (%s)", *dir)
	}
	if quota > 0 {
		log.Printf("quota: %.1f GB, resets on the 1st, tz=%s", float64(quota)/(1<<30), resetLoc)
	}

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
				agg.ingest(cs, devName, subs.get())
			}
			time.Sleep(*interval)
		}
	}()

	js := &jsonlStore{dir: *dir}
	go func() {
		for {
			time.Sleep(*flush)
			rows := agg.takeDirty()
			var err error
			if my != nil {
				err = my.write(rows)
			} else {
				err = js.write(rows)
			}
			if err != nil {
				log.Printf("flush error: %v", err)
			}
			agg.prune()
		}
	}()

	// rowsFn 取 [from,to] 的分钟级原始行：cutoff 之前读 JSONL 历史，之后读内存桶。
	// queryFn / seriesFn 共用，保证表格和曲线是同一份数据。
	rowsFn := func(from, to int64) ([]row, bool) {
		cut2 := agg.cutoff()
		var rows []row
		truncated := false
		if from < cut2 {
			histTo := cut2 - 1
			if to < histTo {
				histTo = to
			}
			h, tr := js.read(from, histTo, 2_000_000)
			rows = append(rows, h...)
			truncated = truncated || tr
		}
		memFrom := from
		if memFrom < cut2 {
			memFrom = cut2
		}
		if to >= memFrom {
			rows = append(rows, agg.rowsInRange(memFrom, to)...)
		}
		return rows, truncated
	}

	// queryFn answers one aggregation request.
	// up/down 是折算后的主口径，rawUp/rawDown 是未折算的原始流量。
	type result struct {
		items              []aggItem
		up, down           int64
		rawUp, rawDown     int64
		truncated          bool
	}
	queryFn := func(dim string, filters []filter, exclude bool, from, to int64, limit int) result {
		if my != nil {
			items, up, down, rawUp, rawDown, trunc, err := my.query(dim, filters, exclude, from, to, limit)
			if err != nil {
				log.Printf("query error: %v", err)
				return result{}
			}
			return result{items: items, up: up, down: down, rawUp: rawUp, rawDown: rawDown, truncated: trunc}
		}
		rows, truncated := rowsFn(from, to)
		if exclude {
			rows = dropDirect(rows)
		}
		items := aggregate(rows, dim, filters)
		if limit > 0 && len(items) > limit {
			items = items[:limit]
		}
		up, down, rawUp, rawDown := sumRows(rows)
		return result{items: items, up: up, down: down, rawUp: rawUp, rawDown: rawDown, truncated: truncated}
	}

	// seriesFn answers one /api/series request（柱状图的数据点）.
	seriesFn := func(filters []filter, exclude bool, from, to, step int64, n int, dim string) ([]seriesPoint, bool, error) {
		if my != nil {
			pts, err := my.series(filters, exclude, from, to, step, n, dim)
			return pts, false, err
		}
		rows, tr := rowsFn(from, to)
		return foldSeries(rows, filters, exclude, from, step, n, dim), tr, nil
	}

	index, _ := webFS.ReadFile("web/index.html")
	icon, _ := webFS.ReadFile("web/favicon.ico")

	mux := http.NewServeMux()
	mux.HandleFunc("/favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/x-icon")
		w.Header().Set("Cache-Control", "public, max-age=86400")
		w.Write(icon)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		// 页面是 //go:embed 进二进制的，重编/重启后必须拿到新版本，
		// 不能被浏览器启发式缓存住（否则改了前端还以为没改）。
		w.Header().Set("Cache-Control", "no-store")
		w.Write(index)
	})
	mux.HandleFunc("/api/health", func(w http.ResponseWriter, r *http.Request) {
		storage := "jsonl"
		if my != nil {
			storage = "mysql"
		}
		writeJSON(w, map[string]any{
			"ok": true, "device": devName, "sub": subs.get(), "subs": subs.names(), "storage": storage,
			"mihomo": mi.base, "time": time.Now().Format(time.RFC3339),
			"memory_cutoff": agg.cutoff(),
			"quota":         quota, "reset_tz": resetLoc.String(),
		})
	})

	// /api/quota 有两套数：
	//   - sub_total / sub_used 来自 Clash Verge 的 profiles.yaml（订阅站的
	//     subscription-userinfo，订阅更新时才刷新），用于显示总额度和剩余；
	//   - used 是本工具按 reset-tz 月界、f_device / f_sub 过滤统计的代理流量
	//     （排除 DIRECT、按倍率折算）。start/end 给「本月 / 上月」预设提供边界，
	//     不受设备过滤影响。
	mux.HandleFunc("/api/quota", func(w http.ResponseWriter, r *http.Request) {
		now := time.Now()
		from, end, prev := periodBounds(now, resetLoc)
		next := time.Unix(from, 0).In(resetLoc).AddDate(0, 1, 0).Unix()
		qsub := r.URL.Query().Get("f_sub")
		if qsub == "all" {
			qsub = ""
		}
		qdev := r.URL.Query().Get("f_device")
		if qdev == "all" {
			qdev = ""
		}
		si := subs.info(qsub)
		up, down := int64(0), int64(0)
		if quota > 0 || si.total > 0 {
			var filters []filter
			if qsub != "" {
				filters = append(filters, filter{Dim: "sub", Vals: []string{qsub}})
			}
			if qdev != "" {
				filters = append(filters, filter{Dim: "device", Vals: []string{qdev}})
			}
			// 用量只算代理流量（DIRECT 不消耗订阅），并按节点倍率折算；
			// 跟随设备 / 订阅过滤，时间边界仍然只看月界
			res := queryFn("sub", filters, true, from, end, 0)
			up, down = res.up, res.down
		}
		writeJSON(w, map[string]any{
			"quota": quota, "used": up + down, "up": up, "down": down,
			"start": from, "end": end, "prev_start": prev, "next_start": next,
			"reset_tz": resetLoc.String(), "sub": qsub, "device": qdev,
			"sub_name": si.name, "sub_total": si.total, "sub_used": si.used(),
			"sub_up": si.upload, "sub_down": si.download,
			"sub_updated": si.updated, "sub_expire": si.expire, "sub_live": si.live,
		})
	})

	// /api/rules compares the shared canonical direct-rule list against the
	// prepend rules actually configured on this machine. The canonical file is
	// read per request, so a git pull takes effect without a rebuild/restart.
	mux.HandleFunc("/api/rules", func(w http.ResponseWriter, r *http.Request) {
		path := rulesFilePath(*rulesFile)
		standard := []ruleEntry{}
		local := subs.localRules()
		data, err := os.ReadFile(path)
		if err != nil {
			writeJSON(w, map[string]any{
				"device": devName, "source": path, "error": "读取标准清单失败：" + err.Error(),
				"standard": standard, "local": local, "missing": []string{}, "extra": []string{},
			})
			return
		}
		standard = parseRuleDoc(string(data))
		localSet := make(map[string]bool, len(local))
		for _, rule := range local {
			localSet[rule] = true
		}
		standardSet := make(map[string]bool, len(standard))
		var missing, extra []string
		for _, e := range standard {
			standardSet[e.Rule] = true
			if !localSet[e.Rule] {
				missing = append(missing, e.Rule)
			}
		}
		for _, rule := range local {
			if !standardSet[rule] {
				extra = append(extra, rule)
			}
		}
		writeJSON(w, map[string]any{
			"device": devName, "source": path,
			"standard": standard, "local": local, "missing": missing, "extra": extra,
		})
	})

	mux.HandleFunc("/api/aggregate", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		from, to := parseRange(q)
		dim := dimOrDefault(q.Get("dimension"))
		exclude := isTrue(q.Get("exclude_direct"))
		limit, _ := strconv.Atoi(q.Get("limit"))
		filters := parseFilters(q)
		res := queryFn(dim, filters, exclude, from, to, limit)
		writeJSON(w, map[string]any{
			"start": from, "end": to, "dimension": dim, "exclude_direct": exclude,
			"filters": filters,
			"upload":  res.up, "download": res.down, "total": res.up + res.down,
			"raw_upload": res.rawUp, "raw_download": res.rawDown, "raw_total": res.rawUp + res.rawDown,
			"truncated": res.truncated, "items": res.items,
		})
	})

	// /api/series 给面板柱状图用：按 step 秒返回固定长度的桶（空桶也返回，
	// 缺数据的时间段在图上就是一片空白，不会被连成一条假线）。
	// dim 非空时每根柱子再带上该维度的分段（进程 / 域名 / 规则 / 节点 / IP），
	// 面板按占比堆叠上色；时间桶维度不分段。
	mux.HandleFunc("/api/series", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		from, to := parseRange(q)
		stepReq, _ := strconv.ParseInt(q.Get("step"), 10, 64)
		step := seriesStep(stepReq, from, to)
		from = from / step * step // 对齐桶边界，和 SQL 里的 (ts - from) DIV step 一致
		exclude := isTrue(q.Get("exclude_direct"))
		dim := q.Get("dim")
		if seriesDimCol(dim) == "" {
			dim = ""
		}
		filters := parseFilters(q)
		n := int((to-from)/step) + 1
		pts, truncated, err := seriesFn(filters, exclude, from, to, step, n, dim)
		if err != nil {
			http.Error(w, "series: "+err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{
			"start": from, "end": to, "step": step, "buckets": n, "dim": dim,
			"exclude_direct": exclude,
			"truncated": truncated, "points": pts,
		})
	})

	mux.HandleFunc("/api/drill", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		from, to := parseRange(q)
		primary := dimOrDefault(q.Get("primary"))
		value := q.Get("value")
		secondary := dimOrDefault(q.Get("secondary"))
		exclude := isTrue(q.Get("exclude_direct"))
		limit, _ := strconv.Atoi(q.Get("limit"))
		filters := append(parseFilters(q), filter{Dim: primary, Vals: []string{value}})
		res := queryFn(secondary, filters, exclude, from, to, limit)
		writeJSON(w, map[string]any{
			"start": from, "end": to, "primary": primary, "value": value,
			"secondary": secondary, "exclude_direct": exclude,
			"upload": res.up, "download": res.down, "total": res.up + res.down,
			"raw_upload": res.rawUp, "raw_download": res.rawDown, "raw_total": res.rawUp + res.rawDown,
			"truncated": res.truncated, "items": res.items,
		})
	})

	mux.HandleFunc("/api/export", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		from, to := parseRange(q)
		dim := dimOrDefault(q.Get("dimension"))
		primary := q.Get("primary")
		value := q.Get("value")
		exclude := isTrue(q.Get("exclude_direct"))
		filters := parseFilters(q)
		if primary != "" && value != "" {
			filters = append(filters, filter{Dim: primary, Vals: []string{value}})
		}
		res := queryFn(dim, filters, exclude, from, to, 0)

		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="traffic-%s-%s.csv"`,
			dim, time.Now().Format("20060102-1504")))
		w.Write([]byte{0xEF, 0xBB, 0xBF})
		cw := csv.NewWriter(w)
		cw.Write([]string{"label", "upload_bytes", "download_bytes", "total_bytes",
			"raw_upload_bytes", "raw_download_bytes", "raw_total_bytes", "minutes"})
		for _, it := range res.items {
			cw.Write([]string{it.Label, strconv.FormatInt(it.Upload, 10), strconv.FormatInt(it.Download, 10),
				strconv.FormatInt(it.Total, 10), strconv.FormatInt(it.RawUpload, 10),
				strconv.FormatInt(it.RawDownload, 10), strconv.FormatInt(it.RawTotal, 10),
				strconv.Itoa(it.Minutes)})
		}
		cw.Flush()
	})

	log.Printf("clash-proc-monitor listening on http://%s/ (mihomo=%s, device=%s, poll=%s, flush=%s)",
		*listen, mi.base, devName, *interval, *flush)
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

// parseFilters reads f_device / f_sub / f_proc / ... query params. The same dim
// may repeat (f_device=a&f_device=b) and becomes one OR-ed filter.
func parseFilters(q map[string][]string) []filter {
	dims := []string{"device", "sub", "proc", "host", "rule", "chain", "ip", dimDay, dimWeek, dimMonth}
	out := make([]filter, 0, len(dims))
	for _, d := range dims {
		vals := make([]string, 0, len(q["f_"+d]))
		for _, v := range q["f_"+d] {
			if v != "" {
				vals = append(vals, v)
			}
		}
		if len(vals) > 0 {
			out = append(out, filter{Dim: d, Vals: vals})
		}
	}
	return out
}

func dimOrDefault(d string) string {
	if isBucket(d) {
		return d
	}
	if _, ok := columnOf[d]; ok {
		return d
	}
	return "host"
}

// ---- quota ----

// parseQuota parses "500GB" / "1.5TB" / "123456789" into bytes. Units are binary.
func parseQuota(s string) (int64, error) {
	s = strings.TrimSpace(strings.ToUpper(s))
	if s == "" {
		return 0, nil
	}
	mult := int64(1)
	for _, u := range []struct {
		suffix string
		mult   int64
	}{
		{"TB", 1 << 40}, {"GB", 1 << 30}, {"MB", 1 << 20}, {"KB", 1 << 10}, {"B", 1},
	} {
		if strings.HasSuffix(s, u.suffix) {
			s = strings.TrimSpace(strings.TrimSuffix(s, u.suffix))
			mult = u.mult
			break
		}
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || v < 0 {
		return 0, fmt.Errorf("bad quota %q", s)
	}
	return int64(v * float64(mult)), nil
}

// resetLocation 解析 -reset-tz：local / UTC / IANA 名称。
func resetLocation(name string) (*time.Location, error) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "", "local":
		return time.Local, nil
	case "utc":
		return time.UTC, nil
	default:
		return time.LoadLocation(strings.TrimSpace(name))
	}
}

// periodBounds 返回当前计费周期的起止（unix 秒）和上一个周期的起点。
// 周期按 loc 时区的每月 1 号 0 点切分，因为机场订阅也是那时重置。
func periodBounds(now time.Time, loc *time.Location) (start, end, prevStart int64) {
	y, m, _ := now.In(loc).Date()
	first := time.Date(y, m, 1, 0, 0, 0, 0, loc)
	return first.Unix(), now.Unix(), first.AddDate(0, -1, 0).Unix()
}

func isTrue(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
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
