package core

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// ModelInfo は、料金表にあるモデル 1 つの、画面の「モデル」に出す情報。
// Class は提供元のラインナップの中での位置（1 速さ重視 〜 4 最上位）で、ベンチマークの点数ではない。
// kiroku はベンチマークを持たない（履歴になく、取りにも行かない）ので、位置はモデルの系列の名前と料金表だけで決める。
type ModelInfo struct {
	ID       string      `json:"id"`                // 料金表のキー
	Provider string      `json:"provider"`          // "Anthropic"・"OpenAI"
	Family   string      `json:"family"`            // 系列（opus・sol など。OpenAI の名前のないものは gpt）
	Version  []int       `json:"version"`           // 版（5-5 なら [5 5]）
	Class    int         `json:"class"`             // 1 速さ重視・2 バランス・3 上位・4 最上位
	Kind     string      `json:"kind,omitempty"`    // 特化：reasoning（pro）・security（cyber）・coding（codex）
	Rates    [5]float64  `json:"rates"`             // 料金（Prices と同じ並び）
	Long     *[5]float64 `json:"long,omitempty"`    // 長いプロンプトの料金
	Over     float64     `json:"over,omitempty"`    // Long になるプロンプトの長さ
	Window   float64     `json:"window,omitempty"`  // コンテキストウィンドウ（わかるものだけ）
	Retired  string      `json:"retired,omitempty"` // 公式の料金のページから消えた時期
	Current  bool        `json:"current"`           // 系列の最新の版（消えたものを除く）
}

// modelFamilies は、料金表のキーから系列とラインナップの位置を決める規則。上から順に当てる。
// Anthropic: Fable・Mythos（Opus より高い料金の最上位）、Opus、Sonnet、Haiku（公式のモデルの概要の並び）。
// OpenAI: astra・sol・terra・luna は料金の高い順、名前のない gpt-5.x は上位、mini・nano は小さいもの。
// pro（深い推論）・cyber（セキュリティ）・codex（コーディング）は特化（Kind）。
var modelFamilies = []struct {
	re     *regexp.Regexp
	family string
	class  int
	kind   string
}{
	{regexp.MustCompile(`^claude-fable-`), "fable", 4, ""},
	{regexp.MustCompile(`^claude-mythos-`), "mythos", 4, ""},
	{regexp.MustCompile(`^claude-opus-`), "opus", 3, ""},
	{regexp.MustCompile(`^claude-sonnet-`), "sonnet", 2, ""},
	{regexp.MustCompile(`^claude-haiku-`), "haiku", 1, ""},
	{regexp.MustCompile(`^gpt-[\d.]+-astra$`), "astra", 4, ""},
	{regexp.MustCompile(`^gpt-[\d.]+-pro$`), "pro", 4, "reasoning"},
	{regexp.MustCompile(`^gpt-[\d.]+-cyber(-preview)?$`), "cyber", 3, "security"},
	{regexp.MustCompile(`^gpt-[\d.]+-codex$`), "codex", 3, "coding"},
	{regexp.MustCompile(`^gpt-[\d.]+-sol$`), "sol", 3, ""},
	{regexp.MustCompile(`^gpt-[\d.]+$`), "gpt", 3, ""},
	{regexp.MustCompile(`^gpt-[\d.]+-terra$`), "terra", 2, ""},
	{regexp.MustCompile(`^gpt-[\d.]+-mini$`), "mini", 2, ""},
	{regexp.MustCompile(`^gpt-[\d.]+-luna$`), "luna", 1, ""},
	{regexp.MustCompile(`^gpt-[\d.]+-nano$`), "nano", 1, ""},
}

var modelID = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]*$`)

var modelVersion = regexp.MustCompile(`^(?:claude-[a-z]+-|gpt-)(\d+(?:[.-]\d+)*)`)

// ModelCatalog は、料金表（--prices の上書きのあと）にあるモデルのうち、系列のわかるもの。
// 系列のわからないキー（--prices で足した独自のモデルなど）は入れない。並びは提供元、位置の高い順、系列、新しい版の順。
func ModelCatalog() []ModelInfo {
	var out []ModelInfo
	add := func(id, provider string, rates [5]float64) {
		if !modelID.MatchString(id) { // --prices で足したキーも、画面に出すのはモデル ID の形のものだけ
			return
		}
		for _, f := range modelFamilies {
			if !f.re.MatchString(id) {
				continue
			}
			m := ModelInfo{ID: id, Provider: provider, Family: f.family, Class: f.class, Kind: f.kind, Rates: rates, Retired: OpenAIRetired[id]}
			if provider == "Anthropic" {
				m.Retired = ""
			}
			if v := modelVersion.FindStringSubmatch(id); v != nil {
				for _, s := range strings.FieldsFunc(v[1], func(r rune) bool { return r == '.' || r == '-' }) {
					n, _ := strconv.Atoi(s)
					m.Version = append(m.Version, n)
				}
			}
			if p, ok := PriceOf(id); ok && p.Key == id && p.Long != nil {
				l := *p.Long
				m.Long, m.Over = &l, p.Over
			}
			if w, ok := ContextWindowOf(id); ok {
				m.Window = w
			}
			out = append(out, m)
			return
		}
	}
	for id, r := range Prices {
		add(id, "Anthropic", r)
	}
	for id, r := range OpenAIPrices {
		if _, own := Prices[id]; !own {
			add(id, "OpenAI", r)
		}
	}
	// 系列の最新の版（公式の表から消えたものを除く）を Current に
	latest := map[string]int{}
	for i, m := range out {
		if m.Retired != "" {
			continue
		}
		k := m.Provider + "/" + m.Family
		if j, ok := latest[k]; !ok || newerVersion(m.Version, out[j].Version) {
			latest[k] = i
		}
	}
	for _, i := range latest {
		out[i].Current = true
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Provider != b.Provider {
			return a.Provider < b.Provider
		}
		if a.Class != b.Class {
			return a.Class > b.Class
		}
		if a.Family != b.Family {
			return a.Family < b.Family
		}
		if newerVersion(a.Version, b.Version) != newerVersion(b.Version, a.Version) {
			return newerVersion(a.Version, b.Version)
		}
		return a.ID < b.ID
	})
	return out
}

// newerVersion は a が b より新しい版か（[5 5] > [5] > [4 8]）。
func newerVersion(a, b []int) bool {
	for i := 0; i < len(a) || i < len(b); i++ {
		x, y := 0, 0
		if i < len(a) {
			x = a[i]
		}
		if i < len(b) {
			y = b[i]
		}
		if x != y {
			return x > y
		}
	}
	return false
}

// ModelKey は、履歴のモデル ID に当たる料金表のキー（ModelCatalog の ID）。料金表にないモデルは ""。
func ModelKey(model string) string {
	if p, ok := PriceOf(model); ok {
		return p.Key
	}
	return ""
}
