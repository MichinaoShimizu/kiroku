package core

import (
	"strings"
	"testing"
)

// 料金表の引き方: 版の印を除いて同じキーなら Exact、先頭一致だけなら Exact=false（画面の「Data sources」で知らせる）。
func TestPriceOfExactAndPrefix(t *testing.T) {
	cases := []struct {
		model, key string
		exact      bool
	}{
		{"claude-opus-5-5", "claude-opus-5-5", true},
		{"claude-haiku-4-5-20251001", "claude-haiku-4-5", true},
		{"claude-opus-4-20250514", "claude-opus-4", true},
		{"anthropic.claude-sonnet-4-5-20250929-v1:0", "claude-sonnet-4-5", true},
		{"us.anthropic.claude-sonnet-4-5-20250929-v1:0", "claude-sonnet-4-5", true},
		{"eu.anthropic.claude-opus-4-1-20250805-v1:0", "claude-opus-4-1", true},
		{"apac.anthropic.claude-haiku-4-5-20251001-v1:0", "claude-haiku-4-5", true},
		{"global.anthropic.claude-opus-5-5-v1", "claude-opus-5-5", true},
		{"claude-opus-4-5@20251101", "claude-opus-4-5", true},
		{"Claude-Sonnet-4.5", "claude-sonnet-4-5", true},
		{"claude-haiku-4-5-latest", "claude-haiku-4-5", true},
		{"claude-opus-4-6[1m]", "claude-opus-4-6", true},
		{"claude-haiku-5-5", "claude-haiku-5-5", true},
		// Fable・Mythos 5.2 は 5.1・5 のキーに当てない（5.1 と 5 も 5.2 に当てない）
		{"claude-fable-5-2", "claude-fable-5-2", true},
		{"claude-mythos-5-2-20261101", "claude-mythos-5-2", true},
		{"us.anthropic.claude-fable-5-2-v1:0", "claude-fable-5-2", true},
		{"claude-fable-5-1", "claude-fable-5-1", true},
		{"claude-mythos-5", "claude-mythos-5", true},
		{"claude-haiku-5-5-20261001", "claude-haiku-5-5", true},
		{"us.anthropic.claude-haiku-5-5-v1:0", "claude-haiku-5-5", true},
		// Opus・Sonnet 5.6 は 5 のキーに当てない（2026-12 に料金表に足すまでは、5 の料金で高く見積もっていた）
		{"claude-opus-5-6", "claude-opus-5-6", true},
		{"claude-sonnet-5-6-20261215", "claude-sonnet-5-6", true},
		{"us.anthropic.claude-opus-5-6-v1:0", "claude-opus-5-6", true},
		// 新しいモデルに近い名前の料金を当てたもの
		{"claude-opus-5-7", "claude-opus-5", false},
		{"claude-sonnet-4-9-20270101", "claude-sonnet-4", false},
		// OpenAI
		{"gpt-5.5", "gpt-5.5", true},
		{"gpt-5.3-codex", "gpt-5.3-codex", true},
		{"gpt-5.5-cyber", "gpt-5.5-cyber-preview", true}, // 前の名前（renamedIDs）。gpt-5.5 の料金にしない
		{"gpt-5.5-cyber-preview", "gpt-5.5-cyber-preview", true},
		{"gpt-6-cyber", "gpt-6-cyber", true},
		{"gpt-6.2-cyber", "gpt-6.2-cyber", true},
		{"gpt-5.6-cyber", "gpt-5.6-cyber", true},
		{"gpt-5.4-mini-2026-03-17", "gpt-5.4-mini", true},
		{"gpt-6.2-astra", "gpt-6.2-astra", true},
		{"gpt-6.2-sol", "gpt-6.2-sol", true},
		{"gpt-6.1-terra", "gpt-6.1-terra", true},
		{"gpt-6.1-sol", "gpt-6.1-sol", true}, // gpt-6.1-terra・gpt-6.2-sol を足しても変わらない
		{"gpt-6-astra", "gpt-6-astra", true},
		{"gpt-6.2-astra-law", "gpt-6.2-astra", false},
		{"gpt-5-codex", "gpt-5", false},
		{"gpt-5.2-codex", "gpt-5.2", false},
	}
	for _, c := range cases {
		p, ok := PriceOf(c.model)
		if !ok || p.Key != c.key || p.Exact != c.exact {
			t.Errorf("PriceOf(%q) = %q exact=%v ok=%v, want %q exact=%v", c.model, p.Key, p.Exact, ok, c.key, c.exact)
		}
	}
	// 区切りのない先頭一致や、別の版の番号には当てない
	for _, m := range []string{"gpt-5.7-sol", "gpt-50", "gpt-6.3-sol", "gpt-6.2", "claude-3-5-haiku-20241022", "claude-opus-45", "claude-haiku-5-55", "claude-haiku-5", "gpt-x", "", "anthropic."} {
		if p, ok := PriceOf(m); ok {
			t.Errorf("PriceOf(%q) = %q, want none", m, p.Key)
		}
	}
}

// gpt-5.5-cyber は 2026-11 の公式の表で gpt-5.5-cyber-preview になった。前の名前の履歴も同じ料金のまま（gpt-5.5 の料金にしない）。
func TestRenamedCyberKeepsPrice(t *testing.T) {
	want := [5]float64{12.5, 75, 12.5, 12.5, 1.25}
	for _, m := range []string{"gpt-5.5-cyber", "gpt-5.5-cyber-preview", "GPT-5.5-Cyber"} {
		if p, ok := PriceOf(m); !ok || p.Rates != want || p.Long != nil {
			t.Errorf("PriceOf(%q) = %+v, want %v", m, p, want)
		}
	}
	// ティアの表にはないので標準の料金（知らせる）
	if p, ok := PriceOfTier("gpt-5.5-cyber", TierFast); !ok || p.Rates != want || !p.StdRates {
		t.Errorf("Fast = %+v", p)
	}
}

// GPT-6.2 Astra・Sol の Ultrafast は list の料金（Standard の 6 倍）。期間限定の promotion（3 倍）は使わない。
func TestUltrafastListPrice(t *testing.T) {
	for _, c := range []struct {
		model string
		short [5]float64
		long  [5]float64
	}{
		{"gpt-6.2-astra", [5]float64{48, 240, 60, 60, 2.4}, [5]float64{96, 360, 120, 120, 4.8}},
		{"gpt-6.2-sol", [5]float64{12, 60, 15, 15, 0.6}, [5]float64{24, 90, 30, 30, 1.2}},
	} {
		p, ok := PriceOfTier(c.model, TierUltrafast)
		if !ok || p.StdRates || p.Rates != c.short || p.Long == nil || *p.Long != c.long {
			t.Errorf("%s Ultrafast = %+v", c.model, p)
		}
		std, _ := PriceOf(c.model)
		for i := range c.short {
			if !near(c.short[i], 6*std.Rates[i]) {
				t.Errorf("%s Ultrafast[%d] = %v, not 6x %v", c.model, i, c.short[i], std.Rates[i])
			}
		}
	}
}

// --prices で足した Prices のキーは、同じ名前の OpenAI の料金より優先する（長いコンテキストの料金も使わない）。
func TestPriceOfOverrideWins(t *testing.T) {
	old, had := Prices["gpt-5.5"]
	Prices["gpt-5.5"] = [5]float64{1, 2, 3, 4, 5}
	defer func() {
		if had {
			Prices["gpt-5.5"] = old
		} else {
			delete(Prices, "gpt-5.5")
		}
	}()
	p, ok := PriceOf("gpt-5.5")
	if !ok || p.Rates[0] != 1 || p.Long != nil {
		t.Errorf("PriceOf = %+v", p)
	}
}

// Codex のトークン（In はキャッシュなしの入力、CR はキャッシュ済み入力、CW はキャッシュ書き込み）に OpenAI の料金をかける。
// 1 回の応答の入力が 272K を超えたら、その応答の全部を長いコンテキストの料金にする。
func TestCostOfRequestLongContext(t *testing.T) {
	short := Tokens{In: 100_000, CR: 100_000, CW: 50_000, Out: 10_000}
	c, ok := requestCost("gpt-5.5", short)
	// 0.1M*5 + 0.1M*0.5 + 0.05M*5（gpt-5.5 は書き込みの料金がないので入力と同じ）+ 0.01M*30
	if want := 0.5 + 0.05 + 0.25 + 0.3; !ok || !near(c, want) {
		t.Errorf("short = %v, want %v", c, want)
	}
	long := Tokens{In: 200_000, CR: 100_000, Out: 10_000}
	c, _ = requestCost("gpt-5.5", long)
	if want := 0.2*10 + 0.1*1 + 0.01*45; !near(c, want) {
		t.Errorf("long = %v, want %v", c, want)
	}
	// CostOf（何回分かの合計かもしれないもの）は短いコンテキストの料金のまま
	c, _ = CostOf("gpt-5.5", long)
	if want := 0.2*5 + 0.1*0.5 + 0.01*30; !near(c, want) {
		t.Errorf("CostOf = %v, want %v", c, want)
	}
	// 長いコンテキストの料金がないモデルは境目を超えても同じ
	c, _ = requestCost("gpt-5.4-mini", long)
	if want := 0.2*0.75 + 0.1*0.075 + 0.01*4.5; !near(c, want) {
		t.Errorf("gpt-5.4-mini = %v, want %v", c, want)
	}
	c, _ = requestCost("gpt-6-sol", Tokens{In: 1_000_000, CW: 1_000_000, CR: 1_000_000, Out: 1_000_000})
	if want := 4.0 + 5 + 0.4 + 15; !near(c, want) {
		t.Errorf("gpt-6-sol long = %v, want %v", c, want)
	}
}

// Sonnet 5.5 のキャッシュ読み込みは入力の 0.05 倍（$0.10）。
func TestSonnet55CacheRead(t *testing.T) {
	c, ok := CostOf("claude-sonnet-5-5", Tokens{CR: 1_000_000})
	if !ok || !near(c, 0.10) {
		t.Errorf("Sonnet 5.5 cache read = %v, want 0.10", c)
	}
}

// Haiku 5.5 は、1 回の応答のプロンプト（入力 + キャッシュの書き込み + 読み込み）が 100K を超えると、その応答の全部が高い料金になる。
// Haiku 4.5 は境目がなく、いつも同じ料金。
func TestHaiku55PromptTiers(t *testing.T) {
	// 40K + 30K + 20K + 10K = 100K ちょうどは安い料金
	at := Tokens{In: 40_000, CW: 30_000, CW1h: 20_000, CR: 10_000, Out: 10_000}
	c, ok := requestCost("claude-haiku-5-5", at)
	if want := (40_000*0.10 + 30_000*0.125 + 20_000*0.20 + 10_000*0.01 + 10_000*0.50) / 1e6; !ok || !near(c, want) {
		t.Errorf("100K = %v, want %v", c, want)
	}
	// 入力は 1K でも、キャッシュの読み込みを足して 100K を超えれば高い料金
	over := Tokens{In: 1_000, CR: 100_000, Out: 10_000}
	c, _ = requestCost("claude-haiku-5-5-20261001", over)
	if want := (1_000*0.50 + 100_000*0.05 + 10_000*2.50) / 1e6; !near(c, want) {
		t.Errorf("over 100K = %v, want %v", c, want)
	}
	all := Tokens{In: 1e6, CW: 1e6, CW1h: 1e6, CR: 1e6, Out: 1e6}
	c, _ = requestCost("claude-haiku-5-5", all)
	if want := 0.50 + 0.625 + 1 + 0.05 + 2.50; !near(c, want) {
		t.Errorf("long = %v, want %v", c, want)
	}
	// 何回分かの合計かもしれないもの（CostOf）は安い料金のまま
	c, _ = CostOf("claude-haiku-5-5", all)
	if want := 0.10 + 0.125 + 0.20 + 0.01 + 0.50; !near(c, want) {
		t.Errorf("CostOf = %v, want %v", c, want)
	}
	c, _ = requestCost("claude-haiku-4-5", all)
	if want := 1 + 1.25 + 2 + 0.10 + 5.0; !near(c, want) {
		t.Errorf("Haiku 4.5 = %v, want %v", c, want)
	}
}

// Claude Code の応答（メッセージ ID ごとにまとめたもの）は 1 回分なので、Haiku 5.5 の 100K 超えの料金が当たる。
func TestUsageHaiku55LongPrompt(t *testing.T) {
	u := NewUsage()
	u.Add("m1", nil, "claude-haiku-5-5-20261001", map[string]any{"input_tokens": 10.0, "cache_read_input_tokens": 50_000.0, "output_tokens": 100.0})
	u.Add("m1", nil, "claude-haiku-5-5-20261001", map[string]any{"input_tokens": 10.0, "cache_read_input_tokens": 150_000.0, "output_tokens": 1000.0})
	u.Add("m2", nil, "claude-haiku-5-5-20261001", map[string]any{"input_tokens": 1000.0, "output_tokens": 1000.0})
	evs := u.Events()
	if len(evs) != 2 || evs[0].Cost == nil || evs[1].Cost == nil {
		t.Fatalf("events = %+v", evs)
	}
	if want := (10*0.50 + 150_000*0.05 + 1000*2.50) / 1e6; !near(*evs[0].Cost, want) {
		t.Errorf("m1 = %v, want %v", *evs[0].Cost, want)
	}
	if want := (1000*0.10 + 1000*0.50) / 1e6; !near(*evs[1].Cost, want) {
		t.Errorf("m2 = %v, want %v", *evs[1].Cost, want)
	}
}

func near(a, b float64) bool { return a-b < 1e-9 && b-a < 1e-9 }

// サービスティア: PriceOf と同じキー（先頭一致の規則も同じ）で OpenAITiers を引く。ティアの表にないモデルは標準の料金（StdRates）、
// ティアに長いコンテキストの料金がなければ標準の長いコンテキストの料金（StdLong）。
func TestPriceOfTier(t *testing.T) {
	cases := []struct {
		model, tier, key string
		rates            [5]float64
		long             *[5]float64
		exact, stdRates  bool
		stdLong          bool
	}{
		{"gpt-6-sol", TierFast, "gpt-6-sol", [5]float64{4, 20, 5, 5, 0.4}, &[5]float64{8, 30, 10, 10, 0.8}, true, false, false},
		{"gpt-6-luna", TierFast, "gpt-6-luna", [5]float64{0.2, 1, 0.25, 0.25, 0.02}, &[5]float64{0.4, 1.5, 0.5, 0.5, 0.04}, true, false, false},
		{"gpt-6-astra", TierUltrafast, "gpt-6-astra", [5]float64{60, 300, 75, 75, 6}, &[5]float64{120, 450, 150, 150, 12}, true, false, false},
		{"gpt-6.1-sol", TierFlex, "gpt-6.1-sol", [5]float64{1, 5, 1.25, 1.25, 0.05}, &[5]float64{2, 7.5, 2.5, 2.5, 0.1}, true, false, false},
		{"gpt-5.3-codex", TierFast, "gpt-5.3-codex", [5]float64{3.5, 28, 3.5, 3.5, 0.35}, nil, true, false, false},
		// 先頭一致の規則は PriceOf と同じ（gpt-5-codex は gpt-5 の Fast の料金。Exact ではない）
		{"gpt-5-codex", TierFast, "gpt-5", [5]float64{2.5, 20, 2.5, 2.5, 0.25}, nil, false, false, false},
		{"gpt-5.4-mini-2026-03-17", TierFlex, "gpt-5.4-mini", [5]float64{0.375, 2.25, 0.375, 0.375, 0.0375}, nil, true, false, false},
		// Fast の gpt-5.5 は長いコンテキストの料金が公式にない: 短いのは Fast、長いのは標準の料金
		{"gpt-5.5", TierFast, "gpt-5.5", [5]float64{12.5, 75, 12.5, 12.5, 1.25}, &[5]float64{10, 45, 10, 10, 1}, true, false, true},
		// Ultrafast の表にない gpt-6-sol、Fast の表にない gpt-5.5-pro・gpt-5-nano は標準の料金
		{"gpt-6-sol", TierUltrafast, "gpt-6-sol", [5]float64{2, 10, 2.5, 2.5, 0.2}, &[5]float64{4, 15, 5, 5, 0.4}, true, true, true},
		{"gpt-5.5-pro", TierFast, "gpt-5.5-pro", [5]float64{30, 180, 30, 30, 30}, &[5]float64{60, 270, 60, 60, 60}, true, true, true},
		{"gpt-5-nano", TierFast, "gpt-5-nano", [5]float64{0.05, 0.4, 0.05, 0.05, 0.005}, nil, true, true, false},
		// 知らない名前のティアも標準の料金で、印を付ける
		{"gpt-6-sol", "scale", "gpt-6-sol", [5]float64{2, 10, 2.5, 2.5, 0.2}, &[5]float64{4, 15, 5, 5, 0.4}, true, true, true},
		// Standard と、Claude（ティアはない）
		{"gpt-6-sol", "", "gpt-6-sol", [5]float64{2, 10, 2.5, 2.5, 0.2}, &[5]float64{4, 15, 5, 5, 0.4}, true, false, false},
		{"claude-opus-5-5", TierFast, "claude-opus-5-5", [5]float64{4, 20, 5, 8, 0.20}, nil, true, false, false},
	}
	for _, c := range cases {
		p, ok := PriceOfTier(c.model, c.tier)
		if !ok || p.Key != c.key || p.Rates != c.rates || p.Exact != c.exact || p.StdRates != c.stdRates || p.StdLong != c.stdLong ||
			(p.Long == nil) != (c.long == nil) || p.Long != nil && *p.Long != *c.long {
			t.Errorf("PriceOfTier(%q, %q) = %+v (long %v) ok=%v", c.model, c.tier, p, p.Long, ok)
		}
	}
	// 料金表にないモデル（Daybreak・codex-auto-review）はティアによらず料金なし
	for _, m := range []string{"gpt-daybreak-1-latest", "codex-auto-review"} {
		if _, ok := PriceOfTier(m, TierFast); ok {
			t.Errorf("PriceOfTier(%q) は料金なし", m)
		}
	}
}

// --prices で上書きしたモデルは、どのティアでもその料金（標準の料金とはみなさない）。
func TestPriceOfTierOverride(t *testing.T) {
	Prices["gpt-6-sol"] = [5]float64{1, 2, 3, 4, 5}
	defer delete(Prices, "gpt-6-sol")
	p, ok := PriceOfTier("gpt-6-sol", TierFast)
	if !ok || p.Rates != [5]float64{1, 2, 3, 4, 5} || p.Long != nil || p.StdRates {
		t.Errorf("PriceOfTier = %+v", p)
	}
}

// 1 回の応答のコスト: ティアの料金で、入力が 272K を超えたら長いコンテキストの料金。std はティアの料金がなかったか。
func TestEventCostTier(t *testing.T) {
	short := Tokens{In: 100_000, CR: 100_000, Out: 10_000}
	long := Tokens{In: 100_000, CW: 300_000, CR: 600_000, Out: 100_000}
	cases := []struct {
		model, tier string
		u           Tokens
		cost        float64
		std         bool
	}{
		{"gpt-6-sol", TierFast, short, 0.4 + 0.04 + 0.2, false},
		{"gpt-6-sol", TierFast, long, 0.8 + 3 + 0.48 + 3, false},
		{"gpt-6-sol", "", short, 0.2 + 0.02 + 0.1, false},
		{"gpt-5.5", TierFast, short, 1.25 + 0.125 + 0.75, false},
		{"gpt-5.5", TierFast, long, 1 + 3 + 0.6 + 4.5, true}, // 長いコンテキストの Fast の料金はない（標準の長いコンテキストの料金）
		{"gpt-6-sol", TierUltrafast, short, 0.2 + 0.02 + 0.1, true},
	}
	for _, c := range cases {
		got, ok, std := EventCostTier(Event{Model: c.model, Tier: c.tier, U: c.u, Req: true})
		if !ok || Round(got, 6) != Round(c.cost, 6) || std != c.std {
			t.Errorf("EventCostTier(%s, %q, %+v) = %v std=%v, want %v std=%v", c.model, c.tier, c.u, got, std, c.cost, c.std)
		}
	}
	// 応答 1 回分と分からない（Req が false）ときは短いコンテキストの料金
	if got, _, _ := EventCostTier(Event{Model: "gpt-6-sol", Tier: TierFast, U: long}); Round(got, 6) != Round(0.4+1.5+0.24+2, 6) {
		t.Errorf("Req=false: %v", got)
	}
}

func TestServiceTier(t *testing.T) {
	for in, want := range map[string]string{"priority": TierFast, "fast": TierFast, " Priority ": TierFast, "ultrafast": TierUltrafast, "flex": TierFlex,
		"": "", "default": "", "scale": "scale", "<b>x</b>": "", "9x": "", strings.Repeat("a", 33): ""} {
		if got := ServiceTier(in); got != want {
			t.Errorf("ServiceTier(%q) = %q, want %q", in, got, want)
		}
	}
	if TierName(TierFast) != "Fast" || TierName("") != "Standard" || TierName(TierUltrafast) != "Ultrafast" || TierName("scale") != "scale" {
		t.Error("TierName")
	}
}

// requestCost は、u が応答 1 回分のときの目安コスト（EventCostTier と同じ。ティアは Standard）。
func requestCost(model string, u Tokens) (float64, bool) {
	c, ok, _ := EventCostTier(Event{Model: model, U: u, Req: true})
	return c, ok
}

// 公式のページから消えたモデル（OpenAIRetired）は、最後に公開された料金のまま。昔の gpt-5 の Codex のセッション
// （先頭一致で gpt-5 に当たる gpt-5-codex も）の推定費用が消えないように。新しい gpt-6.3-astra には料金がある
func TestRetiredOpenAIModelsKeepPrices(t *testing.T) {
	for _, m := range []string{"gpt-5", "gpt-5-codex", "gpt-5-mini", "gpt-5-nano", "gpt-5-pro"} {
		if _, ok := PriceOf(m); !ok {
			t.Errorf("PriceOf(%q): no price", m)
		}
	}
	if p, ok := PriceOf("gpt-5-codex"); !ok || p.Rates != OpenAIPrices["gpt-5"] {
		t.Errorf("gpt-5-codex = %+v, want the gpt-5 price", p)
	}
	if p, ok := PriceOf("gpt-6.3-astra"); !ok || p.Rates != [5]float64{8, 40, 10, 10, 0.4} || p.Long == nil {
		t.Errorf("gpt-6.3-astra = %+v", p)
	}
	if p, ok := PriceOfTier("gpt-6.3-astra", TierFast); !ok || p.StdRates || p.Rates != [5]float64{16, 80, 20, 20, 0.8} {
		t.Errorf("gpt-6.3-astra Fast = %+v", p)
	}
}
