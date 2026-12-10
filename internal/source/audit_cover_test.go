package source

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// codexNewer は session_meta の時刻で比べ、時刻がないか同じなら、ファイルの名前の後ろのほうを新しいとする。
func TestCodexNewer(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	for _, c := range []struct {
		a, b   codexHead
		pa, pb string
		want   bool
	}{
		{codexHead{start: f(200)}, codexHead{start: f(100)}, "a", "b", true},  // 時刻が新しい（名前は前でも）
		{codexHead{start: f(100)}, codexHead{start: f(200)}, "b", "a", false}, // 時刻が古い（名前は後ろでも）
		{codexHead{start: f(100)}, codexHead{start: f(100)}, "b", "a", true},  // 同じ時刻なら名前
		{codexHead{start: f(100)}, codexHead{start: f(100)}, "a", "b", false},
		{codexHead{}, codexHead{start: f(100)}, "b", "a", true}, // 片方に時刻がなければ名前
		{codexHead{start: f(100)}, codexHead{}, "a", "b", false},
		{codexHead{}, codexHead{}, "a", "a", false}, // 同じものは新しくない
	} {
		if got := codexNewer(c.a, c.pa, c.b, c.pb); got != c.want {
			t.Errorf("codexNewer(%v %s, %v %s) = %v, want %v", c.a.start, c.pa, c.b.start, c.pb, got, c.want)
		}
	}
}

// 同じファイルから 2 回巻き戻して、どちらのファイルもほかから指されていなければ、新しいほう（session_meta の時刻）だけを
// 前半とつないで読む。古いほうの巻き戻しは読まない。
func TestCodexChainsPicksNewerRevert(t *testing.T) {
	dir := t.TempDir()
	name := func(rollout string) string {
		p := filepath.Join(dir, "rollout-2026-09-30T01-00-00-t1_"+rollout+".jsonl")
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	orig, older, newer := name("ra"), name("rz"), name("rb") // 名前の順と時刻の順を逆にする
	f := func(v float64) *float64 { return &v }
	c := &Codex{heads: map[string]codexHead{
		orig:  {ok: true, id: "t1", start: f(100)},
		older: {ok: true, id: "t1", start: f(200), base: "ra", baseEnd: 5},
		newer: {ok: true, id: "t1", start: f(300), base: "ra", baseEnd: 3},
	}}
	for p, h := range c.heads {
		h.stamp = Stamp([]string{p})
		c.heads[p] = h
	}
	got := c.codexChains([]string{orig, older, newer})
	want := fmt.Sprint([][]codexSegment{{{path: orig, limit: 3}, {path: newer, limit: -1}}})
	if fmt.Sprint(got) != want {
		t.Errorf("chains = %v, want %v", got, want)
	}
	// 時刻が同じなら、名前の後ろのほう（rz）
	h := c.heads[newer]
	h.start = f(200)
	c.heads[newer] = h
	got = c.codexChains([]string{orig, older, newer})
	want = fmt.Sprint([][]codexSegment{{{path: orig, limit: 5}, {path: older, limit: -1}}})
	if fmt.Sprint(got) != want {
		t.Errorf("same time: chains = %v, want %v", got, want)
	}
}

// evict は、使っていない順（order の前から）に、ファイルの数と印の合計が上限に収まるまで捨てる。keep は捨てない。
func TestOriginEvict(t *testing.T) {
	fill := func(n, each int) *claudeOrigins {
		o := &claudeOrigins{sets: map[string]*originSet{}}
		for i := range n {
			k := fmt.Sprint("k", i)
			o.sets[k] = &originSet{n: each}
			o.order = append(o.order, k)
			o.total += each
		}
		return o
	}
	check := func(name string, o *claudeOrigins) {
		t.Helper()
		sum := 0
		for _, k := range o.order {
			s := o.sets[k]
			if s == nil {
				t.Fatalf("%s: %s is in order but not in sets", name, k)
			}
			sum += s.n
		}
		if len(o.sets) != len(o.order) || sum != o.total {
			t.Errorf("%s: %d sets, %d in order, total %d, sum %d", name, len(o.sets), len(o.order), o.total, sum)
		}
	}

	// 数が上限を超えた分だけ、古いほうから捨てる
	o := fill(maxOriginSets+3, 1)
	o.evict("k0") // いちばん古いものでも keep は残す
	check("count", o)
	if len(o.order) != maxOriginSets || o.order[0] != "k0" || o.sets["k1"] != nil || o.sets["k3"] != nil || o.sets["k4"] == nil {
		t.Errorf("count: kept %d, first %v", len(o.order), o.order[:3])
	}

	// 印の合計が上限を超えたら、数が上限より少なくても古いほうから捨てる
	each := maxCachedKeys / 4
	o = fill(6, each) // 6/4 の上限
	o.evict("k5")
	check("keys", o)
	if o.total > maxCachedKeys || len(o.order) != 4 || o.order[0] != "k2" || o.order[3] != "k5" {
		t.Errorf("keys: total %d (max %d), order %v", o.total, maxCachedKeys, o.order)
	}

	// 上限に収まっていれば何も捨てない
	o = fill(3, 1)
	o.evict("")
	check("under", o)
	if len(o.order) != 3 {
		t.Errorf("under: order %v", o.order)
	}

	// keep 1 つだけで上限を超えていても、keep は捨てずに止まる
	o = fill(2, maxCachedKeys)
	o.evict("k1")
	check("keep", o)
	if len(o.order) != 1 || o.order[0] != "k1" {
		t.Errorf("keep: order %v", o.order)
	}
}
