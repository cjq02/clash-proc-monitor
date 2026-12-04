package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAggregateWeighted(t *testing.T) {
	rows := []row{
		{Minute: 60, Chain: "节点-倍率:2", Up: 100, Down: 200},
		{Minute: 60, Chain: "节点-倍率:0.5", Up: 100, Down: 100},
		{Minute: 60, Chain: "DIRECT", Up: 10, Down: 10},
	}
	byChain := func(items []aggItem) map[string]int64 {
		out := map[string]int64{}
		for _, it := range items {
			out[it.Label] = it.Total
		}
		return out
	}

	raw := byChain(aggregate(rows, "chain", nil, false))
	if raw["节点-倍率:2"] != 300 || raw["节点-倍率:0.5"] != 200 || raw["DIRECT"] != 20 {
		t.Fatalf("raw totals wrong: %v", raw)
	}

	weighted := byChain(aggregate(rows, "chain", nil, true))
	if weighted["节点-倍率:2"] != 600 || weighted["节点-倍率:0.5"] != 100 || weighted["DIRECT"] != 20 {
		t.Fatalf("weighted totals wrong: %v", weighted)
	}

	if up, down := sumRows(rows, true); up != 260 || down != 460 {
		t.Fatalf("sumRows weighted = %d/%d, want 260/460", up, down)
	}
}

func TestAggregateHostProcs(t *testing.T) {
	rows := []row{
		{Host: "a.example.com", Proc: "msedge.exe", Up: 10, Down: 20},
		{Host: "a.example.com", Proc: "Code.exe", Up: 30, Down: 40},
		{Host: "a.example.com", Proc: "", Up: 1, Down: 2},
		{Host: "b.example.com", Proc: "curl.exe", Up: 5, Down: 5},
	}
	items := aggregate(rows, "host", nil, false)
	byHost := map[string][]string{}
	for _, it := range items {
		byHost[it.Label] = it.Procs
	}
	// 按流量降序：Code.exe 70 > msedge.exe 30 > (empty) 3
	want := []string{"Code.exe", "msedge.exe", "(empty)"}
	if got := byHost["a.example.com"]; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("procs for a.example.com = %v, want %v", got, want)
	}
	if got := byHost["b.example.com"]; fmt.Sprint(got) != fmt.Sprint([]string{"curl.exe"}) {
		t.Fatalf("procs for b.example.com = %v", got)
	}
	// 进程维度反过来带域名列表：msedge 30 + (empty) 3 > curl 10
	procs := aggregate(rows, "proc", nil, false)
	byProc := map[string][]string{}
	for _, it := range procs {
		byProc[it.Label] = it.Hosts
	}
	if got := byProc["msedge.exe"]; fmt.Sprint(got) != fmt.Sprint([]string{"a.example.com"}) {
		t.Fatalf("hosts for msedge.exe = %v", got)
	}
	if got := byProc["(empty)"]; fmt.Sprint(got) != fmt.Sprint([]string{"a.example.com"}) {
		t.Fatalf("hosts for (empty) = %v", got)
	}
	// 两边都不带对方的列表
	if len(procs[0].Procs) != 0 || len(items[0].Hosts) != 0 {
		t.Fatalf("cross fields should be empty: procs=%v hosts=%v", procs[0].Procs, items[0].Hosts)
	}
}

func TestBucketLabel(t *testing.T) {
	// 2026-11-27 是周五，属于 ISO 第 48 周
	ts := time.Date(2026, 11, 27, 10, 30, 0, 0, time.Local).Unix()
	for _, c := range []struct{ dim, want string }{
		{dimDay, "2026-11-27"},
		{dimWeek, "2026-W48"},
		{dimMonth, "2026-11"},
	} {
		if got := bucketLabel(ts, c.dim); got != c.want {
			t.Errorf("bucketLabel(%q) = %q, want %q", c.dim, got, c.want)
		}
	}
	// ISO 周年边界：2026 有 53 周，2027-01-01 仍属于 2026-W53（和 MySQL 的 %x-W%v 一致）
	ny := time.Date(2027, 1, 1, 0, 0, 0, 0, time.Local).Unix()
	if got := bucketLabel(ny, dimWeek); got != "2026-W53" {
		t.Errorf("bucketLabel 跨年周 = %q, want 2026-W53", got)
	}
}

func TestParseQuota(t *testing.T) {
	for _, c := range []struct {
		in   string
		want int64
	}{
		{"", 0},
		{"500GB", 500 << 30},
		{"1.5tb", 3 << 39},
		{"500 GB", 500 << 30},
		{"123456789", 123456789},
		{"2MB", 2 << 20},
	} {
		got, err := parseQuota(c.in)
		if err != nil || got != c.want {
			t.Errorf("parseQuota(%q) = %d, %v; want %d", c.in, got, err, c.want)
		}
	}
	if _, err := parseQuota("abc"); err == nil {
		t.Error("parseQuota(abc) 应该报错")
	}
}

func TestPeriodBounds(t *testing.T) {
	cst := time.FixedZone("UTC+8", 8*3600)
	now := time.Date(2026, 11, 30, 12, 34, 0, 0, cst)
	start, end, prev := periodBounds(now, cst)
	if want := time.Date(2026, 11, 1, 0, 0, 0, 0, cst).Unix(); start != want {
		t.Errorf("start = %d, want %d", start, want)
	}
	if want := now.Unix(); end != want {
		t.Errorf("end = %d, want %d", end, want)
	}
	if want := time.Date(2026, 10, 1, 0, 0, 0, 0, cst).Unix(); prev != want {
		t.Errorf("prevStart = %d, want %d", prev, want)
	}

	// 同一时刻，UTC 的月界比北京时间（+08）晚 8 小时
	uStart, _, _ := periodBounds(now, time.UTC)
	if uStart != start+8*3600 {
		t.Errorf("UTC start = %d, want %d", uStart, start+8*3600)
	}
}

func TestIngestPrimesBaseline(t *testing.T) {
	a := newAggregator(time.Hour)
	first := []conn{{ID: "c1", Upload: 1000, Download: 2000, Metadata: metadata{Process: "p", Host: "h"}}}
	a.ingest(first, "dev", "sub")
	if rows := a.takeDirty(); len(rows) != 0 {
		t.Fatalf("启动首轮不应计数，却写入了 %d 行", len(rows))
	}

	second := []conn{{ID: "c1", Upload: 1500, Download: 2600, Metadata: metadata{Process: "p", Host: "h"}}}
	a.ingest(second, "dev", "sub")
	rows := a.takeDirty()
	if len(rows) != 1 || rows[0].Up != 500 || rows[0].Down != 600 {
		t.Fatalf("增量应为 500/600，得到 %+v", rows)
	}
}

func TestSeriesStep(t *testing.T) {
	from, to := int64(1_800_000_000), int64(1_800_000_000)+3600
	if got := seriesStep(0, from, to); got != 300 {
		t.Errorf("默认粒度 = %d, want 300", got)
	}
	if got := seriesStep(30, from, to); got != 60 {
		t.Errorf("小于 1 分钟要抬到 60，得到 %d", got)
	}
	if got := seriesStep(90, from, to); got != 60 {
		t.Errorf("90 秒要对齐到整分钟，得到 %d", got)
	}
	// 30 天用 1 分钟会被放大到不超过 maxSeriesBuckets 根
	month := seriesStep(60, from, from+30*86400)
	if n := 30 * 86400 / month; n > maxSeriesBuckets {
		t.Errorf("30 天粒度 %d 会产生 %d 根柱，超过上限 %d", month, n, maxSeriesBuckets)
	}
	if got := seriesStep(10*86400, from, to); got != maxSeriesStep {
		t.Errorf("粒度上限 = %d, want %d", got, maxSeriesStep)
	}
}

func TestFoldSeries(t *testing.T) {
	const from = int64(1_800_000_000)
	rows := []row{
		{Minute: from, Chain: "节点-倍率:2", Up: 100, Down: 200},
		{Minute: from + 120, Chain: "DIRECT", Up: 10, Down: 20},
		{Minute: from + 240, Chain: "节点-倍率:1", Up: 1, Down: 2},
		{Minute: from + 3600, Chain: "节点-倍率:1", Up: 9, Down: 9}, // 落在桶外，丢弃
	}
	pts := foldSeries(rows, nil, false, false, from, 120, 3, "")
	if len(pts) != 3 {
		t.Fatalf("点数 = %d, want 3", len(pts))
	}
	if pts[0].TS != from || pts[1].TS != from+120 || pts[2].TS != from+240 {
		t.Errorf("时间戳不对: %+v", pts)
	}
	// 桶 0：代理 100/200，桶 1：直连 10/20（直连不算 proxy），桶 2：代理 1/2
	if pts[0].Up != 100 || pts[0].ProxyUp != 100 || pts[1].Up != 10 || pts[1].ProxyUp != 0 || pts[2].Up != 1 {
		t.Errorf("分桶结果不对: %+v", pts)
	}

	// 仅代理：直连那个桶应该变空
	only := foldSeries(rows, nil, true, false, from, 120, 3, "")
	if only[1].Up != 0 {
		t.Errorf("exclude_direct 没生效: %+v", only[1])
	}

	// 倍率折算：桶 0 的 100/200 乘 2
	weighted := foldSeries(rows, nil, false, true, from, 120, 3, "")
	if weighted[0].Up != 200 || weighted[0].Down != 400 {
		t.Errorf("倍率没乘上: %+v", weighted[0])
	}

	// 过滤器：只看 DIRECT
	filtered := foldSeries(rows, []filter{{Dim: "chain", Vals: []string{"DIRECT"}}}, false, false, from, 120, 3, "")
	if filtered[0].Up != 0 || filtered[1].Up != 10 {
		t.Errorf("过滤没生效: %+v", filtered)
	}
}

// 分段：top N 原样保留，剩下的合并成「其他」，各段之和必须等于柱子的总量。
func TestFoldSeriesSegs(t *testing.T) {
	const from = int64(1_800_000_000)
	var rows []row
	for i := 0; i < 12; i++ {
		up := int64(1)
		if i < maxSeriesSegs {
			up = int64(1000 - i*10)
		}
		rows = append(rows, row{Minute: from, Proc: fmt.Sprintf("p%02d", i), Up: up})
	}
	pts := foldSeries(rows, nil, false, false, from, 60, 1, "proc")
	if len(pts) != 1 {
		t.Fatalf("点数 = %d, want 1", len(pts))
	}
	segs := pts[0].Segs
	if len(segs) != maxSeriesSegs+1 {
		t.Fatalf("段数 = %d, want %d（top %d + 其他）", len(segs), maxSeriesSegs+1, maxSeriesSegs)
	}
	var sum int64
	for i, s := range segs {
		sum += s.Up + s.Down
		if s.Label == seriesOtherSeg && i != len(segs)-1 {
			t.Errorf("「其他」应该排在最后，实际在第 %d 段", i)
		}
		if i > 0 {
			prev, cur := segs[i-1].Up+segs[i-1].Down, s.Up+s.Down
			if prev < cur {
				t.Errorf("分段没按流量降序：第 %d 段 %d < 第 %d 段 %d", i-1, prev, i, cur)
			}
		}
	}
	if sum != pts[0].Up+pts[0].Down {
		t.Errorf("分段之和 %d != 柱高 %d", sum, pts[0].Up+pts[0].Down)
	}
	if got := segs[len(segs)-1].Up; got != 4 { // 后面 4 个各 1 字节
		t.Errorf("「其他」= %d, want 4", got)
	}

	// 不分段时不能带 segs
	if plain := foldSeries(rows, nil, false, false, from, 60, 1, ""); len(plain[0].Segs) != 0 {
		t.Errorf("dim 为空却下发了 %d 段", len(plain[0].Segs))
	}
}

func TestMultiplierOf(t *testing.T) {
	cases := []struct {
		chain string
		want  float64
	}{
		{"新加坡-PRO-FW-SG1-流量倍率:1", 1},
		{"香港 01-倍率:2", 2},
		{"日本-倍率：0.5", 0.5},
		{"倍率: 1.5", 1.5},
		{"倍率 3", 3},
		{"DIRECT", 1},
		{"", 1},
		{"节点没有倍率标记", 1},
		{"倍率:0", 1},
		{"倍率:abc", 1},
	}
	for _, c := range cases {
		if got := multiplierOf(c.chain); got != c.want {
			t.Errorf("multiplierOf(%q) = %v, want %v", c.chain, got, c.want)
		}
	}
}

func TestEnvName(t *testing.T) {
	cases := map[string]string{
		"mysql-dsn": "CPM_MYSQL_DSN",
		"sub-file":  "CPM_SUB_FILE",
		"listen":    "CPM_LISTEN",
		"reset-tz":  "CPM_RESET_TZ",
	}
	for flagName, want := range cases {
		if got := envName(flagName); got != want {
			t.Errorf("envName(%q) = %q, want %q", flagName, got, want)
		}
	}
}

func TestLoadEnvFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".env")
	body := "" +
		"# comment\n" +
		"\n" +
		"CPM_TEST_PLAIN=hello\n" +
		"export CPM_TEST_EXPORT=world\n" +
		"CPM_TEST_QUOTED=\"a b\"\n" +
		"CPM_TEST_SINGLE='c&d'\n" +
		"CPM_TEST_KEEP=from-file\n" +
		"bad line without equals\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CPM_TEST_KEEP", "from-env")

	n, err := loadEnvFile(path)
	if err != nil {
		t.Fatalf("loadEnvFile: %v", err)
	}
	if n != 4 { // KEEP is skipped because the variable already exists
		t.Errorf("set %d vars, want 4", n)
	}
	want := map[string]string{
		"CPM_TEST_PLAIN":  "hello",
		"CPM_TEST_EXPORT": "world",
		"CPM_TEST_QUOTED": "a b",
		"CPM_TEST_SINGLE": "c&d",
		"CPM_TEST_KEEP":   "from-env",
	}
	for k, v := range want {
		if got := os.Getenv(k); got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
		t.Cleanup(func() { os.Unsetenv(k) })
	}

	missing, err := loadEnvFile(filepath.Join(dir, "nope.env"))
	if err != nil || missing != 0 {
		t.Errorf("missing file: n=%d err=%v, want 0/nil", missing, err)
	}
}

func TestParseProfiles(t *testing.T) {
	const yaml = `# Profiles Config for Clash Verge

current: R4YVSd88lG4g
items:
- uid: Merge
  type: merge
  name: null
  file: Merge.yaml
  updated: 1758719888
- uid: R4YVSd88lG4g
  type: remote
  name: trojanflare
  desc: ''
  url: https://example.com/sub
  selected:
  - name: GLOBAL
    now: DIRECT
  extra:
    upload: 0
    download: 241547792
    total: 107577494524
    expire: 1898726400
  updated: 1796100950
  option:
    allow_auto_update: true
- uid: Rgkrxen3wgsv
  type: remote
  name: xsus
  extra:
    upload: 7098583209
    download: 40710379829
    total: 201863462912
    expire: 0
  updated: 1796106244
`
	cur, byUID, byName := parseProfiles(yaml)
	if cur != "R4YVSd88lG4g" {
		t.Errorf("current = %q", cur)
	}
	got, ok := byUID[cur]
	if !ok || got.name != "trojanflare" {
		t.Fatalf("current item = %+v, ok=%v", got, ok)
	}
	if got.total != 107577494524 || got.used() != 241547792 || got.expire != 1898726400 || got.updated != 1796100950 {
		t.Errorf("trojanflare info = %+v", got)
	}
	xsus := byName["xsus"]
	if xsus.total != 201863462912 || xsus.used() != 47808963038 || xsus.updated != 1796106244 {
		t.Errorf("xsus info = %+v", xsus)
	}

	// subResolver: 按名字查另一个订阅，空名字取当前
	dir := t.TempDir()
	path := filepath.Join(dir, "profiles.yaml")
	if err := os.WriteFile(path, []byte(yaml), 0600); err != nil {
		t.Fatal(err)
	}
	s := &subResolver{path: path}
	if name := s.get(); name != "trojanflare" {
		t.Errorf("get() = %q, want trojanflare", name)
	}
	if i := s.info("xsus"); i.total != 201863462912 {
		t.Errorf("info(xsus).total = %d", i.total)
	}
	if i := s.info(""); i.total != 107577494524 {
		t.Errorf("info(\"\").total = %d", i.total)
	}
}

func TestFetchSubUserinfo(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("subscription-userinfo",
			"upload=12; download=34; used=46; total=107577494524; expire=1898726400")
		w.Write([]byte("proxies: []\n"))
	}))
	defer srv.Close()
	got, err := fetchSubUserinfo(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if got.total != 107577494524 || got.used() != 46 || got.expire != 1898726400 || !got.live || got.updated == 0 {
		t.Errorf("parsed = %+v", got)
	}

	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("no header here"))
	}))
	defer bad.Close()
	if _, err := fetchSubUserinfo(bad.URL); err == nil {
		t.Error("missing subscription-userinfo should be an error")
	}
}

func TestSubResolverLiveOverride(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("subscription-userinfo", "upload=0; download=999; total=107577494524")
		w.Write([]byte("proxies: []\n"))
	}))
	defer srv.Close()
	yaml := fmt.Sprintf(`current: abc
items:
- uid: abc
  type: remote
  name: trojanflare
  url: %s
  extra:
    upload: 0
    download: 111
    total: 107577494524
  updated: 1000
`, srv.URL)
	path := filepath.Join(t.TempDir(), "profiles.yaml")
	if err := os.WriteFile(path, []byte(yaml), 0600); err != nil {
		t.Fatal(err)
	}
	s := &subResolver{path: path}
	s.pollLive()
	for _, name := range []string{"", "trojanflare"} {
		i := s.info(name)
		if i.used() != 999 || !i.live {
			t.Errorf("info(%q) = %+v, want live used=999", name, i)
		}
	}
	// YAML 重读不能把实时值打回旧值
	s.at = time.Time{}
	if i := s.info(""); i.used() != 999 {
		t.Errorf("after refresh used = %d, want 999", i.used())
	}
}
