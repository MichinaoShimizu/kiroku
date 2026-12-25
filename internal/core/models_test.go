package core

import "testing"

// 料金表のどのキーにも系列とラインナップの位置が付き（新しい系列を料金表に足したら、modelFamilies にも足す）、
// 系列ごとに最新の版が 1 つだけ Current になる。
func TestModelCatalog(t *testing.T) {
	cat := ModelCatalog()
	seen := map[string]bool{}
	cur := map[string]string{}
	for _, m := range cat {
		seen[m.ID] = true
		if m.Class < 1 || m.Class > 4 {
			t.Errorf("%s: class %d", m.ID, m.Class)
		}
		if len(m.Version) == 0 {
			t.Errorf("%s: 版が読めない", m.ID)
		}
		if m.Current {
			k := m.Provider + "/" + m.Family
			if cur[k] != "" {
				t.Errorf("%s の Current が 2 つ: %s と %s", k, cur[k], m.ID)
			}
			cur[k] = m.ID
			if m.Retired != "" {
				t.Errorf("%s: 消えたモデルが Current", m.ID)
			}
		}
	}
	for id := range Prices {
		if !seen[id] {
			t.Errorf("Prices の %s がモデルの一覧にない（modelFamilies に系列を足す）", id)
		}
	}
	for id := range OpenAIPrices {
		if !seen[id] {
			t.Errorf("OpenAIPrices の %s がモデルの一覧にない（modelFamilies に系列を足す）", id)
		}
	}
	for k, want := range map[string]string{"Anthropic/opus": "claude-opus-5-6", "Anthropic/sonnet": "claude-sonnet-5-6", "Anthropic/haiku": "claude-haiku-5-5", "OpenAI/astra": "gpt-6.3-astra", "OpenAI/sol": "gpt-6.2-sol"} {
		if cur[k] != want {
			t.Errorf("%s の最新 = %q, want %q", k, cur[k], want)
		}
	}
	if cur["OpenAI/nano"] != "gpt-5.4-nano" { // gpt-5-nano は公式の表から消えた
		t.Errorf("OpenAI/nano の最新 = %q", cur["OpenAI/nano"])
	}
	for _, m := range cat {
		if m.ID == "claude-haiku-5-5" && (m.Long == nil || m.Over != 100_000) {
			t.Error("Haiku 5.5 の長いプロンプトの料金がない")
		}
	}
}

func TestNewerVersion(t *testing.T) {
	for _, c := range []struct {
		a, b []int
		want bool
	}{{[]int{5, 5}, []int{5}, true}, {[]int{5}, []int{4, 8}, true}, {[]int{4, 8}, []int{5}, false}, {[]int{5}, []int{5, 0}, false}} {
		if got := newerVersion(c.a, c.b); got != c.want {
			t.Errorf("newerVersion(%v, %v) = %v", c.a, c.b, got)
		}
	}
}

func TestModelKey(t *testing.T) {
	for in, want := range map[string]string{"claude-opus-5-5-20261101": "claude-opus-5-5", "claude-sonnet-4.5": "claude-sonnet-4-5", "gpt-6.3-astra": "gpt-6.3-astra", "auto": ""} {
		if got := ModelKey(in); got != want {
			t.Errorf("ModelKey(%q) = %q, want %q", in, got, want)
		}
	}
}

// --prices で足した、モデル ID の形でないキーは一覧に入れない（画面はエスケープするが、一覧の ID は ID の形に限る）。
func TestModelCatalogIDs(t *testing.T) {
	bad := `claude-opus-9"><img src=x>`
	Prices[bad] = [5]float64{1, 1, 1, 1, 1}
	Prices["claude-opus-9"] = [5]float64{1, 1, 1, 1, 1}
	defer delete(Prices, bad)
	defer delete(Prices, "claude-opus-9")
	ok := false
	for _, m := range ModelCatalog() {
		if m.ID == bad {
			t.Errorf("%q が一覧に入った", bad)
		}
		ok = ok || m.ID == "claude-opus-9" && m.Current
	}
	if !ok {
		t.Error("claude-opus-9 が opus の最新にならない")
	}
}
