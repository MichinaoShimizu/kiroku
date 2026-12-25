package core

import (
	"regexp"
	"strings"
	"sync"
)

// Prices は Anthropic のモデルの料金。USD / 100 万トークン: 入力, 出力, キャッシュ書き込み(5分), キャッシュ書き込み(1時間), キャッシュ読み込み。
// 出典: https://platform.claude.com/docs/en/about-claude/pricing （2026-12 時点）。--prices で上書きできる。
// 公式の数字の控えは docs/upstream/anthropic-pricing.md（tools/prices が作る）。TestPricesMatchUpstream が食い違いを見つける。
// モデル ID の先頭一致で引く（長いキーが優先）。サブスクリプションの請求額とは別物。
// PricesAsOf は収録した料金の時点。画面にも出す。料金表を更新したら合わせて変える。
const PricesAsOf = "2026-12"

var Prices = map[string][5]float64{
	"claude-fable-5-2":  {8, 40, 10, 16, 0.20},
	"claude-mythos-5-2": {8, 40, 10, 16, 0.20},
	"claude-fable-5-1":  {10, 50, 12.5, 20, 0.25},
	"claude-mythos-5-1": {10, 50, 12.5, 20, 0.25},
	"claude-fable-5":    {10, 50, 12.5, 20, 1.0},
	"claude-mythos-5":   {10, 50, 12.5, 20, 1.0},
	"claude-opus-5-6":   {4, 20, 5, 8, 0.20},
	"claude-opus-5-5":   {4, 20, 5, 8, 0.20},
	"claude-opus-5":     {5, 25, 6.25, 10, 0.50},
	"claude-opus-4-8":   {5, 25, 6.25, 10, 0.50},
	"claude-opus-4-7":   {5, 25, 6.25, 10, 0.50},
	"claude-opus-4-6":   {5, 25, 6.25, 10, 0.50},
	"claude-opus-4-5":   {5, 25, 6.25, 10, 0.50},
	"claude-opus-4-1":   {15, 75, 18.75, 30, 1.50},
	"claude-opus-4":     {15, 75, 18.75, 30, 1.50},
	"claude-sonnet-5-6": {2, 10, 2.5, 4, 0.10},
	"claude-sonnet-5-5": {2, 10, 2.5, 4, 0.10},
	"claude-sonnet-5":   {2, 10, 2.5, 4, 0.20},
	"claude-sonnet-4-6": {3, 15, 3.75, 6, 0.30},
	"claude-sonnet-4-5": {3, 15, 3.75, 6, 0.30},
	"claude-sonnet-4":   {3, 15, 3.75, 6, 0.30},
	"claude-haiku-5-5":  {0.10, 0.50, 0.125, 0.20, 0.01}, // プロンプトが 100K 以下。超えたら LongPrices
	"claude-haiku-4-5":  {1, 5, 1.25, 2, 0.10},
}

// LongPrice は、1 回の応答のプロンプトが Over トークンを超えたときの料金（その応答の全部にかかる。出力も含む）。並びは Prices と同じ。
type LongPrice struct {
	Over  float64
	Rates [5]float64
}

// LongPrices は、プロンプトの長さで料金が変わる Anthropic のモデル（Prices の同じキーに足す）。出典は Prices と同じページ
// （Model pricing の "for prompts over 100,000 tokens" の行と Long context pricing）。
// ページのとおり、プロンプトの長さはキャッシュの読み書きも含む入力の全部なので、入力 + キャッシュの書き込み + 読み込み
// （Tokens.Input。モデルが読むプロンプト全体で、OpenAI の境目と同じ数え方）で比べる。
// --prices で同じキーを上書きすると、ここからは消す（足した料金をどの長さにも使う）。
var LongPrices = map[string]LongPrice{
	"claude-haiku-5-5": {Over: 100_000, Rates: [5]float64{0.50, 2.50, 0.625, 1, 0.05}},
}

// OpenAIPrices は OpenAI のモデル（Codex が使う gpt-5 以降）の料金。並びは Prices と同じで、
// 入力（キャッシュなし）, 出力, キャッシュ書き込み, キャッシュ書き込み（同じ値）, キャッシュ済み入力。
// キャッシュ書き込みは公式の 30 分の書き込み（30m write）の料金。公式には 12 時間の書き込み（12h write）もあるが、
// Codex は履歴に TTL を書かない（どちらで書いたかわからない）ので使わない。
// 出典: https://developers.openai.com/api/docs/pricing の Standard（短いコンテキスト）、Specialized models の Cyber と Codex（2026-12 時点）。
// 公式にキャッシュ書き込み・キャッシュ済み入力の料金がない（"-"）モデルは、その分も入力の料金にする。
// 公式の数字の控えは docs/upstream/openai-pricing.md。Fast・Ultrafast・Flex は OpenAITiers（Codex の service_tier で選ぶ）。
// Batch・データ所在地の上乗せは入れていない。
// OpenAIRetired は、公式の料金のページから消えたモデル（いつ消えたか）。料金表には最後に公開された料金のまま残す。
// 料金表は日付を持たないので、消すと過去のセッションの推定費用まで出なくなる（2026-12、メンテナーの判断）。
// TestPricesMatchUpstream は、ここにあるモデルだけ公式の表になくてもよいとし、表に戻ってきたら知らせる。
var OpenAIRetired = map[string]string{
	"gpt-5":      "2026-12",
	"gpt-5-mini": "2026-12",
	"gpt-5-nano": "2026-12",
	"gpt-5-pro":  "2026-12",
}

var OpenAIPrices = map[string][5]float64{
	"gpt-6.3-astra": {8, 40, 10, 10, 0.4},
	"gpt-6.2-astra": {8, 40, 10, 10, 0.4},
	"gpt-6.2-sol":   {2, 10, 2.5, 2.5, 0.1},
	"gpt-6-astra":   {10, 50, 12.5, 12.5, 1},
	"gpt-6.1-sol":   {2, 10, 2.5, 2.5, 0.1},
	"gpt-6.1-terra": {1, 5, 1.25, 1.25, 0.05},
	"gpt-6-luna":    {0.1, 0.5, 0.125, 0.125, 0.01},
	"gpt-6-sol":     {2, 10, 2.5, 2.5, 0.2},
	"gpt-5.6-sol":   {5, 30, 6.25, 6.25, 0.5},
	"gpt-5.6-terra": {2, 12, 2.5, 2.5, 0.2},
	"gpt-5.6-luna":  {0.2, 1.2, 0.25, 0.25, 0.02},
	"gpt-5.5":       {5, 30, 5, 5, 0.5},
	"gpt-5.5-pro":   {30, 180, 30, 30, 30},
	// Specialized models の Cyber の行（short context と long context の 2 行）
	"gpt-6.2-cyber":         {40, 200, 50, 50, 2},
	"gpt-6-cyber":           {20, 100, 25, 25, 2},
	"gpt-5.6-cyber":         {12.5, 75, 15.625, 15.625, 1.25}, // 長いコンテキストの料金はない
	"gpt-5.5-cyber-preview": {12.5, 75, 12.5, 12.5, 1.25},     // 2026-10 までの表では gpt-5.5-cyber（renamedIDs）
	"gpt-5.4":               {2.5, 15, 2.5, 2.5, 0.25},
	"gpt-5.4-mini":          {0.75, 4.5, 0.75, 0.75, 0.075},
	"gpt-5.4-nano":          {0.2, 1.25, 0.2, 0.2, 0.02},
	"gpt-5.4-pro":           {30, 180, 30, 30, 30},
	"gpt-5.3-codex":         {1.75, 14, 1.75, 1.75, 0.175},
	"gpt-5.2":               {1.75, 14, 1.75, 1.75, 0.175},
	"gpt-5.2-pro":           {21, 168, 21, 21, 21},
	"gpt-5.1":               {1.25, 10, 1.25, 1.25, 0.125},
	"gpt-5":                 {1.25, 10, 1.25, 1.25, 0.125},
	"gpt-5-mini":            {0.25, 2, 0.25, 0.25, 0.025},
	"gpt-5-nano":            {0.05, 0.4, 0.05, 0.05, 0.005},
	"gpt-5-pro":             {15, 120, 15, 15, 15},
}

// OpenAILongPrices は、1 回の応答の入力が OpenAILongContext を超えたときの料金（その応答の全部にかかる）。並びは OpenAIPrices と同じ。
var OpenAILongPrices = map[string][5]float64{
	"gpt-6.3-astra": {16, 60, 20, 20, 0.8},
	"gpt-6.2-astra": {16, 60, 20, 20, 0.8},
	"gpt-6.2-sol":   {4, 15, 5, 5, 0.2},
	"gpt-6-astra":   {20, 75, 25, 25, 2},
	"gpt-6.1-sol":   {4, 15, 5, 5, 0.2},
	"gpt-6.1-terra": {2, 7.5, 2.5, 2.5, 0.1},
	"gpt-6.2-cyber": {80, 300, 100, 100, 4},
	"gpt-6-cyber":   {40, 150, 50, 50, 4},
	"gpt-6-luna":    {0.2, 0.75, 0.25, 0.25, 0.02},
	"gpt-6-sol":     {4, 15, 5, 5, 0.4},
	"gpt-5.6-sol":   {10, 45, 12.5, 12.5, 1},
	"gpt-5.6-terra": {4, 18, 5, 5, 0.4},
	"gpt-5.6-luna":  {0.4, 1.8, 0.5, 0.5, 0.04},
	"gpt-5.5":       {10, 45, 10, 10, 1},
	"gpt-5.5-pro":   {60, 270, 60, 60, 60},
	"gpt-5.4":       {5, 22.5, 5, 5, 0.5},
	"gpt-5.4-pro":   {60, 270, 60, 60, 60},
}

// OpenAILongContext は OpenAI の長いコンテキストの境目（入力トークン。これを超えると OpenAILongPrices）。
// サービスティア（OpenAITiers）の料金も同じ境目で変わる。
const OpenAILongContext = 272000

// OpenAI のサービスティア。値は Codex が履歴（thread_settings_applied の thread_settings.service_tier）に書き、
// Responses API の service_tier に送る値。""（なし・"default"）は Standard。
const (
	TierFast      = "priority"  // Fast（2026-07-30 に Priority processing から名前が変わった。値は priority のまま）
	TierUltrafast = "ultrafast" // Ultrafast
	TierFlex      = "flex"      // Flex
)

// OpenAITier は、1 つのサービスティアの料金。並びと長いコンテキストの扱いは OpenAIPrices・OpenAILongPrices と同じ。
type OpenAITier struct {
	Name  string                // 画面と公式の表の名前（docs/upstream の見出し）
	Rates map[string][5]float64 // 短いコンテキスト
	Long  map[string][5]float64 // 長いコンテキスト（公式に "-" のモデルは入れない）
}

// OpenAITiers は、サービスティアごとの OpenAI の料金。出典は OpenAIPrices と同じページの Flex・Fast・Ultrafast の表と、
// Specialized models の Fast の表の Codex（2026-12 時点）。キーの引き方は OpenAIPrices と同じ（PriceOf が当てたキーで引く）。
// ティアの表にないモデル（Fast の gpt-5.5-pro など）や、長いコンテキストの料金がティアにないモデル（Fast の gpt-5.5 など）は、
// 標準の料金で見積もり、画面の「Data sources」で知らせる（Event.TierStd）。--prices で上書きしたモデルは、どのティアでもその料金。
var OpenAITiers = map[string]OpenAITier{
	TierFast: {Name: "Fast", Rates: map[string][5]float64{
		"gpt-6.3-astra": {16, 80, 20, 20, 0.8},
		"gpt-6.2-astra": {16, 80, 20, 20, 0.8},
		"gpt-6.2-sol":   {4, 20, 5, 5, 0.2},
		"gpt-6-astra":   {20, 100, 25, 25, 2},
		"gpt-6.1-sol":   {4, 20, 5, 5, 0.2},
		"gpt-6.1-terra": {2, 10, 2.5, 2.5, 0.1},
		"gpt-6-luna":    {0.2, 1, 0.25, 0.25, 0.02},
		"gpt-6-sol":     {4, 20, 5, 5, 0.4},
		"gpt-5.6-sol":   {10, 60, 12.5, 12.5, 1},
		"gpt-5.6-terra": {4, 24, 5, 5, 0.4},
		"gpt-5.6-luna":  {0.4, 2.4, 0.5, 0.5, 0.04},
		"gpt-5.5":       {12.5, 75, 12.5, 12.5, 1.25},
		"gpt-5.4":       {5, 30, 5, 5, 0.5},
		"gpt-5.4-mini":  {1.5, 9, 1.5, 1.5, 0.15},
		"gpt-5.3-codex": {3.5, 28, 3.5, 3.5, 0.35}, // Specialized models の Fast の表
		"gpt-5.2":       {3.5, 28, 3.5, 3.5, 0.35},
		"gpt-5.1":       {2.5, 20, 2.5, 2.5, 0.25},
		"gpt-5":         {2.5, 20, 2.5, 2.5, 0.25},
		"gpt-5-mini":    {0.45, 3.6, 0.45, 0.45, 0.045},
	}, Long: map[string][5]float64{
		"gpt-6.3-astra": {32, 120, 40, 40, 1.6},
		"gpt-6.2-astra": {32, 120, 40, 40, 1.6},
		"gpt-6.2-sol":   {8, 30, 10, 10, 0.4},
		"gpt-6-astra":   {40, 150, 50, 50, 4},
		"gpt-6.1-sol":   {8, 30, 10, 10, 0.4},
		"gpt-6.1-terra": {4, 15, 5, 5, 0.2},
		"gpt-6-luna":    {0.4, 1.5, 0.5, 0.5, 0.04},
		"gpt-6-sol":     {8, 30, 10, 10, 0.8},
		"gpt-5.6-sol":   {20, 90, 25, 25, 2},
		"gpt-5.6-terra": {8, 36, 10, 10, 0.8},
		"gpt-5.6-luna":  {0.8, 3.6, 1, 1, 0.08},
	}},
	// GPT-6.2 Astra・Sol は公式の list の表（Standard の 6 倍）。2027-02-28 までは promotion（3 倍）で請求されるが、
	// 料金表に日付はないので、期間によらない list の料金にする（その間の見積もりは請求の 2 倍になる）。
	TierUltrafast: {Name: "Ultrafast", Rates: map[string][5]float64{
		"gpt-6-astra":   {60, 300, 75, 75, 6},
		"gpt-6.1-sol":   {12, 60, 15, 15, 0.6},
		"gpt-6.2-astra": {48, 240, 60, 60, 2.4},
		"gpt-6.2-sol":   {12, 60, 15, 15, 0.6},
	}, Long: map[string][5]float64{
		"gpt-6-astra":   {120, 450, 150, 150, 12},
		"gpt-6.1-sol":   {24, 90, 30, 30, 1.2},
		"gpt-6.2-astra": {96, 360, 120, 120, 4.8},
		"gpt-6.2-sol":   {24, 90, 30, 30, 1.2},
	}},
	TierFlex: {Name: "Flex", Rates: map[string][5]float64{
		"gpt-6-astra":   {5, 25, 6.25, 6.25, 0.5},
		"gpt-6.1-sol":   {1, 5, 1.25, 1.25, 0.05},
		"gpt-6.1-terra": {0.5, 2.5, 0.625, 0.625, 0.025},
		"gpt-6-luna":    {0.05, 0.25, 0.0625, 0.0625, 0.005},
		"gpt-6-sol":     {1, 5, 1.25, 1.25, 0.1},
		"gpt-5.6-sol":   {2.5, 15, 3.125, 3.125, 0.25},
		"gpt-5.6-terra": {1, 6, 1.25, 1.25, 0.1},
		"gpt-5.6-luna":  {0.1, 0.6, 0.125, 0.125, 0.01},
		"gpt-5.5":       {2.5, 15, 2.5, 2.5, 0.25},
		"gpt-5.5-pro":   {15, 90, 15, 15, 15},
		"gpt-5.4":       {1.25, 7.5, 1.25, 1.25, 0.13}, // 公式の表のまま（キャッシュ済み入力は $0.13）
		"gpt-5.4-mini":  {0.375, 2.25, 0.375, 0.375, 0.0375},
		"gpt-5.4-nano":  {0.1, 0.625, 0.1, 0.1, 0.01},
		"gpt-5.4-pro":   {15, 90, 15, 15, 15},
		"gpt-5.2":       {0.875, 7, 0.875, 0.875, 0.0875},
		"gpt-5.1":       {0.625, 5, 0.625, 0.625, 0.0625},
		"gpt-5":         {0.625, 5, 0.625, 0.625, 0.0625},
		"gpt-5-mini":    {0.125, 1, 0.125, 0.125, 0.0125},
		"gpt-5-nano":    {0.025, 0.2, 0.025, 0.025, 0.0025},
	}, Long: map[string][5]float64{
		"gpt-6-astra":   {10, 37.5, 12.5, 12.5, 1},
		"gpt-6.1-sol":   {2, 7.5, 2.5, 2.5, 0.1},
		"gpt-6.1-terra": {1, 3.75, 1.25, 1.25, 0.05},
		"gpt-6-luna":    {0.1, 0.375, 0.125, 0.125, 0.01},
		"gpt-6-sol":     {2, 7.5, 2.5, 2.5, 0.2},
		"gpt-5.6-sol":   {5, 22.5, 6.25, 6.25, 0.5},
		"gpt-5.6-terra": {2, 9, 2.5, 2.5, 0.2},
		"gpt-5.6-luna":  {0.2, 0.9, 0.25, 0.25, 0.02},
		"gpt-5.5":       {5, 22.5, 5, 5, 0.5},
		"gpt-5.4":       {2.5, 11.25, 2.5, 2.5, 0.25},
		"gpt-5.4-pro":   {30, 135, 30, 30, 30},
	}},
}

// ServiceTier は、履歴に書かれたサービスティアの値をそろえる（"fast" は古い版の priority）。
// Standard（なし・"default"）と、決まった形でない値は ""。知らない名前のティアはそのまま返す（標準の料金で見積もり、知らせる）。
func ServiceTier(v string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	switch v {
	case "", "default", "standard", "auto":
		return ""
	case "fast", TierFast:
		return TierFast
	}
	if len(v) > 32 {
		return ""
	}
	for i := 0; i < len(v); i++ {
		if c := v[i]; !(c >= 'a' && c <= 'z' || c == '-' || c == '_' || i > 0 && c >= '0' && c <= '9') {
			return ""
		}
	}
	return v
}

// TierName は、サービスティアの画面の名前（"" は Standard）。
func TierName(tier string) string {
	if tier == "" {
		return "Standard"
	}
	if t, ok := OpenAITiers[tier]; ok {
		return t.Name
	}
	return tier
}

// WebSearchPrice は、ウェブ検索 1 回の料金（USD）。トークンの料金とは別に、1,000 回あたり $10 かかる。
// fast モードや US 内だけの推論の倍率は、トークンの料金にだけ掛かる。
// 出典: https://platform.claude.com/docs/en/about-claude/pricing （Web search tool。2026-10 時点）
const WebSearchPrice = 10.0 / 1000

// Tokens は 1 つの応答のトークン。WebSearches はトークンではなく、ウェブ検索の回数（usage.server_tool_use.web_search_requests）。
type Tokens struct {
	In          float64 `json:"in"`
	Out         float64 `json:"out"`
	CW          float64 `json:"cw"`
	CW1h        float64 `json:"cw1h"`
	CR          float64 `json:"cr"`
	WebSearches float64 `json:"webSearches,omitempty"`
}

// Total はトークンの合計（ウェブ検索の回数は入れない）。
func (t Tokens) Total() float64 { return t.In + t.Out + t.CW + t.CW1h + t.CR }

// Input は 1 つの応答の入力（キャッシュの読み書きを含む）。
func (t Tokens) Input() float64 { return t.In + t.CW + t.CW1h + t.CR }

func (t Tokens) vals() [5]float64 { return [5]float64{t.In, t.Out, t.CW, t.CW1h, t.CR} }

// ModelName は claude-haiku-4-5-20251001 → claude-haiku-4-5（日付の版を落としてまとめる）。
// 末尾の "-" と 8 桁の数字を落とす（イベントごとに呼ぶので、正規表現は使わない）。
func ModelName(m string) string {
	n := len(m)
	if n < 9 || m[n-9] != '-' {
		return m
	}
	for i := n - 8; i < n; i++ {
		if m[i] < '0' || m[i] > '9' {
			return m
		}
	}
	return m[:n-9]
}

// Price は料金表で引いた結果。
type Price struct {
	Rates [5]float64  // 並びは Prices と同じ
	Long  *[5]float64 // 長いコンテキストの料金（OpenAI と LongPrices。なければ nil）
	Over  float64     // 1 回の応答の入力（Tokens.Input）がこれを超えたら Long
	Key   string      // 当たった料金表のキー
	Exact bool        // 版の印（日付・-v1:0 など）を除くとキーと同じ。false は先頭一致だけで当てたもの（新しいモデルに古い料金を当てているかもしれない）
	// OpenAI のサービスティア（PriceOfTier）。StdRates は、ティアを指定したのに Rates がそのティアの料金でない（標準の料金）。
	// StdLong は、Long がそのティアの料金でない（ティアに長いコンテキストの料金がなく、標準の長いコンテキストの料金を使う）
	StdRates, StdLong bool
	openai            bool // OpenAIPrices から当てた（--prices で上書きしていない）
}

var (
	// bedrockPrefix は Bedrock の anthropic. と、その前の地域（us. eu. apac. global. など）。
	bedrockPrefix = regexp.MustCompile(`^(?:[a-z]+(?:-[a-z]+)*\.)?anthropic\.`)
	// versionSuffix は同じモデルの版の印: 日付（-20251001、Vertex の @20251001、OpenAI の -2025-08-07）、Bedrock の -v1:0、-latest、[1m]。
	versionSuffix = regexp.MustCompile(`(?:[-@]\d{8}|-\d{4}-\d{2}-\d{2}|-v\d+(?::\d+)?|-latest|\[[0-9a-z]+\])$`)
)

// priceID は料金表を引くためのモデル ID（小文字、Bedrock の地域と anthropic. を除き、Claude の 4.5 の形は 4-5 にする）。
// 履歴ではイベントごとに同じモデル ID を何度も引くので、正規表現にかけた結果を覚えておく（覚えるのは maxPriceIDs 個まで。
// 履歴に変わったモデル ID がたくさん書かれていても、メモリを使い続けないため）。
var priceIDs = struct {
	sync.RWMutex
	m map[string]string
}{m: map[string]string{}}

const maxPriceIDs = 1024

func priceID(model string) string {
	priceIDs.RLock()
	id, ok := priceIDs.m[model]
	priceIDs.RUnlock()
	if ok {
		return id
	}
	id = priceIDOf(model)
	priceIDs.Lock()
	if len(priceIDs.m) < maxPriceIDs {
		priceIDs.m[model] = id
	}
	priceIDs.Unlock()
	return id
}

func priceIDOf(model string) string {
	m := bedrockPrefix.ReplaceAllString(strings.ToLower(strings.TrimSpace(model)), "")
	if strings.HasPrefix(m, "claude-") {
		m = strings.ReplaceAll(m, ".", "-")
	}
	for {
		s := versionSuffix.ReplaceAllString(m, "")
		if s == m {
			break
		}
		m = s
	}
	if r, ok := renamedIDs[m]; ok {
		return r
	}
	return m
}

// renamedIDs は、公式の料金表で名前が変わったモデル（前の名前 → 今のキー。料金は同じ）。前の名前で書かれた履歴も、
// 先頭一致で別のモデル（gpt-5.5-cyber なら gpt-5.5）の料金にならないように、今のキーで引く。
var renamedIDs = map[string]string{
	"gpt-5.5-cyber": "gpt-5.5-cyber-preview", // 2026-11 から（それまでの表では gpt-5.5-cyber）
}

// prefixOf は key が m の先頭に区切りよく一致するか（gpt-5 は gpt-5-codex に当たるが、gpt-5.7 や gpt-50 には当てない）。
func prefixOf(m, key string) bool {
	if !strings.HasPrefix(m, key) {
		return false
	}
	if len(m) == len(key) {
		return true
	}
	c := m[len(key)]
	return !(c >= '0' && c <= '9' || c == '.')
}

// PriceOf はモデルの料金。版の印を除いた ID と同じキーがあればそれ（Exact）、なければ先頭に区切りよく一致する最も長いキー。
// --prices で足した Prices のキーは、同じ名前の OpenAIPrices より優先する。
func PriceOf(model string) (Price, bool) {
	m := priceID(model)
	if m == "" {
		return Price{}, false
	}
	best, fromOpenAI := "", false
	for k := range Prices {
		if prefixOf(m, k) && len(k) > len(best) {
			best = k
		}
	}
	for k := range OpenAIPrices {
		if _, own := Prices[k]; !own && prefixOf(m, k) && len(k) > len(best) {
			best, fromOpenAI = k, true
		}
	}
	if best == "" {
		return Price{}, false
	}
	p := Price{Key: best, Exact: m == best, openai: fromOpenAI}
	if fromOpenAI {
		p.Rates = OpenAIPrices[best]
		if l, ok := OpenAILongPrices[best]; ok {
			p.Long, p.Over = &l, OpenAILongContext
		}
	} else {
		p.Rates = Prices[best]
		if l, ok := LongPrices[best]; ok {
			p.Long, p.Over = &l.Rates, l.Over
		}
	}
	return p, true
}

// PriceOfTier は、OpenAI のサービスティア tier（ServiceTier でそろえた値。"" は Standard）でのモデルの料金。
// キーは PriceOf と同じ引き方で決め、そのキーでティアの表を引く。ティアの表にないキーは標準の料金（StdRates）、
// ティアに長いコンテキストの料金がなければ標準の長いコンテキストの料金（StdLong）にする。
// --prices で上書きしたモデルと Anthropic のモデルは、ティアによらず PriceOf と同じ。
func PriceOfTier(model, tier string) (Price, bool) {
	p, ok := PriceOf(model)
	if !ok || tier == "" || !p.openai {
		return p, ok
	}
	t := OpenAITiers[tier]
	r, ok := t.Rates[p.Key]
	if !ok {
		p.StdRates = true
		p.StdLong = p.Long != nil
		return p, true
	}
	p.Rates = r
	if l, ok := t.Long[p.Key]; ok {
		p.Long, p.Over = &l, OpenAILongContext
	} else if p.Long != nil {
		p.StdLong = true
	}
	return p, true
}

// byModel は、料金ではない表（コンテキストの上限など）をモデル ID で引く。料金表と同じく、ID を priceID でそろえ
// （大文字・小文字、Bedrock の地域と anthropic.、版の印、4.8 の形）、先頭に区切りよく一致する最も長いキーを使う
// （claude-opus-4-10 に claude-opus-4-1 は当てない）。
func byModel[V any](table map[string]V, model string) (V, bool) {
	m := priceID(model)
	best := ""
	for k := range table {
		if prefixOf(m, k) && len(k) > len(best) {
			best = k
		}
	}
	if best == "" {
		var zero V
		return zero, false
	}
	return table[best], true
}

// CostOf は API 換算の目安コスト（トークンの料金とウェブ検索の料金の和）。料金表にないモデルは ok=false。
// 長いコンテキストの料金は使わない（応答 1 回分かどうか分からないとき用。EventCostTier を参照）。
func CostOf(model string, u Tokens) (float64, bool) {
	c, ok := tokenCost(model, u)
	if !ok {
		return 0, false
	}
	return c + u.WebSearches*WebSearchPrice, true
}

// tokenCost は、トークンだけの料金（fast モードなどの倍率を掛ける部分）。
func tokenCost(model string, u Tokens) (float64, bool) {
	p, ok := PriceOf(model)
	if !ok {
		return 0, false
	}
	return costAt(p.Rates, u), true
}

// costOfRequest は、u が応答 1 回分と分かっているときの目安コスト。境目と比べるプロンプトの大きさ（Event.Prompt を参照）が
// 境目を超えたら（OpenAI は OpenAILongContext、Anthropic は LongPrices の Over）、その応答の全部を長いコンテキストの料金にする。
// tier は OpenAI のサービスティア（"" は Standard）。std は、ティアの料金が公式になく標準の料金で見積もったか。
func costOfRequest(model, tier string, u Tokens, prompt float64) (c float64, ok, std bool) {
	p, ok := PriceOfTier(model, tier)
	if !ok {
		return 0, false, false
	}
	if p.Long != nil && prompt > p.Over {
		return costAt(*p.Long, u), true, p.StdLong
	}
	return costAt(p.Rates, u), true, p.StdRates
}

func costAt(p [5]float64, u Tokens) float64 {
	v := u.vals()
	c := 0.0
	for i := range v {
		c += v[i] * p[i]
	}
	return c / 1e6
}

// ReadUsage は message.usage → Tokens。ウェブ検索の回数（server_tool_use.web_search_requests）も読む。キャッシュ書き込みの内訳（cache_creation の 5 分・1 時間）があれば分ける。
// 古い Claude Code は cache_creation_input_tokens を 0 にしたまま内訳だけを書くことがあるので、
// 書き込みの合計は cache_creation_input_tokens と内訳の和の大きいほうにする。
func ReadUsage(raw any) Tokens {
	m := Map(raw)
	cw := Count(m["cache_creation_input_tokens"])
	cc := Map(m["cache_creation"])
	cw1h := Count(cc["ephemeral_1h_input_tokens"])
	if v, ok := cc["ephemeral_5m_input_tokens"]; ok && v != nil {
		cw = max(cw, Count(v)+cw1h)
	}
	cw = max(cw, cw1h)
	return Tokens{In: Count(m["input_tokens"]), Out: Count(m["output_tokens"]), CW: cw - cw1h, CW1h: cw1h, CR: Count(m["cache_read_input_tokens"]),
		WebSearches: Count(Map(m["server_tool_use"])["web_search_requests"])}
}

// Event は 1 つの応答の使用量。Cost が nil なら料金表にないモデル。
type Event struct {
	T       *float64
	Model   string
	U       Tokens
	Cost    *float64
	Mult    float64 // 料金表の値に掛ける倍率（fast モード・US 内だけの推論）。0 は 1 と同じ
	Req     bool    // U が応答 1 回分（入力の量で長いコンテキストの料金を選べる）。false は何回分かの合計かもしれない
	Prompt  float64 // 1 回の呼び出しでモデルが読んだいちばん大きいプロンプト（usage.iterations に呼び出しが 2 回以上あるとき）。0 なら U.Input()
	Advisor bool    // advisor ツールの呼び出し（Model は advisor のモデル）。応答の数やコンテキストの使用率には入れない
	Tier    string  // OpenAI のサービスティア（ServiceTier でそろえた値。"" は Standard）。料金表は OpenAITiers
	TierStd bool    // Tier の料金が公式になく、標準の料金で見積もった（低く見積もっているかもしれない）
}

// prompt は、e の 1 回の呼び出しのプロンプトの大きさ（入力 + キャッシュの読み書き）。
// advisor ツールを使うと、usage の各項目は executor の何回かの呼び出しの和になるので、いちばん大きい 1 回を使う。
func (e Event) prompt() float64 {
	if e.Prompt > 0 {
		return e.Prompt
	}
	return e.U.Input()
}

// EventCostTier は e のトークンの目安コスト（料金表にないモデルは ok=false）。倍率は掛けず、ウェブ検索の料金も入れない。
// e.Tier があれば、そのサービスティアの料金（OpenAITiers）にする。std は e.Tier の料金が公式になく標準の料金で見積もったか（Event.TierStd）。
func EventCostTier(e Event) (c float64, ok, std bool) {
	if e.Req {
		return costOfRequest(e.Model, e.Tier, e.U, e.prompt())
	}
	p, ok := PriceOfTier(e.Model, e.Tier)
	if !ok {
		return 0, false, false
	}
	return costAt(p.Rates, e.U), true, p.StdRates
}

// iteration は usage.iterations の 1 つ（advisor ツールを使った応答だけにある）。
type iteration struct {
	model string // advisor の呼び出しのモデル（executor の呼び出しにはない）
	u     Tokens
	mult  float64
}

// readIterations は usage.iterations を読む。prompt は executor の呼び出し（type が message）が 2 回以上あるときの、
// いちばん大きい 1 回のプロンプト（なければ 0）。advisors は advisor の呼び出し（type が advisor_message）。
// usage の各項目は executor の呼び出しの和で、advisor の分は入らない。advisor の分は advisor のモデルの料金でかかる。
// 出典: https://platform.claude.com/docs/en/agents-and-tools/tool-use/advisor-tool （Usage and billing）
func readIterations(raw any) (prompt float64, advisors []iteration) {
	its := List(Map(raw)["iterations"])
	if len(its) == 0 {
		return 0, nil
	}
	n := 0
	for _, it := range its {
		m := Map(it)
		switch Str(m["type"]) {
		case "message":
			n++
			prompt = max(prompt, ReadUsage(m).Input())
		case "advisor_message":
			advisors = append(advisors, iteration{model: Str(m["model"]), u: ReadUsage(m), mult: rateMult(m)})
		}
	}
	if n < 2 {
		prompt = 0
	}
	return prompt, advisors
}

// rateMult は、応答の usage に記録された料金の倍率。
// fast モード（usage.speed が "fast"）は通常の 2 倍、US 内だけの推論（usage.inference_geo が "us"）は 1.1 倍で、重ねて掛かる。
// 出典: https://platform.claude.com/docs/en/about-claude/pricing （Fast mode pricing・Data residency pricing）
func rateMult(raw any) float64 {
	m, k := Map(raw), 1.0
	if strings.EqualFold(Str(m["speed"]), "fast") {
		k *= 2
	}
	if strings.EqualFold(Str(m["inference_geo"]), "us") {
		k *= 1.1
	}
	return k
}

// Usage は、1 つの応答が複数行に分かれて記録されるので、メッセージ ID ごとに項目別の最大値をとってから足す。
type Usage struct {
	order []string
	byMsg map[string]*Event
}

func NewUsage() *Usage { return &Usage{byMsg: map[string]*Event{}} }

func (u *Usage) Add(mid string, t *float64, model string, raw any) {
	u.AddAdvised(mid, t, model, "", raw)
}

// AddAdvised は Add と同じだが、advisor ツールの呼び出し（usage.iterations の advisor_message）も、advisor のモデルの
// 応答として足す。advisor のモデルは呼び出しの model、なければ advisor（Claude Code の行の advisorModel）。
func (u *Usage) AddAdvised(mid string, t *float64, model, advisor string, raw any) {
	if mid == "" {
		mid = "_" + itoa(len(u.byMsg))
	}
	prompt, advs := readIterations(raw)
	u.add(mid, Event{T: t, Model: ModelName(model), U: ReadUsage(raw), Mult: rateMult(raw), Req: true, Prompt: prompt})
	for i, a := range advs { // 同じ応答の何行にも同じ iterations が書かれるので、何番目の呼び出しかで重ねる
		u.add(mid+"\x00advisor"+itoa(i), Event{T: t, Model: ModelName(firstNonEmpty(a.model, advisor)), U: a.u, Mult: a.mult, Req: true, Advisor: true})
	}
}

// add は、メッセージ ID（mid）ごとに項目別の最大値をとって e を重ねる。メッセージ ID ごとにまとめるので応答 1 回分。
func (u *Usage) add(mid string, e Event) {
	cur, ok := u.byMsg[mid]
	if !ok {
		u.byMsg[mid] = &e
		u.order = append(u.order, mid)
		return
	}
	cur.Mult = max(cur.Mult, e.Mult)
	if cur.T == nil || *cur.T == 0 {
		cur.T = e.T
	}
	if cur.Model == "" {
		cur.Model = e.Model
	}
	cur.Prompt = max(cur.Prompt, e.Prompt)
	tok := e.U
	cur.U = Tokens{max(cur.U.In, tok.In), max(cur.U.Out, tok.Out), max(cur.U.CW, tok.CW), max(cur.U.CW1h, tok.CW1h), max(cur.U.CR, tok.CR), max(cur.U.WebSearches, tok.WebSearches)}
}

func firstNonEmpty(s ...string) string {
	for _, x := range s {
		if x != "" {
			return x
		}
	}
	return ""
}

// Events は [(t, model, usage, cost)]。コストは料金表で見積もる。
// AddEvent で入れたときにコストが決まっているもの（エージェント自身が記録したドル額。Kiro Crew）はそのまま使う。
func (u *Usage) Events() []Event {
	var out []Event
	for _, id := range u.order {
		e := *u.byMsg[id]
		if e.Model == "<synthetic>" {
			continue
		}
		if e.Cost != nil {
			c := *e.Cost
			e.Cost = &c
		} else if c, ok, std := EventCostTier(e); ok {
			e.TierStd = std
			if e.Mult > 0 {
				c *= e.Mult // 倍率はトークンの料金にだけ掛かり、ウェブ検索の料金には掛からない
			}
			c += e.U.WebSearches * WebSearchPrice
			e.Cost = &c
		}
		out = append(out, e)
	}
	return out
}

// UsageTotal は使用量の合計（HTML と JSON に出す形）。
type UsageTotal struct {
	Tokens
	Cost           float64 `json:"cost"`
	Unpriced       float64 `json:"unpriced"`
	ReportedTokens float64 `json:"reportedTokens,omitempty"`
}

func SumUsage(evs []Event) UsageTotal {
	var t UsageTotal
	cost := 0.0
	for _, e := range evs {
		t.In += e.U.In
		t.Out += e.U.Out
		t.CW += e.U.CW
		t.CW1h += e.U.CW1h
		t.CR += e.U.CR
		t.WebSearches += e.U.WebSearches
		if e.Cost == nil {
			t.Unpriced += e.U.Total()
		} else {
			cost += *e.Cost
		}
	}
	t.Cost = Round(cost, 4)
	return t
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}
