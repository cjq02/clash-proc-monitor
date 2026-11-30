package main

import (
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
