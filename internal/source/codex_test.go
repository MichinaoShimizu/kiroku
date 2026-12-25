package source

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MichinaoShimizu/kiroku/internal/core"
	"github.com/klauspost/compress/zstd"
)

// testdata/codex は Codex CLI の作り（rollout-*.jsonl、session_index.jsonl）に合わせた合成データ。
// 新しい版の圧縮ファイル（.jsonl.zst）はテストの中で作る。
func codexHome(t *testing.T) string {
	t.Helper()
	src := filepath.Join("..", "..", "testdata", "codex")
	dst := t.TempDir()
	if err := os.CopyFS(dst, os.DirFS(src)); err != nil {
		t.Fatal(err)
	}
	in, err := os.Open(filepath.Join(dst, "thr-new.jsonl.src"))
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	dir := filepath.Join(dst, "sessions", "2026", "09", "30")
	os.MkdirAll(dir, 0o755)
	out, _ := os.Create(filepath.Join(dir, "rollout-2026-09-30T14-00-00-thr-new.jsonl.zst"))
	enc, _ := zstd.NewWriter(out)
	io.Copy(enc, in)
	enc.Close()
	out.Close()
	return dst
}

func TestCodex(t *testing.T) {
	bs := load(t, &Codex{Home: codexHome(t)})
	if len(bs) != 2 {
		t.Fatalf("セッション数 = %d, want 2（サブエージェントは親にまとめる）", len(bs))
	}
	m := find(bs, "thr-main")
	if m == nil {
		t.Fatal("thr-main がない")
	}
	if m.Title != "ヘッダーのボタンの色" || m.Project != "/Users/me/web" || m.Branch != "feat/button" {
		t.Errorf("title/project/branch = %q %q %q", m.Title, m.Project, m.Branch)
	}
	if len(m.Prompts) != 2 || len(m.FixTS) != 1 {
		t.Errorf("依頼 = %d（環境の説明は数えない）, 言い直し = %d", len(m.Prompts), len(m.FixTS))
	}
	f := m.Finish(15)
	if f.Usage.In != 200+300 || f.Usage.CR != 800+1200 || f.Usage.Out != 200+150 {
		t.Errorf("トークン = %+v（同じ値の書き直しは 1 回、cached は入力から分ける）", f.Usage.Tokens)
	}
	// gpt-5-codex は料金表にないので、先頭一致の gpt-5 の料金（入力 1.25、キャッシュ済み 0.125、出力 10）
	if f.Usage.Unpriced != 0 || f.Usage.Cost != core.Round((500*1.25+2000*0.125+350*10)/1e6, 4) {
		t.Errorf("gpt-5-codex は gpt-5 の料金で見積もる: %+v", f.Usage)
	}
	if f.Models[0][0] != "gpt-5-codex" || f.Resume == nil || *f.Resume != "cd /Users/me/web && codex resume thr-main" {
		t.Errorf("model/resume = %v %v", f.Models, f.Resume)
	}
	if len(f.Subagents) != 1 {
		t.Fatalf("サブエージェント = %d", len(f.Subagents))
	}
	sa := f.Subagents[0]
	if sa.Type != "explorer" || sa.Desc != "ボタンのスタイルがどこで決まっているか調べる" || *sa.Model != "gpt-5-codex-mini" || sa.Tools != 1 {
		t.Errorf("サブエージェント = %+v", sa)
	}
	if sa.Usage.In != 300 || sa.Usage.CR != 100 { // 親の写しの分は数えない
		t.Errorf("サブエージェントのトークン = %+v", sa.Usage.Tokens)
	}
	n := find(bs, "thr-new") // 圧縮ファイル、token_usage_record だけを使う
	if n == nil {
		t.Fatal("圧縮ファイル（.jsonl.zst）が読めていない")
	}
	if fn := n.Finish(15); fn.Usage.In != 2000+100 || fn.Usage.Out != 600 || len(fn.Prompts) != 1 {
		t.Errorf("新しい版のトークン = %+v", fn.Usage.Tokens)
	}
}

func nativeOf(f *core.Session) map[string]nativeValue {
	out := map[string]nativeValue{}
	for _, v := range aggregateNative(f.Source, f.Meas) {
		out[v.Label] = v
	}
	return out
}

func TestCodexNativeMetrics(t *testing.T) {
	bs := load(t, &Codex{Home: codexHome(t)})
	n := nativeOf(find(bs, "thr-main").Finish(15))
	// 親の 2 回 + サブエージェントの 1 回（同じ値の書き直しは数えない）
	if n["応答の数"].V != 3 || n["ツール呼び出し"].V != 3 {
		t.Errorf("応答/ツール = %+v %+v", n["応答の数"], n["ツール呼び出し"])
	}
	// Codex の表示と同じく、いつも入っている 12000 トークンを除いて数える。1650 トークンでは 0%
	if v := n["コンテキストの最大使用率"]; v.N == 0 || v.V != 0 {
		t.Errorf("コンテキストの使用率 = %+v", v)
	}
	if _, ok := n["レート制限の最大使用率"]; ok {
		t.Error("記録がなければ出さない")
	}
}

// writeCodex は sessions/2026/10/06 に rollout ファイルを 1 つ書く（1 行に 1 つの JSON）。
func writeCodex(t *testing.T, home, id string, lines ...string) {
	t.Helper()
	dir := filepath.Join(home, "sessions", "2026", "10", "06")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "rollout-2026-10-06T00-00-00-"+id+".jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// paginated の版は、発言を item_completed の TurnItem で書く。TurnItem は #[serde(tag = "type")] で
// 名前を変えていないので type は UserMessage / AgentMessage。UserMessage の content は UserInput
// （{"type":"text","text":…} のほか画像など）、AgentMessage の content は {"type":"Text","text":…}。
func TestCodexPaginatedUserMessage(t *testing.T) {
	home := t.TempDir()
	writeCodex(t, home, "thr-paginated",
		`{"timestamp":"2026-10-06T00:00:00.000Z","ordinal":0,"type":"session_meta","payload":{"id":"thr-paginated","timestamp":"2026-10-06T00:00:00.000Z","cwd":"/Users/me/project","history_mode":"paginated"}}`,
		`{"timestamp":"2026-10-06T00:00:01.000Z","ordinal":1,"type":"event_msg","payload":{"type":"task_started","turn_id":"turn-1","model_context_window":null}}`,
		`{"timestamp":"2026-10-06T00:00:01.000Z","ordinal":2,"type":"event_msg","payload":{"type":"item_completed","thread_id":"thr-paginated","turn_id":"turn-1","item":{"type":"UserMessage","id":"u1","content":[{"type":"text","text":"Fix the parser","text_elements":[]},{"type":"local_image","path":"/Users/me/shot.png"}]},"completed_at_ms":0}}`,
		`{"timestamp":"2026-10-06T00:00:02.000Z","ordinal":3,"type":"turn_context","payload":{"model":"gpt-6-sol"}}`,
		`{"timestamp":"2026-10-06T00:00:09.000Z","ordinal":4,"type":"event_msg","payload":{"type":"item_completed","thread_id":"thr-paginated","turn_id":"turn-1","item":{"type":"AgentMessage","id":"a1","phase":"final_answer","content":[{"type":"Text","text":"Fixed it"}]},"completed_at_ms":0}}`,
	)
	bs := load(t, &Codex{Home: home})
	if len(bs) != 1 {
		t.Fatalf("sessions = %d, want 1", len(bs))
	}
	s := bs[0].Finish(15)
	if len(s.Prompts) != 1 || s.Prompts[0].Text != "Fix the parser" {
		t.Fatalf("paginated user prompt = %+v（画像は文に入れない）", s.Prompts)
	}
	if r := s.Prompts[0].Reply; r == nil || r.Text != "Fixed it" {
		t.Errorf("paginated reply = %+v", r)
	}
}

// cache_write_input_tokens は cached_input_tokens と同じく input_tokens の内訳なので、入力から引く。
func TestCodexCacheWriteTokens(t *testing.T) {
	home := t.TempDir()
	writeCodex(t, home, "thr-cw",
		`{"timestamp":"2026-10-06T00:00:00.000Z","type":"session_meta","payload":{"id":"thr-cw","timestamp":"2026-10-06T00:00:00.000Z","cwd":"/Users/me/web"}}`,
		`{"timestamp":"2026-10-06T00:00:01.000Z","type":"turn_context","payload":{"model":"gpt-5.2-codex"}}`,
		`{"timestamp":"2026-10-06T00:00:02.000Z","type":"event_msg","payload":{"type":"user_message","message":"テストを足して"}}`,
		`{"timestamp":"2026-10-06T00:00:20.000Z","type":"token_usage_record","payload":{"thread_id":"thr-cw","response_id":"r1","usage":{"input_tokens":1000,"cached_input_tokens":600,"cache_write_input_tokens":300,"output_tokens":50,"reasoning_output_tokens":0,"total_tokens":1050}}}`,
		`{"timestamp":"2026-10-06T00:00:40.000Z","type":"token_usage_record","payload":{"thread_id":"thr-cw","response_id":"r2","usage":{"input_tokens":100,"cached_input_tokens":80,"cache_write_input_tokens":40,"output_tokens":10,"reasoning_output_tokens":0,"total_tokens":110}}}`,
	)
	bs := load(t, &Codex{Home: home})
	if len(bs) != 1 {
		t.Fatalf("sessions = %d, want 1", len(bs))
	}
	u := bs[0].Finish(15).Usage.Tokens
	// 2 回目は cached + cache_write が input を超える（壊れた値）ので、入力は 0 に止める
	if u.In != 100 || u.CR != 600+80 || u.CW != 300+40 || u.Out != 60 {
		t.Errorf("トークン = %+v, want in 100 cr 680 cw 340 out 60", u)
	}
}

// OpenAI の料金: In はキャッシュなしの入力、CR はキャッシュ済み入力、CW はキャッシュ書き込み。
// 1 回の応答（token_usage_record・last_token_usage）の入力が 272K を超えたら、その応答は長いコンテキストの料金。
// 古い形（前回の合計との差）は何回分かの合計なので、短いコンテキストの料金のまま。
func TestCodexOpenAIPrices(t *testing.T) {
	home := t.TempDir()
	writeCodex(t, home, "thr-price",
		`{"timestamp":"2026-10-06T00:00:00.000Z","type":"session_meta","payload":{"id":"thr-price","timestamp":"2026-10-06T00:00:00.000Z","cwd":"/Users/me/web"}}`,
		`{"timestamp":"2026-10-06T00:00:01.000Z","type":"turn_context","payload":{"model":"gpt-6-sol"}}`,
		`{"timestamp":"2026-10-06T00:00:02.000Z","type":"event_msg","payload":{"type":"user_message","message":"直して"}}`,
		`{"timestamp":"2026-10-06T00:00:20.000Z","type":"token_usage_record","payload":{"thread_id":"thr-price","response_id":"r1","usage":{"input_tokens":1000000,"cached_input_tokens":600000,"cache_write_input_tokens":300000,"output_tokens":100000,"total_tokens":1100000}}}`,
		`{"timestamp":"2026-10-06T00:00:40.000Z","type":"token_usage_record","payload":{"thread_id":"thr-price","response_id":"r2","usage":{"input_tokens":200000,"cached_input_tokens":100000,"output_tokens":10000,"total_tokens":210000}}}`,
	)
	writeCodex(t, home, "thr-old",
		`{"timestamp":"2026-10-06T01:00:00.000Z","type":"session_meta","payload":{"id":"thr-old","timestamp":"2026-10-06T01:00:00.000Z","cwd":"/Users/me/web"}}`,
		`{"timestamp":"2026-10-06T01:00:01.000Z","type":"turn_context","payload":{"model":"gpt-5.5"}}`,
		`{"timestamp":"2026-10-06T01:00:02.000Z","type":"event_msg","payload":{"type":"user_message","message":"直して"}}`,
		`{"timestamp":"2026-10-06T01:00:10.000Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":100000,"output_tokens":1000,"total_tokens":101000}}}}`,
		`{"timestamp":"2026-10-06T01:00:20.000Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":500000,"output_tokens":2000,"total_tokens":502000}}}}`,
		`{"timestamp":"2026-10-06T01:00:30.000Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":800000,"output_tokens":3000,"total_tokens":803000},"last_token_usage":{"input_tokens":300000,"output_tokens":1000,"total_tokens":301000}}}}`,
	)
	bs := load(t, &Codex{Home: home})
	cost := map[string]float64{}
	for _, b := range bs {
		cost[b.ID] = b.Finish(15).Usage.Cost
	}
	// r1: 入力 1M（> 272K）なので長いコンテキスト: 0.1M*4 + 0.3M*5 + 0.6M*0.4 + 0.1M*15
	// r2: 入力 200K: 0.1M*2 + 0.1M*0.2 + 0.01M*10
	if want := core.Round(0.4+1.5+0.24+1.5+0.2+0.02+0.1, 4); cost["thr-price"] != want {
		t.Errorf("thr-price cost = %v, want %v", cost["thr-price"], want)
	}
	// 1 回目 100K（合計のまま）・2 回目 400K（差。何回分か分からないので短い料金）・3 回目 300K（last_token_usage なので長い料金）
	want := (100000*5+1000*30)/1e6 + (400000*5+1000*30)/1e6 + (300000*10+1000*45)/1e6
	if cost["thr-old"] != core.Round(want, 4) {
		t.Errorf("thr-old cost = %v, want %v", cost["thr-old"], core.Round(want, 4))
	}
}

// サービスティア: Codex はスレッドの service_tier を thread_settings_applied（thread_settings.service_tier）に書く
// （始めたとき・変えたとき・フォーク・再開）。priority は Fast、ultrafast は Ultrafast、flex は Flex の料金で、
// 途中で変えたら、そこからの応答をそのティアの料金にする。書かれていない（または "default"）なら Standard。
func TestCodexServiceTierPrices(t *testing.T) {
	home := t.TempDir()
	settings := func(ts, id, model, tier string) string {
		st := ""
		if tier != "" {
			st = `,"service_tier":"` + tier + `"`
		}
		return `{"timestamp":"` + ts + `","type":"event_msg","payload":{"type":"thread_settings_applied","thread_id":"` + id + `","thread_settings":{"model":"` + model + `","model_provider_id":"openai"` + st + `}}}`
	}
	small := func(ts, id, rid string) string { // 入力 200K（キャッシュなし 100K・キャッシュ済み 100K）、出力 10K
		return `{"timestamp":"` + ts + `","type":"token_usage_record","payload":{"thread_id":"` + id + `","response_id":"` + rid + `","usage":{"input_tokens":200000,"cached_input_tokens":100000,"output_tokens":10000,"total_tokens":210000}}}`
	}
	// gpt-6-sol は Codex の既定が priority（Fast）。途中で Standard に戻す
	writeCodex(t, home, "thr-fast",
		`{"timestamp":"2026-10-06T00:00:00.000Z","type":"session_meta","payload":{"id":"thr-fast","timestamp":"2026-10-06T00:00:00.000Z","cwd":"/Users/me/web"}}`,
		settings("2026-10-06T00:00:00.100Z", "thr-fast", "gpt-6-sol", "priority"),
		`{"timestamp":"2026-10-06T00:00:01.000Z","type":"turn_context","payload":{"model":"gpt-6-sol"}}`,
		`{"timestamp":"2026-10-06T00:00:02.000Z","type":"event_msg","payload":{"type":"user_message","message":"直して"}}`,
		small("2026-10-06T00:00:10.000Z", "thr-fast", "r1"),
		`{"timestamp":"2026-10-06T00:00:20.000Z","type":"token_usage_record","payload":{"thread_id":"thr-fast","response_id":"r2","usage":{"input_tokens":1000000,"cached_input_tokens":600000,"cache_write_input_tokens":300000,"output_tokens":100000,"total_tokens":1100000}}}`,
		settings("2026-10-06T00:00:30.000Z", "thr-fast", "gpt-6-sol", "default"),
		small("2026-10-06T00:00:40.000Z", "thr-fast", "r3"),
	)
	// Ultrafast から Flex に変える
	writeCodex(t, home, "thr-ultra",
		`{"timestamp":"2026-10-06T01:00:00.000Z","type":"session_meta","payload":{"id":"thr-ultra","timestamp":"2026-10-06T01:00:00.000Z","cwd":"/Users/me/web"}}`,
		settings("2026-10-06T01:00:00.100Z", "thr-ultra", "gpt-6.1-sol", "ultrafast"),
		`{"timestamp":"2026-10-06T01:00:01.000Z","type":"turn_context","payload":{"model":"gpt-6.1-sol"}}`,
		`{"timestamp":"2026-10-06T01:00:02.000Z","type":"event_msg","payload":{"type":"user_message","message":"直して"}}`,
		small("2026-10-06T01:00:10.000Z", "thr-ultra", "r1"),
		settings("2026-10-06T01:00:20.000Z", "thr-ultra", "gpt-6.1-sol", "flex"),
		small("2026-10-06T01:00:30.000Z", "thr-ultra", "r2"),
	)
	// Fast の料金が公式にないモデル（gpt-5.5-pro）は標準の料金で見積もり、印を付ける。"fast" は古い版の priority
	writeCodex(t, home, "thr-pro",
		`{"timestamp":"2026-10-06T02:00:00.000Z","type":"session_meta","payload":{"id":"thr-pro","timestamp":"2026-10-06T02:00:00.000Z","cwd":"/Users/me/web"}}`,
		`{"timestamp":"2026-10-06T02:00:00.100Z","type":"event_msg","payload":{"type":"thread_settings_applied","thread_settings":{"model":"gpt-5.5-pro","service_tier":"fast"}}}`,
		`{"timestamp":"2026-10-06T02:00:01.000Z","type":"turn_context","payload":{"model":"gpt-5.5-pro"}}`,
		`{"timestamp":"2026-10-06T02:00:02.000Z","type":"event_msg","payload":{"type":"user_message","message":"直して"}}`,
		`{"timestamp":"2026-10-06T02:00:10.000Z","type":"token_usage_record","payload":{"thread_id":"thr-pro","response_id":"r1","usage":{"input_tokens":100000,"output_tokens":10000,"total_tokens":110000}}}`,
	)
	bs := load(t, &Codex{Home: home})
	got := map[string]*core.Session{}
	for _, b := range bs {
		got[b.ID] = b.Finish(15)
	}
	// r1: Fast 0.1M*4 + 0.1M*0.4 + 0.01M*20、r2: Fast の長いコンテキスト 0.1M*8 + 0.3M*10 + 0.6M*0.8 + 0.1M*30、
	// r3: Standard 0.1M*2 + 0.1M*0.2 + 0.01M*10
	if want := core.Round(0.64+7.28+0.32, 4); got["thr-fast"].Usage.Cost != want {
		t.Errorf("thr-fast cost = %v, want %v", got["thr-fast"].Usage.Cost, want)
	}
	// r1: Ultrafast 0.1M*12 + 0.1M*0.6 + 0.01M*60、r2: Flex 0.1M*1 + 0.1M*0.05 + 0.01M*5
	if want := core.Round(1.86+0.155, 4); got["thr-ultra"].Usage.Cost != want {
		t.Errorf("thr-ultra cost = %v, want %v", got["thr-ultra"].Usage.Cost, want)
	}
	if want := core.Round(0.1*30+0.01*180, 4); got["thr-pro"].Usage.Cost != want {
		t.Errorf("thr-pro cost = %v, want %v", got["thr-pro"].Usage.Cost, want)
	}
	if ev := got["thr-pro"].UEv; len(ev) != 1 || ev[0].Tier != core.TierFast || !ev[0].TierStd {
		t.Errorf("thr-pro events = %+v, want Fast priced at standard rates", ev)
	}
	for _, e := range got["thr-fast"].UEv {
		if e.TierStd {
			t.Errorf("thr-fast: %+v は Fast の料金がある", e)
		}
	}
	// 詳細の画面に出すティアごとの応答の数
	if tiers := fmt.Sprint(got["thr-fast"].Tiers); tiers != "[[Fast 2] [Standard 1]]" {
		t.Errorf("thr-fast tiers = %s", tiers)
	}
	if tiers := fmt.Sprint(got["thr-ultra"].Tiers); tiers != "[[Ultrafast 1] [Flex 1]]" {
		t.Errorf("thr-ultra tiers = %s", tiers)
	}
}

// サブエージェントやフォークは、写しのあとに自分の thread_settings_applied を書く（spawn.rs・session/mod.rs）。
// 写した親の thread_settings_applied（親のスレッド ID）のティアは使わず、自分のティアの料金にする。
// ほかのスレッドの thread_settings_applied（/review のあいだに写したレビュー用のサブエージェントのものなど）も使わない。
func TestCodexServiceTierSubagent(t *testing.T) {
	home := t.TempDir()
	rec := func(ts, id, rid string) string { // 入力 200K（キャッシュなし 100K・キャッシュ済み 100K）、出力 10K
		return `{"timestamp":"` + ts + `","type":"token_usage_record","payload":{"thread_id":"` + id + `","response_id":"` + rid + `","usage":{"input_tokens":200000,"cached_input_tokens":100000,"output_tokens":10000,"total_tokens":210000}}}`
	}
	writeCodex(t, home, "thr-p",
		`{"timestamp":"2026-10-06T01:00:00.000Z","type":"session_meta","payload":{"id":"thr-p","timestamp":"2026-10-06T01:00:00.000Z","cwd":"/Users/me/web"}}`,
		`{"timestamp":"2026-10-06T01:00:00.100Z","type":"event_msg","payload":{"type":"thread_settings_applied","thread_id":"thr-p","thread_settings":{"model":"gpt-6-sol","service_tier":"flex"}}}`,
		`{"timestamp":"2026-10-06T01:00:01.000Z","type":"turn_context","payload":{"model":"gpt-6-sol"}}`,
		`{"timestamp":"2026-10-06T01:00:02.000Z","type":"event_msg","payload":{"type":"user_message","message":"親の依頼"}}`,
		rec("2026-10-06T01:00:20.000Z", "thr-p", "p1"),
		`{"timestamp":"2026-10-06T01:00:30.000Z","type":"event_msg","payload":{"type":"thread_settings_applied","thread_id":"thr-other","thread_settings":{"model":"gpt-6-sol","service_tier":"ultrafast"}}}`,
		rec("2026-10-06T01:00:40.000Z", "thr-p", "p2"),
	)
	writeCodex(t, home, "thr-c",
		`{"timestamp":"2026-10-06T01:01:00.000Z","type":"session_meta","payload":{"id":"thr-c","timestamp":"2026-10-06T01:01:00.000Z","cwd":"/Users/me/web","source":{"subagent":{"thread_spawn":{"parent_thread_id":"thr-p","depth":1,"agent_role":"explorer"}}}}}`,
		// 親から写した行
		`{"timestamp":"2026-10-06T01:01:00.100Z","type":"session_meta","payload":{"id":"thr-p","timestamp":"2026-10-06T01:00:00.000Z","cwd":"/Users/me/web"}}`,
		`{"timestamp":"2026-10-06T01:01:00.100Z","type":"event_msg","payload":{"type":"thread_settings_applied","thread_id":"thr-p","thread_settings":{"model":"gpt-6-sol","service_tier":"flex"}}}`,
		`{"timestamp":"2026-10-06T01:01:00.100Z","type":"turn_context","payload":{"model":"gpt-6-sol"}}`,
		// 子の行
		`{"timestamp":"2026-10-06T01:01:00.100Z","type":"event_msg","payload":{"type":"thread_settings_applied","thread_id":"thr-c","thread_settings":{"model":"gpt-6-sol","service_tier":"priority"}}}`,
		`{"timestamp":"2026-10-06T01:01:01.000Z","type":"turn_context","payload":{"model":"gpt-6-sol"}}`,
		`{"timestamp":"2026-10-06T01:01:02.000Z","type":"event_msg","payload":{"type":"user_message","message":"子の依頼"}}`,
		rec("2026-10-06T01:01:30.000Z", "thr-c", "c1"),
	)
	p := find(load(t, &Codex{Home: home}), "thr-p")
	if p == nil {
		t.Fatal("thr-p がない")
	}
	s := p.Finish(15)
	// 親 p1・p2: Flex 0.1M*1 + 0.1M*0.1 + 0.01M*5（p2 の前のほかのスレッドの Ultrafast は使わない）
	if want := core.Round(2*0.16, 4); s.Usage.Cost != want {
		t.Errorf("親の cost = %v, want %v", s.Usage.Cost, want)
	}
	// 子 c1: Fast 0.1M*4 + 0.1M*0.4 + 0.01M*20
	if len(s.Subagents) != 1 || s.Subagents[0].Usage.Cost != 0.64 {
		t.Errorf("サブエージェント = %+v, want cost 0.64", s.Subagents)
	}
}

// paginated のサブエージェントは、親の履歴を自分の session_meta のあとに写す（時刻は写したとき）。
// subagent_history_start_ordinal より前の ordinal の行は写しなので数えない。
func TestCodexSubagentHistoryStartOrdinal(t *testing.T) {
	home := t.TempDir()
	writeCodex(t, home, "thr-p",
		`{"timestamp":"2026-10-06T01:00:00.000Z","ordinal":0,"type":"session_meta","payload":{"id":"thr-p","timestamp":"2026-10-06T01:00:00.000Z","cwd":"/Users/me/web","history_mode":"paginated"}}`,
		`{"timestamp":"2026-10-06T01:00:01.000Z","ordinal":1,"type":"turn_context","payload":{"model":"gpt-5.2-codex"}}`,
		`{"timestamp":"2026-10-06T01:00:02.000Z","ordinal":2,"type":"event_msg","payload":{"type":"item_completed","thread_id":"thr-p","turn_id":"t1","item":{"type":"UserMessage","id":"u1","content":[{"type":"text","text":"親の依頼"}]}}}`,
		`{"timestamp":"2026-10-06T01:00:20.000Z","ordinal":3,"type":"token_usage_record","payload":{"thread_id":"thr-p","response_id":"p1","usage":{"input_tokens":1000,"cached_input_tokens":0,"output_tokens":100,"total_tokens":1100}}}`,
	)
	writeCodex(t, home, "thr-c",
		`{"timestamp":"2026-10-06T01:01:00.000Z","ordinal":0,"type":"session_meta","payload":{"id":"thr-c","timestamp":"2026-10-06T01:01:00.000Z","cwd":"/Users/me/web","history_mode":"paginated","subagent_history_start_ordinal":5,"source":{"subagent":{"thread_spawn":{"parent_thread_id":"thr-p","depth":1,"agent_role":"explorer"}}}}}`,
		// 1〜4 は親から写した行（時刻は子の session_meta より後）
		`{"timestamp":"2026-10-06T01:01:00.100Z","ordinal":1,"type":"session_meta","payload":{"id":"thr-p","timestamp":"2026-10-06T01:00:00.000Z","cwd":"/Users/me/web","history_mode":"paginated"}}`,
		`{"timestamp":"2026-10-06T01:01:00.100Z","ordinal":2,"type":"turn_context","payload":{"model":"gpt-5.2-codex"}}`,
		`{"timestamp":"2026-10-06T01:01:00.100Z","ordinal":3,"type":"event_msg","payload":{"type":"item_completed","thread_id":"thr-p","turn_id":"t1","item":{"type":"UserMessage","id":"u1","content":[{"type":"text","text":"親の依頼"}]}}}`,
		`{"timestamp":"2026-10-06T01:01:00.100Z","ordinal":4,"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1000,"cached_input_tokens":0,"output_tokens":100,"total_tokens":1100},"last_token_usage":{"input_tokens":1000,"cached_input_tokens":0,"output_tokens":100,"total_tokens":1100},"model_context_window":272000}}}`,
		// 5 からが子の行
		`{"timestamp":"2026-10-06T01:01:00.200Z","ordinal":5,"type":"event_msg","payload":{"type":"thread_settings_applied","thread_id":"thr-c","thread_settings":{"model":"gpt-5.2-codex-mini"}}}`,
		`{"timestamp":"2026-10-06T01:01:01.000Z","ordinal":6,"type":"turn_context","payload":{"model":"gpt-5.2-codex-mini"}}`,
		`{"timestamp":"2026-10-06T01:01:02.000Z","ordinal":7,"type":"event_msg","payload":{"type":"item_completed","thread_id":"thr-c","turn_id":"t2","item":{"type":"UserMessage","id":"u2","content":[{"type":"text","text":"子の依頼"}]}}}`,
		`{"timestamp":"2026-10-06T01:01:30.000Z","ordinal":8,"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1300,"cached_input_tokens":0,"output_tokens":120,"total_tokens":1420},"last_token_usage":{"input_tokens":300,"cached_input_tokens":0,"output_tokens":20,"total_tokens":320},"model_context_window":272000}}}`,
	)
	checkCodexChild(t, home, "thr-p", "子の依頼", 300, 20)
}

// フォークや古い形（legacy）のサブエージェントは、写しの直後に自分のスレッド ID の thread_settings_applied を書く。
// それより前の行は写しなので数えない（写した親の thread_settings_applied は親のスレッド ID のまま）。
func TestCodexForkSettingsMarker(t *testing.T) {
	home := t.TempDir()
	writeCodex(t, home, "thr-p",
		`{"timestamp":"2026-10-06T01:00:00.000Z","type":"session_meta","payload":{"id":"thr-p","timestamp":"2026-10-06T01:00:00.000Z","cwd":"/Users/me/web"}}`,
		`{"timestamp":"2026-10-06T01:00:00.100Z","type":"event_msg","payload":{"type":"thread_settings_applied","thread_id":"thr-p","thread_settings":{"model":"gpt-5.2-codex"}}}`,
		`{"timestamp":"2026-10-06T01:00:01.000Z","type":"turn_context","payload":{"model":"gpt-5.2-codex"}}`,
		`{"timestamp":"2026-10-06T01:00:02.000Z","type":"event_msg","payload":{"type":"user_message","message":"親の依頼"}}`,
		`{"timestamp":"2026-10-06T01:00:20.000Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1000,"cached_input_tokens":0,"output_tokens":100,"total_tokens":1100},"last_token_usage":{"input_tokens":1000,"cached_input_tokens":0,"output_tokens":100,"total_tokens":1100},"model_context_window":272000}}}`,
	)
	writeCodex(t, home, "thr-c",
		`{"timestamp":"2026-10-06T01:01:00.000Z","type":"session_meta","payload":{"id":"thr-c","timestamp":"2026-10-06T01:01:00.000Z","cwd":"/Users/me/web","source":{"subagent":{"thread_spawn":{"parent_thread_id":"thr-p","depth":1,"agent_role":"explorer"}}}}}`,
		// 親から写した行（時刻は子の session_meta より後）
		`{"timestamp":"2026-10-06T01:01:00.100Z","type":"session_meta","payload":{"id":"thr-p","timestamp":"2026-10-06T01:00:00.000Z","cwd":"/Users/me/web"}}`,
		`{"timestamp":"2026-10-06T01:01:00.100Z","type":"event_msg","payload":{"type":"thread_settings_applied","thread_id":"thr-p","thread_settings":{"model":"gpt-5.2-codex"}}}`,
		`{"timestamp":"2026-10-06T01:01:00.100Z","type":"turn_context","payload":{"model":"gpt-5.2-codex"}}`,
		`{"timestamp":"2026-10-06T01:01:00.100Z","type":"event_msg","payload":{"type":"user_message","message":"親の依頼"}}`,
		`{"timestamp":"2026-10-06T01:01:00.100Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1000,"cached_input_tokens":0,"output_tokens":100,"total_tokens":1100},"last_token_usage":{"input_tokens":1000,"cached_input_tokens":0,"output_tokens":100,"total_tokens":1100},"model_context_window":272000}}}`,
		// 子の行
		`{"timestamp":"2026-10-06T01:01:00.100Z","type":"event_msg","payload":{"type":"thread_settings_applied","thread_id":"thr-c","thread_settings":{"model":"gpt-5.2-codex-mini"}}}`,
		`{"timestamp":"2026-10-06T01:01:01.000Z","type":"turn_context","payload":{"model":"gpt-5.2-codex-mini"}}`,
		`{"timestamp":"2026-10-06T01:01:02.000Z","type":"event_msg","payload":{"type":"user_message","message":"子の依頼"}}`,
		`{"timestamp":"2026-10-06T01:01:30.000Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1300,"cached_input_tokens":0,"output_tokens":120,"total_tokens":1420},"last_token_usage":{"input_tokens":300,"cached_input_tokens":0,"output_tokens":20,"total_tokens":320},"model_context_window":272000}}}`,
	)
	// /fork したスレッド（親ではなく forked_from_id）は別のセッションで、写した依頼とトークンは数えない
	writeCodex(t, home, "thr-f",
		`{"timestamp":"2026-10-06T02:00:00.000Z","type":"session_meta","payload":{"id":"thr-f","forked_from_id":"thr-p","timestamp":"2026-10-06T02:00:00.000Z","cwd":"/Users/me/web"}}`,
		`{"timestamp":"2026-10-06T02:00:00.100Z","type":"event_msg","payload":{"type":"user_message","message":"親の依頼"}}`,
		`{"timestamp":"2026-10-06T02:00:00.100Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1000,"cached_input_tokens":0,"output_tokens":100,"total_tokens":1100},"last_token_usage":{"input_tokens":1000,"cached_input_tokens":0,"output_tokens":100,"total_tokens":1100},"model_context_window":272000}}}`,
		`{"timestamp":"2026-10-06T02:00:00.100Z","type":"event_msg","payload":{"type":"thread_settings_applied","thread_id":"thr-f","thread_settings":{"model":"gpt-5.2-codex"}}}`,
		`{"timestamp":"2026-10-06T02:00:05.000Z","type":"event_msg","payload":{"type":"user_message","message":"別の案を試す"}}`,
		`{"timestamp":"2026-10-06T02:00:30.000Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1500,"cached_input_tokens":0,"output_tokens":130,"total_tokens":1630},"last_token_usage":{"input_tokens":500,"cached_input_tokens":0,"output_tokens":30,"total_tokens":530},"model_context_window":272000}}}`,
	)
	checkCodexChild(t, home, "thr-p", "子の依頼", 300, 20)
	f := find(load(t, &Codex{Home: home}), "thr-f")
	if f == nil {
		t.Fatal("thr-f がない")
	}
	fs := f.Finish(15)
	if len(fs.Prompts) != 1 || fs.Prompts[0].Text != "別の案を試す" || fs.Usage.In != 500 || fs.Usage.Out != 30 {
		t.Errorf("フォーク: 依頼 = %+v, トークン = %+v（写した分は数えない）", fs.Prompts, fs.Usage.Tokens)
	}
}

// 印のない古い版で作ったサブエージェントのファイルを新しい版で再開すると、自分の行のあとに
// 自分のスレッド ID の thread_settings_applied を書く。これは写しの終わりではないので、それより前の自分の行も数える
// （写しは古い版の作りどおり、session_meta の時刻で分ける）。
func TestCodexResumedLegacySubagent(t *testing.T) {
	home := t.TempDir()
	writeCodex(t, home, "thr-p",
		`{"timestamp":"2026-10-06T01:00:00.000Z","type":"session_meta","payload":{"id":"thr-p","timestamp":"2026-10-06T01:00:00.000Z","cwd":"/Users/me/web"}}`,
		`{"timestamp":"2026-10-06T01:00:02.000Z","type":"event_msg","payload":{"type":"user_message","message":"親の依頼"}}`,
		`{"timestamp":"2026-10-06T01:00:20.000Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1000,"cached_input_tokens":0,"output_tokens":100,"total_tokens":1100},"last_token_usage":{"input_tokens":1000,"cached_input_tokens":0,"output_tokens":100,"total_tokens":1100},"model_context_window":272000}}}`,
	)
	writeCodex(t, home, "thr-c",
		`{"timestamp":"2026-10-06T01:01:00.000Z","type":"session_meta","payload":{"id":"thr-c","timestamp":"2026-10-06T01:01:00.000Z","cwd":"/Users/me/web","source":{"subagent":{"thread_spawn":{"parent_thread_id":"thr-p","depth":1,"agent_role":"explorer"}}}}}`,
		`{"timestamp":"2026-10-06T01:00:02.000Z","type":"event_msg","payload":{"type":"user_message","message":"親の依頼"}}`,
		`{"timestamp":"2026-10-06T01:00:20.000Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1000,"cached_input_tokens":0,"output_tokens":100,"total_tokens":1100},"last_token_usage":{"input_tokens":1000,"cached_input_tokens":0,"output_tokens":100,"total_tokens":1100},"model_context_window":272000}}}`,
		`{"timestamp":"2026-10-06T01:01:02.000Z","type":"event_msg","payload":{"type":"user_message","message":"子の依頼"}}`,
		`{"timestamp":"2026-10-06T01:01:30.000Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1300,"cached_input_tokens":0,"output_tokens":120,"total_tokens":1420},"last_token_usage":{"input_tokens":300,"cached_input_tokens":0,"output_tokens":20,"total_tokens":320},"model_context_window":272000}}}`,
		// 翌日、新しい版で再開した
		`{"timestamp":"2026-10-07T09:00:00.000Z","type":"event_msg","payload":{"type":"thread_settings_applied","thread_id":"thr-c","thread_settings":{"model":"gpt-5.2-codex-mini"}}}`,
		`{"timestamp":"2026-10-07T09:00:10.000Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1400,"cached_input_tokens":0,"output_tokens":125,"total_tokens":1525},"last_token_usage":{"input_tokens":100,"cached_input_tokens":0,"output_tokens":5,"total_tokens":105},"model_context_window":272000}}}`,
	)
	checkCodexChild(t, home, "thr-p", "子の依頼", 300+100, 20+5)
}

// checkCodexChild は、親のセッションの依頼とトークンが親の分だけで、サブエージェントには子の分だけが入っていることを確かめる。
func checkCodexChild(t *testing.T, home, parent, desc string, in, out float64) {
	t.Helper()
	p := find(load(t, &Codex{Home: home}), parent)
	if p == nil {
		t.Fatalf("%s がない", parent)
	}
	s := p.Finish(15)
	if len(s.Prompts) != 1 || s.Prompts[0].Text != "親の依頼" {
		t.Errorf("親の依頼 = %+v", s.Prompts)
	}
	if len(s.Subagents) != 1 {
		t.Fatalf("サブエージェント = %d", len(s.Subagents))
	}
	sa := s.Subagents[0]
	if sa.Desc != desc || sa.Usage.In != in || sa.Usage.Out != out {
		t.Errorf("サブエージェント = %q %+v, want %q in %v out %v（親から写した分は数えない）", sa.Desc, sa.Usage.Tokens, desc, in, out)
	}
	if s.Usage.In != 1000 || s.Usage.Out != 100 {
		t.Errorf("親のトークン = %+v（親の分だけ。サブエージェントの分は Subagents に入る）", s.Usage.Tokens)
	}
	if sa.Start == nil || *sa.Start < 1e9 {
		t.Errorf("サブエージェントの開始 = %v", sa.Start)
	}
}

// Units は、サブエージェントのファイルを親と同じまとまりにし、スレッド名を Tag に入れる。
// 見張るのは会話が入っている場所だけ（ログなどは見ない）。
func TestCodexUnits(t *testing.T) {
	c := &Codex{Home: codexHome(t)}
	us := c.Units()
	if len(us) != 2 {
		t.Fatalf("まとまり = %d, want 2（thr-main と thr-sub は一緒）", len(us))
	}
	if len(us[0].Files) != 2 || us[0].Tag != "ヘッダーのボタンの色" {
		t.Errorf("thr-main のまとまり = %+v", us[0])
	}
	if len(us[1].Files) != 1 || !strings.HasSuffix(us[1].Key, ".zst") {
		t.Errorf("thr-new のまとまり = %+v", us[1])
	}
	for _, p := range WatchPaths(c) {
		if p == c.Home || strings.HasPrefix(filepath.Base(p), "log") {
			t.Errorf("見張る場所に %s が入っている", p)
		}
	}
	// 親のファイルがなければ、子が自分のまとまりになる
	os.Remove(us[0].Files[0])
	us = c.Units()
	if len(us) != 2 || len(us[0].Files) != 1 || !strings.Contains(us[0].Key, "thr-sub") {
		t.Errorf("親がないとき = %+v", us)
	}
}

// Codex の応答: event_msg の agent_message と、新しい形（item_completed）・古い形（response_item）の
// どれからも、1 つの依頼につき最後の文を拾う。
func TestCodexReplies(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "sessions", "2026", "09", "30")
	os.MkdirAll(dir, 0o755)
	lines := []string{
		`{"timestamp":"2026-09-30T01:00:00.000Z","type":"session_meta","payload":{"id":"thr-r","timestamp":"2026-09-30T01:00:00.000Z","cwd":"/Users/me/web"}}`,
		`{"timestamp":"2026-09-30T01:00:10.000Z","type":"event_msg","payload":{"type":"user_message","message":"ボタンの色を直して"}}`,
		`{"timestamp":"2026-09-30T01:00:20.000Z","type":"event_msg","payload":{"type":"agent_message","message":"見てみます"}}`,
		`{"timestamp":"2026-09-30T01:00:40.000Z","type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"直しました"}]}}`,
		// developer は Codex が足す指示で、応答ではない
		`{"timestamp":"2026-09-30T01:00:50.000Z","type":"response_item","payload":{"type":"message","role":"developer","content":[{"type":"input_text","text":"<permissions instructions>sandbox</permissions instructions>"}]}}`,
		`{"timestamp":"2026-09-30T01:01:00.000Z","type":"event_msg","payload":{"type":"item_completed","item":{"type":"UserMessage","id":"u2","content":[{"type":"text","text":"テストも足して","text_elements":[]}]}}}`,
		`{"timestamp":"2026-09-30T01:01:30.000Z","type":"event_msg","payload":{"type":"item_completed","item":{"type":"AgentMessage","id":"a2","content":[{"type":"Text","text":"足して通しました"}]}}}`,
		`{"timestamp":"2026-09-30T01:01:40.000Z","type":"response_item","payload":{"type":"message","role":"developer","content":[{"type":"input_text","text":"<collaboration_mode>default</collaboration_mode>"}]}}`,
	}
	os.WriteFile(filepath.Join(dir, "rollout-2026-09-30T10-00-00-thr-r.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o644)
	bs := load(t, &Codex{Home: home})
	if len(bs) != 1 {
		t.Fatalf("セッション数 = %d, want 1", len(bs))
	}
	s := bs[0].Finish(15)
	if len(s.Prompts) != 2 {
		t.Fatalf("依頼 = %d, want 2", len(s.Prompts))
	}
	if r := s.Prompts[0].Reply; r == nil || r.Text != "直しました" {
		t.Errorf("1 件目の応答 = %+v, want 直しました（同じターンの前の文は残さない）", r)
	}
	if r := s.Prompts[1].Reply; r == nil || r.Text != "足して通しました" {
		t.Errorf("2 件目の応答 = %+v", r)
	}
}

// nativeEn は参考指標を英語のラベルで引けるようにする。
func nativeEn(f *core.Session) map[string]nativeValue {
	out := map[string]nativeValue{}
	for _, v := range aggregateNative(f.Source, f.Meas) {
		out[v.LabelEn] = v
	}
	return out
}

// 利用上限に当たったことは 2 か所に残る。token_count.rate_limits.rate_limit_reached_type（429 の usage_limit_reached）と、
// 止まったターンの task_complete.error.codex_error_info（usage_limit_exceeded・rate_limit_exceeded）。
// 会話が長すぎる（context_window_exceeded）や Codex 自身の予算（session_budget_exceeded）は数えない。
// サブエージェントが当たったものは親のセッションに入れる。
func TestCodexLimitHits(t *testing.T) {
	home := t.TempDir()
	reached := `"rate_limits":{"limit_id":"codex","primary":{"used_percent":100,"window_minutes":300,"resets_at":1791262800},"secondary":null,"credits":null,"plan_type":"plus","rate_limit_reached_type":"rate_limit_reached"}`
	writeCodex(t, home, "thr-lim",
		`{"timestamp":"2026-10-06T00:00:00.000Z","type":"session_meta","payload":{"id":"thr-lim","timestamp":"2026-10-06T00:00:00.000Z","cwd":"/Users/me/web"}}`,
		`{"timestamp":"2026-10-06T00:00:10.000Z","type":"event_msg","payload":{"type":"user_message","message":"直して"}}`,
		`{"timestamp":"2026-10-06T00:01:00.000Z","type":"event_msg","payload":{"type":"token_count","info":null,`+reached+`}}`,
		`{"timestamp":"2026-10-06T00:01:01.000Z","type":"event_msg","payload":{"type":"task_complete","turn_id":"t1","last_agent_message":null,"error":{"message":"You've hit your usage limit.","codex_error_info":"usage_limit_exceeded"}}}`,
		// 同じスナップショットの書き直し（1 分より後でも数えない）
		`{"timestamp":"2026-10-06T00:03:00.000Z","type":"event_msg","payload":{"type":"token_count","info":null,`+reached+`}}`,
		`{"timestamp":"2026-10-06T00:10:00.000Z","type":"event_msg","payload":{"type":"task_complete","turn_id":"t2","error":{"message":"too long","codex_error_info":"context_window_exceeded"}}}`,
		`{"timestamp":"2026-10-06T00:12:00.000Z","type":"event_msg","payload":{"type":"task_complete","turn_id":"t3","error":{"message":"budget","codex_error_info":"session_budget_exceeded"}}}`,
		`{"timestamp":"2026-10-06T00:14:00.000Z","type":"event_msg","payload":{"type":"task_complete","turn_id":"t4","error":{"message":"retry","codex_error_info":{"response_too_many_failed_attempts":{"http_status_code":503}}}}}`,
		`{"timestamp":"2026-10-06T00:20:00.000Z","type":"event_msg","payload":{"type":"task_complete","turn_id":"t5","error":{"message":"Rate limit reached","codex_error_info":"rate_limit_exceeded"}}}`,
		// API の使用額の上限（キー・プロジェクト・組織）
		`{"timestamp":"2026-10-06T00:30:00.000Z","type":"event_msg","payload":{"type":"task_complete","turn_id":"t6","error":{"message":"spend","codex_error_info":"api_key_spend_limit_exceeded"}}}`,
		`{"timestamp":"2026-10-06T00:40:00.000Z","type":"event_msg","payload":{"type":"task_complete","turn_id":"t7","error":{"message":"spend","codex_error_info":"project_spend_limit_exceeded"}}}`,
		`{"timestamp":"2026-10-06T00:50:00.000Z","type":"event_msg","payload":{"type":"task_complete","turn_id":"t8","error":{"message":"spend","codex_error_info":"organization_spend_limit_exceeded"}}}`,
		// 組織のゲートウェイの使用額の上限（0.178 から）
		`{"timestamp":"2026-10-06T01:00:00.000Z","type":"event_msg","payload":{"type":"task_complete","turn_id":"t9","error":{"message":"spend","codex_error_info":"gateway_spend_limit_exceeded"}}}`,
	)
	writeCodex(t, home, "thr-lim-sub",
		`{"timestamp":"2026-10-06T00:04:00.000Z","type":"session_meta","payload":{"id":"thr-lim-sub","timestamp":"2026-10-06T00:04:00.000Z","cwd":"/Users/me/web","source":{"subagent":{"thread_spawn":{"parent_thread_id":"thr-lim","agent_role":"explorer"}}}}}`,
		`{"timestamp":"2026-10-06T00:05:00.000Z","type":"event_msg","payload":{"type":"task_complete","turn_id":"s1","error":{"message":"limit","codex_error_info":"usage_limit_exceeded"}}}`,
	)
	bs := load(t, &Codex{Home: home})
	if len(bs) != 1 {
		t.Fatalf("sessions = %d, want 1", len(bs))
	}
	got := bs[0].Finish(15).Limits
	base := float64(1791244800) // 2026-10-06T00:00:00Z
	want := []float64{base + 60, base + 300, base + 1200, base + 1800, base + 2400, base + 3000, base + 3600}
	if len(got) != len(want) {
		t.Fatalf("limits = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("limits = %v, want %v", got, want)
			break
		}
	}
}

// 利用上限に当たったときの解除の時刻（#570）。当たったスナップショットの、使用率が 100% 以上の枠の resets_at を取る。
// 両方の枠が当たっていれば遅いほう。当たった枠がない（クレジットの使い切りなど）・resets_at がない・当たる前の時刻なら取らない。
// 1 分以内に続いたターンのエラー（解除の時刻なし）とは 1 回にまとめ、時刻は残す。サブエージェントのものも親に時刻ごと入れる。
func TestCodexLimitResetAt(t *testing.T) {
	home := t.TempDir()
	base := float64(1791244800) // 2026-10-06T00:00:00Z
	tc := func(at, rl string) string {
		return `{"timestamp":"` + at + `","type":"event_msg","payload":{"type":"token_count","info":null,"rate_limits":` + rl + `}}`
	}
	writeCodex(t, home, "thr-rs",
		`{"timestamp":"2026-10-06T00:00:00.000Z","type":"session_meta","payload":{"id":"thr-rs","timestamp":"2026-10-06T00:00:00.000Z","cwd":"/Users/me/web"}}`,
		`{"timestamp":"2026-10-06T00:00:10.000Z","type":"event_msg","payload":{"type":"user_message","message":"直して"}}`,
		// ターンのエラーが先、スナップショットが 1 分以内にあと: 1 回にまとめ、解除の時刻はスナップショットから
		`{"timestamp":"2026-10-06T00:01:00.000Z","type":"event_msg","payload":{"type":"task_complete","turn_id":"t1","error":{"message":"limit","codex_error_info":"usage_limit_exceeded"}}}`,
		tc("2026-10-06T00:01:05.000Z", `{"limit_id":"codex","primary":{"used_percent":100,"window_minutes":300,"resets_at":1791262800},"secondary":{"used_percent":40,"window_minutes":10080,"resets_at":1791800000},"rate_limit_reached_type":"rate_limit_reached"}`),
		// 両方の枠が 100% 以上（101% もありうる）: 遅いほう
		tc("2026-10-06T01:00:00.000Z", `{"limit_id":"codex","primary":{"used_percent":101.5,"window_minutes":300,"resets_at":1791262800},"secondary":{"used_percent":100,"window_minutes":10080,"resets_at":1791800000},"rate_limit_reached_type":"rate_limit_reached"}`),
		// 100% の枠がない（クレジットの使い切り）: 時刻なし
		tc("2026-10-06T02:00:00.000Z", `{"limit_id":"codex","primary":{"used_percent":30,"window_minutes":300,"resets_at":1791270000},"secondary":null,"credits":{"has_credits":false,"balance":"0"},"rate_limit_reached_type":"workspace_member_credits_depleted"}`),
		// resets_at がない・当たった時刻より前・文字列: 時刻なし
		tc("2026-10-06T03:00:00.000Z", `{"primary":{"used_percent":100,"window_minutes":300},"rate_limit_reached_type":"rate_limit_reached"}`),
		tc("2026-10-06T04:00:00.000Z", `{"primary":{"used_percent":100,"window_minutes":300,"resets_at":1791244000},"rate_limit_reached_type":"rate_limit_reached"}`),
		tc("2026-10-06T05:00:00.000Z", `{"primary":{"used_percent":100,"window_minutes":300,"resets_at":"<b>soon</b>"},"rate_limit_reached_type":"rate_limit_reached"}`),
		// 大きすぎる・配列・1 年より先: 時刻なし。小数はそのまま
		tc("2026-10-06T06:00:00.000Z", `{"primary":{"used_percent":100,"window_minutes":300,"resets_at":1e15},"rate_limit_reached_type":"rate_limit_reached"}`),
		tc("2026-10-06T07:00:00.000Z", `{"primary":{"used_percent":100,"window_minutes":300,"resets_at":[1791262800]},"rate_limit_reached_type":"rate_limit_reached"}`),
		tc("2026-10-06T08:00:00.000Z", `{"primary":{"used_percent":100,"window_minutes":300,"resets_at":1825000000},"rate_limit_reached_type":"rate_limit_reached"}`),
		tc("2026-10-06T09:00:00.000Z", `{"primary":{"used_percent":100,"window_minutes":300,"resets_at":1791284400.5},"rate_limit_reached_type":"rate_limit_reached"}`),
	)
	writeCodex(t, home, "thr-rs-sub",
		`{"timestamp":"2026-10-06T00:30:00.000Z","type":"session_meta","payload":{"id":"thr-rs-sub","timestamp":"2026-10-06T00:30:00.000Z","cwd":"/Users/me/web","source":{"subagent":{"thread_spawn":{"parent_thread_id":"thr-rs","agent_role":"explorer"}}}}}`,
		tc("2026-10-06T00:30:10.000Z", `{"limit_id":"codex","primary":{"used_percent":100,"window_minutes":300,"resets_at":1791264000},"rate_limit_reached_type":"rate_limit_reached"}`),
	)
	bs := load(t, &Codex{Home: home})
	if len(bs) != 1 {
		t.Fatalf("sessions = %d, want 1", len(bs))
	}
	s := bs[0].Finish(15)
	wantT := []float64{base + 60, base + 1810, base + 3600, base + 7200, base + 10800, base + 14400, base + 18000, base + 21600, base + 25200, base + 28800, base + 32400}
	wantAt := []float64{1791262800, 1791264000, 1791800000, 0, 0, 0, 0, 0, 0, 0, 1791284400.5}
	if fmt.Sprint(s.Limits) != fmt.Sprint(wantT) || fmt.Sprint(s.LimitResetAt) != fmt.Sprint(wantAt) {
		t.Errorf("limits = %v resets = %v, want %v %v", s.Limits, s.LimitResetAt, wantT, wantAt)
	}
	if len(s.LimitResets) != 0 {
		t.Errorf("limitResets = %v, want none（Codex には解除の時刻の文がない）", s.LimitResets)
	}
}

// ワークスペースの一人あたりの上限（spend control）に当たったときは、5 時間・週の枠が 100% でなくても、
// individual_limit.resets_at が解除の時刻（protocol.rs の SpendControlLimitSnapshot）。クレジットの使い切りには時刻がない。
// 枠が 100% 以上なら、これまでどおり枠の resets_at を使う。
func TestCodexSpendCapResetAt(t *testing.T) {
	home := t.TempDir()
	tc := func(at, rl string) string {
		return `{"timestamp":"` + at + `","type":"event_msg","payload":{"type":"token_count","info":null,"rate_limits":` + rl + `}}`
	}
	writeCodex(t, home, "thr-cap",
		`{"timestamp":"2026-10-06T00:00:00.000Z","type":"session_meta","payload":{"id":"thr-cap","timestamp":"2026-10-06T00:00:00.000Z","cwd":"/Users/me/web"}}`,
		`{"timestamp":"2026-10-06T00:00:10.000Z","type":"event_msg","payload":{"type":"user_message","message":"直して"}}`,
		tc("2026-10-06T01:00:00.000Z", `{"limit_id":"codex","primary":{"used_percent":20,"window_minutes":300,"resets_at":1791262800},"individual_limit":{"limit":"100","used":"100","remaining_percent":0,"resets_at":1791849600},"spend_control_reached":true,"rate_limit_reached_type":"workspace_member_usage_limit_reached"}`),
		tc("2026-10-06T02:00:00.000Z", `{"limit_id":"codex","primary":{"used_percent":21,"window_minutes":300,"resets_at":1791262800},"individual_limit":{"limit":"100","used":"100","remaining_percent":0,"resets_at":1791936000},"rate_limit_reached_type":"workspace_owner_usage_limit_reached"}`),
		// クレジットの使い切り: individual_limit があっても時刻なし
		tc("2026-10-06T03:00:00.000Z", `{"limit_id":"codex","primary":{"used_percent":22,"window_minutes":300},"individual_limit":{"limit":"100","used":"10","remaining_percent":90,"resets_at":1791936000},"rate_limit_reached_type":"workspace_member_credits_depleted"}`),
		// 枠が 100%: 枠の resets_at
		tc("2026-10-06T04:00:00.000Z", `{"limit_id":"codex","primary":{"used_percent":100,"window_minutes":300,"resets_at":1791277200},"individual_limit":{"limit":"100","used":"100","remaining_percent":0,"resets_at":1791936000},"rate_limit_reached_type":"workspace_member_usage_limit_reached"}`),
	)
	bs := load(t, &Codex{Home: home})
	if len(bs) != 1 {
		t.Fatalf("sessions = %d, want 1", len(bs))
	}
	s := bs[0].Finish(15)
	wantAt := []float64{1791849600, 1791936000, 0, 1791277200}
	if fmt.Sprint(s.LimitResetAt) != fmt.Sprint(wantAt) {
		t.Errorf("resets = %v, want %v (limits at %v)", s.LimitResetAt, wantAt, s.Limits)
	}
}

// turn_aborted の reason が interrupted のときだけ、人が止めたとして数える。
func TestCodexInterrupted(t *testing.T) {
	home := t.TempDir()
	writeCodex(t, home, "thr-int",
		`{"timestamp":"2026-10-06T00:00:00.000Z","type":"session_meta","payload":{"id":"thr-int","timestamp":"2026-10-06T00:00:00.000Z","cwd":"/Users/me/web"}}`,
		`{"timestamp":"2026-10-06T00:00:10.000Z","type":"event_msg","payload":{"type":"user_message","message":"直して"}}`,
		`{"timestamp":"2026-10-06T00:00:30.000Z","type":"event_msg","payload":{"type":"turn_aborted","turn_id":"t1","reason":"interrupted","duration_ms":20000}}`,
		`{"timestamp":"2026-10-06T00:01:00.000Z","type":"event_msg","payload":{"type":"turn_aborted","turn_id":"t2","reason":"replaced"}}`,
		`{"timestamp":"2026-10-06T00:02:00.000Z","type":"event_msg","payload":{"type":"turn_aborted","turn_id":"t3","reason":"review_ended"}}`,
		`{"timestamp":"2026-10-06T00:03:00.000Z","type":"event_msg","payload":{"type":"turn_aborted","reason":"budget_limited"}}`,
	)
	bs := load(t, &Codex{Home: home})
	if len(bs) != 1 {
		t.Fatalf("sessions = %d, want 1", len(bs))
	}
	s := bs[0].Finish(15)
	if s.Interrupts != 1 || len(s.InterruptsAt) != 1 || s.InterruptsAt[0] != 1791244800+30 {
		t.Errorf("interrupts = %d %v, want 1 at +30s", s.Interrupts, s.InterruptsAt)
	}
	if len(s.Prompts) != 1 {
		t.Errorf("prompts = %d, want 1（中断は依頼に数えない）", len(s.Prompts))
	}
}

// rate_limits の primary と secondary を、枠の長さ（window_minutes）ごとの指標にする。
// limit_id が codex 以外のもの（モデルごとの別の枠）は使わない。window_minutes がなければ primary / secondary の名前で出す。
func TestCodexRateLimitWindows(t *testing.T) {
	home := t.TempDir()
	writeCodex(t, home, "thr-rl",
		`{"timestamp":"2026-10-06T00:00:00.000Z","type":"session_meta","payload":{"id":"thr-rl","timestamp":"2026-10-06T00:00:00.000Z","cwd":"/Users/me/web"}}`,
		`{"timestamp":"2026-10-06T00:00:10.000Z","type":"event_msg","payload":{"type":"user_message","message":"直して"}}`,
		`{"timestamp":"2026-10-06T00:00:20.000Z","type":"event_msg","payload":{"type":"token_count","info":null,"rate_limits":{"limit_id":"codex","primary":{"used_percent":40,"window_minutes":300},"secondary":{"used_percent":12,"window_minutes":10080}}}}`,
		`{"timestamp":"2026-10-06T00:00:30.000Z","type":"event_msg","payload":{"type":"token_count","info":null,"rate_limits":{"limit_id":"codex_other","primary":{"used_percent":95,"window_minutes":300},"secondary":{"used_percent":90,"window_minutes":10080}}}}`,
		// 古い版は limit_id を書かない
		`{"timestamp":"2026-10-06T00:00:40.000Z","type":"event_msg","payload":{"type":"token_count","info":null,"rate_limits":{"primary":{"used_percent":55,"window_minutes":299},"secondary":{"used_percent":20}}}}`,
		`{"timestamp":"2026-10-06T00:00:50.000Z","type":"event_msg","payload":{"type":"token_count","info":null,"rate_limits":{"primary":{"used_percent":7}}}}`,
	)
	bs := load(t, &Codex{Home: home})
	n := nativeEn(bs[0].Finish(15))
	for label, want := range map[string]float64{
		"Peak 5-hour limit usage":         55,
		"Peak weekly limit usage":         12,
		"Peak rate-limit usage":           7,
		"Peak secondary rate-limit usage": 20,
	} {
		if v, ok := n[label]; !ok || v.V != want {
			t.Errorf("%s = %+v, want %v", label, v, want)
		}
	}
	if _, ok := n["Peak daily limit usage"]; ok {
		t.Error("記録のない枠は出さない")
	}
}

// task_complete（turn_complete とも書く）の time_to_first_token_ms と duration_ms から、ターンの時間の中央値を出す。
// エラーで止まったターンは数えない。古い版は値がないので出さない。
func TestCodexTurnTiming(t *testing.T) {
	home := t.TempDir()
	writeCodex(t, home, "thr-time",
		`{"timestamp":"2026-10-06T00:00:00.000Z","type":"session_meta","payload":{"id":"thr-time","timestamp":"2026-10-06T00:00:00.000Z","cwd":"/Users/me/web"}}`,
		`{"timestamp":"2026-10-06T00:00:10.000Z","type":"event_msg","payload":{"type":"user_message","message":"直して"}}`,
		`{"timestamp":"2026-10-06T00:00:20.000Z","type":"event_msg","payload":{"type":"task_complete","turn_id":"t1","last_agent_message":"ok","started_at":1791244810,"completed_at":1791244820,"duration_ms":10000,"time_to_first_token_ms":1500}}`,
		`{"timestamp":"2026-10-06T00:01:00.000Z","type":"event_msg","payload":{"type":"turn_complete","turn_id":"t2","duration_ms":20000,"time_to_first_token_ms":2500}}`,
		`{"timestamp":"2026-10-06T00:02:00.000Z","type":"event_msg","payload":{"type":"task_complete","turn_id":"t3","duration_ms":30000,"time_to_first_token_ms":3500}}`,
		`{"timestamp":"2026-10-06T00:03:00.000Z","type":"event_msg","payload":{"type":"task_complete","turn_id":"t4","duration_ms":100,"error":{"message":"bad","codex_error_info":"bad_request"}}}`,
		`{"timestamp":"2026-10-06T00:04:00.000Z","type":"event_msg","payload":{"type":"task_complete","turn_id":"t5","last_agent_message":"old"}}`,
	)
	bs := load(t, &Codex{Home: home})
	n := nativeEn(bs[0].Finish(15))
	if v := n["Time to first token (median)"]; v.V != 2.5 || v.N != 3 {
		t.Errorf("ttft = %+v, want 2.5s from 3", v)
	}
	if v := n["Turn duration (median)"]; v.V != 20 || v.N != 3 {
		t.Errorf("duration = %+v, want 20s from 3", v)
	}

	old := t.TempDir()
	writeCodex(t, old, "thr-old",
		`{"timestamp":"2026-10-06T00:00:00.000Z","type":"session_meta","payload":{"id":"thr-old","timestamp":"2026-10-06T00:00:00.000Z","cwd":"/Users/me/web"}}`,
		`{"timestamp":"2026-10-06T00:00:20.000Z","type":"event_msg","payload":{"type":"task_complete","turn_id":"t1","last_agent_message":"ok"}}`,
	)
	if n := nativeEn(load(t, &Codex{Home: old})[0].Finish(15)); len(n) != 0 {
		t.Errorf("値のない版では出さない: %+v", n)
	}
}

// 新しい版は応答ごとのモデル（token_usage_record の model）を書き、料金はそのモデルで数える。直後の token_count の
// model_context_window も同じモデルの分として覚え、「長い会話」の目安（CtxWindow）がそのモデルで引けるようにする。
func TestCodexContextWindowByRecordModel(t *testing.T) {
	home := t.TempDir()
	usage := `{"input_tokens":140000,"cached_input_tokens":0,"output_tokens":2000,"reasoning_output_tokens":0,"total_tokens":142000}`
	writeCodex(t, home, "thr-step",
		`{"timestamp":"2026-10-06T00:00:00.000Z","type":"session_meta","payload":{"id":"thr-step","timestamp":"2026-10-06T00:00:00.000Z","cwd":"/Users/me/web"}}`,
		`{"timestamp":"2026-10-06T00:00:01.000Z","type":"turn_context","payload":{"model":"gpt-6-sol"}}`,
		`{"timestamp":"2026-10-06T00:00:10.000Z","type":"event_msg","payload":{"type":"user_message","message":"直して"}}`,
		`{"timestamp":"2026-10-06T00:00:20.000Z","type":"token_usage_record","payload":{"thread_id":"thr-step","response_id":"r1","model":"gpt-6-sol-mini","usage":`+usage+`}}`,
		`{"timestamp":"2026-10-06T00:00:20.000Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":`+usage+`,"last_token_usage":`+usage+`,"model_context_window":272000},"rate_limits":null}}`,
	)
	if w := load(t, &Codex{Home: home})[0].Finish(15).CtxWindow; w != 272000 {
		t.Errorf("ctxWindow = %v, want 272000（応答のモデルで引く）", w)
	}
}

// コンテキストの使用率は Codex の表示と同じく (last.total_tokens - 12000) / (上限 - 12000)。
// あふれたあとに Codex が書く token_count（total が上限と同じで、ほかは 0）は 100% とし、応答には数えない。
func TestCodexContextUsage(t *testing.T) {
	home := t.TempDir()
	writeCodex(t, home, "thr-ctx",
		`{"timestamp":"2026-10-06T00:00:00.000Z","type":"session_meta","payload":{"id":"thr-ctx","timestamp":"2026-10-06T00:00:00.000Z","cwd":"/Users/me/web"}}`,
		`{"timestamp":"2026-10-06T00:00:10.000Z","type":"event_msg","payload":{"type":"user_message","message":"直して"}}`,
		`{"timestamp":"2026-10-06T00:00:20.000Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":140000,"cached_input_tokens":0,"output_tokens":2000,"reasoning_output_tokens":0,"total_tokens":142000},"last_token_usage":{"input_tokens":140000,"cached_input_tokens":0,"output_tokens":2000,"reasoning_output_tokens":0,"total_tokens":142000},"model_context_window":272000},"rate_limits":null}}`,
	)
	n := nativeEn(load(t, &Codex{Home: home})[0].Finish(15))
	if v := n["Peak context usage"]; v.V != 50 { // (142000 - 12000) / (272000 - 12000)
		t.Errorf("context = %+v, want 50%%", v)
	}
	if w := load(t, &Codex{Home: home})[0].Finish(15).CtxWindow; w != 272000 {
		t.Errorf("ctxWindow = %v, want 272000（model_context_window。「長い会話」の目安に使う）", w)
	}

	full := t.TempDir()
	writeCodex(t, full, "thr-full",
		`{"timestamp":"2026-10-06T00:00:00.000Z","type":"session_meta","payload":{"id":"thr-full","timestamp":"2026-10-06T00:00:00.000Z","cwd":"/Users/me/web"}}`,
		`{"timestamp":"2026-10-06T00:00:10.000Z","type":"event_msg","payload":{"type":"user_message","message":"直して"}}`,
		`{"timestamp":"2026-10-06T00:00:20.000Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":140000,"cached_input_tokens":0,"output_tokens":2000,"reasoning_output_tokens":0,"total_tokens":142000},"last_token_usage":{"input_tokens":140000,"cached_input_tokens":0,"output_tokens":2000,"reasoning_output_tokens":0,"total_tokens":142000},"model_context_window":272000},"rate_limits":null}}`,
		// fill_to_context_window: total は上限だけ、last は上限までの残りだけ
		`{"timestamp":"2026-10-06T00:00:30.000Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":0,"cached_input_tokens":0,"output_tokens":0,"reasoning_output_tokens":0,"total_tokens":272000},"last_token_usage":{"input_tokens":0,"cached_input_tokens":0,"output_tokens":0,"reasoning_output_tokens":0,"total_tokens":130000},"model_context_window":272000},"rate_limits":null}}`,
		`{"timestamp":"2026-10-06T00:00:31.000Z","type":"event_msg","payload":{"type":"task_complete","turn_id":"t1","error":{"message":"too long","codex_error_info":"context_window_exceeded"}}}`,
	)
	f := load(t, &Codex{Home: full})[0].Finish(15)
	n = nativeEn(f)
	if v := n["Peak context usage"]; v.V != 100 {
		t.Errorf("context after overflow = %+v, want 100%%", v)
	}
	if v := n["Responses"]; v.V != 1 {
		t.Errorf("responses = %+v, want 1（満杯の印は応答ではない）", v)
	}
	if f.Usage.In != 140000 || f.Usage.Out != 2000 {
		t.Errorf("tokens = %+v", f.Usage.Tokens)
	}
	if len(f.Limits) != 0 {
		t.Errorf("limits = %v（会話が長すぎるのは利用上限ではない）", f.Limits)
	}
}

// Codex はファイルを apply_patch で変える。引数はパッチの文なので、その中のファイル名を編集したファイルにする。
// 自由形式のツール（custom_tool_call の input）、関数（arguments の input）、シェルから（argv とヒアドキュメント）の形がある。
func TestCodexApplyPatchFiles(t *testing.T) {
	home := t.TempDir()
	writeCodex(t, home, "thr-patch",
		`{"timestamp":"2026-10-06T00:00:00.000Z","type":"session_meta","payload":{"id":"thr-patch","timestamp":"2026-10-06T00:00:00.000Z","cwd":"/Users/me/web"}}`,
		`{"timestamp":"2026-10-06T00:00:10.000Z","type":"event_msg","payload":{"type":"user_message","message":"直して"}}`,
		`{"timestamp":"2026-10-06T00:00:11.000Z","type":"response_item","payload":{"type":"custom_tool_call","call_id":"c1","name":"apply_patch","input":"*** Begin Patch\n*** Update File: src/a.go\n@@\n-x\n+y\n*** Move to: src/b.go\n*** Add File: docs/new.md\n+hi\n*** End Patch"}}`,
		`{"timestamp":"2026-10-06T00:00:12.000Z","type":"response_item","payload":{"type":"function_call","call_id":"c2","name":"apply_patch","arguments":"{\"input\":\"*** Begin Patch\\n*** Delete File: old.txt\\n*** End Patch\"}"}}`,
		`{"timestamp":"2026-10-06T00:00:13.000Z","type":"response_item","payload":{"type":"function_call","call_id":"c3","name":"shell","arguments":"{\"command\":[\"bash\",\"-lc\",\"apply_patch <<'EOF'\\n*** Begin Patch\\n*** Update File: README.md\\n@@\\n-a\\n+b\\n*** End Patch\\nEOF\"]}"}}`,
		`{"timestamp":"2026-10-06T00:00:14.000Z","type":"response_item","payload":{"type":"function_call","call_id":"c4","name":"shell","arguments":"{\"command\":[\"apply_patch\",\"*** Begin Patch\\n*** Add File: x.txt\\n+1\\n*** End Patch\"]}"}}`,
		// パッチでないもの（apply_patch の名前を探すだけのコマンド、Begin Patch のない文）は数えない
		`{"timestamp":"2026-10-06T00:00:15.000Z","type":"response_item","payload":{"type":"function_call","call_id":"c5","name":"shell","arguments":"{\"command\":[\"bash\",\"-lc\",\"rg 'Update File: nope.go' apply_patch\"]}"}}`,
		`{"timestamp":"2026-10-06T00:00:16.000Z","type":"response_item","payload":{"type":"custom_tool_call","call_id":"c6","name":"other","input":"*** Begin Patch\n*** Add File: nope2.go\n*** End Patch"}}`,
	)
	f := load(t, &Codex{Home: home})[0].Finish(15)
	want := []string{"README.md", "docs/new.md", "old.txt", "src/a.go", "src/b.go", "x.txt"}
	if strings.Join(f.Files, ",") != strings.Join(want, ",") || f.NFiles != len(want) {
		t.Errorf("files = %v (%d), want %v", f.Files, f.NFiles, want)
	}
}

// 古い版（token_count だけ）で始めて新しい版で再開すると、同じファイルに token_usage_record が足される
// （rollout の recorder.rs の Resume は追記）。最初の token_usage_record より前は token_count から数え、
// そこからは token_usage_record から数える。新しい版は同じ応答を token_usage_record と token_count の両方に書く（記録が先）ので、
// 境目より後の token_count は数えない。
func TestCodexResumedAfterUpgrade(t *testing.T) {
	home := t.TempDir()
	writeCodex(t, home, "thr-up",
		`{"timestamp":"2026-10-06T00:00:00.000Z","type":"session_meta","payload":{"id":"thr-up","timestamp":"2026-10-06T00:00:00.000Z","cwd":"/Users/me/web"}}`,
		`{"timestamp":"2026-10-06T00:00:01.000Z","type":"turn_context","payload":{"model":"gpt-5.2-codex"}}`,
		`{"timestamp":"2026-10-06T00:00:02.000Z","type":"event_msg","payload":{"type":"user_message","message":"直して"}}`,
		`{"timestamp":"2026-10-06T00:00:10.000Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1000,"cached_input_tokens":0,"output_tokens":100,"reasoning_output_tokens":0,"total_tokens":1100},"last_token_usage":{"input_tokens":1000,"cached_input_tokens":0,"output_tokens":100,"reasoning_output_tokens":0,"total_tokens":1100},"model_context_window":272000},"rate_limits":null}}`,
		`{"timestamp":"2026-10-06T00:00:20.000Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":3000,"cached_input_tokens":0,"output_tokens":300,"reasoning_output_tokens":0,"total_tokens":3300},"last_token_usage":{"input_tokens":2000,"cached_input_tokens":0,"output_tokens":200,"reasoning_output_tokens":0,"total_tokens":2200},"model_context_window":272000},"rate_limits":null}}`,
		// ここから新しい版で再開
		`{"timestamp":"2026-10-07T00:00:00.000Z","type":"event_msg","payload":{"type":"user_message","message":"続けて"}}`,
		`{"timestamp":"2026-10-07T00:00:10.000Z","type":"token_usage_record","payload":{"thread_id":"thr-up","response_id":"r3","usage":{"input_tokens":4000,"cached_input_tokens":0,"output_tokens":400,"reasoning_output_tokens":0,"total_tokens":4400}}}`,
		`{"timestamp":"2026-10-07T00:00:10.000Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":7000,"cached_input_tokens":0,"output_tokens":700,"reasoning_output_tokens":0,"total_tokens":7700},"last_token_usage":{"input_tokens":4000,"cached_input_tokens":0,"output_tokens":400,"reasoning_output_tokens":0,"total_tokens":4400},"model_context_window":272000},"rate_limits":null}}`,
		`{"timestamp":"2026-10-07T00:00:20.000Z","type":"token_usage_record","payload":{"thread_id":"thr-up","response_id":"r4","usage":{"input_tokens":8000,"cached_input_tokens":0,"output_tokens":800,"reasoning_output_tokens":0,"total_tokens":8800}}}`,
		`{"timestamp":"2026-10-07T00:00:20.000Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":15000,"cached_input_tokens":0,"output_tokens":1500,"reasoning_output_tokens":0,"total_tokens":16500},"last_token_usage":{"input_tokens":8000,"cached_input_tokens":0,"output_tokens":800,"reasoning_output_tokens":0,"total_tokens":8800},"model_context_window":272000},"rate_limits":null}}`,
	)
	f := load(t, &Codex{Home: home})[0].Finish(15)
	if f.Usage.In != 1000+2000+4000+8000 || f.Usage.Out != 100+200+400+800 {
		t.Errorf("tokens = %+v, want in 15000 out 1500（再開の前も数え、境目で重ねない）", f.Usage.Tokens)
	}
	n := nativeEn(f)
	if v := n["Responses"]; v.V != 4 {
		t.Errorf("responses = %+v, want 4", v)
	}
	if v := n["Peak context usage"]; v.N == 0 {
		t.Errorf("context = %+v（token_count から読む）", v)
	}
}

// user_message のない古い版は response_item の user を依頼にする。Codex が足した <environment_context>・
// <user_instructions> などのタグや「# AGENTS.md instructions」の指示は依頼に数えない。
func TestCodexFallbackInjected(t *testing.T) {
	home := t.TempDir()
	writeCodex(t, home, "thr-old",
		`{"timestamp":"2026-10-06T00:00:00.000Z","type":"session_meta","payload":{"id":"thr-old","timestamp":"2026-10-06T00:00:00.000Z","cwd":"/Users/me/web"}}`,
		`{"timestamp":"2026-10-06T00:00:01.000Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"# AGENTS.md instructions for /Users/me/web\n\n<INSTRUCTIONS>\nUse tabs.\n</INSTRUCTIONS>"}]}}`,
		`{"timestamp":"2026-10-06T00:00:01.000Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"<user_instructions>\nBe brief.\n</user_instructions>"}]}}`,
		`{"timestamp":"2026-10-06T00:00:01.000Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"<environment_context>\n  <cwd>/Users/me/web</cwd>\n</environment_context>"}]}}`,
		`{"timestamp":"2026-10-06T00:00:02.000Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"Fix the header color"}]}}`,
		`{"timestamp":"2026-10-06T00:00:30.000Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"<turn_aborted>\nThe user interrupted.\n</turn_aborted>"}]}}`,
	)
	b := load(t, &Codex{Home: home})[0]
	if len(b.Notes) != 4 {
		t.Errorf("notes = %+v, want 4（Codex が足したもの）", b.Notes)
	}
	f := b.Finish(15)
	if len(f.Prompts) != 1 || f.Prompts[0].Text != "Fix the header color" {
		t.Errorf("prompts = %+v, want only the typed one", f.Prompts)
	}
}

// 予定（heartbeat）が入れた文は、ふつうの user_message（paginated は item_completed の UserMessage）として残る。
// 見分けられるのは、直前の response_item の user の message の content_item_kinds が user.heartbeat だけのとき
// （history の heartbeat.rs）。人の依頼に数えず、そのターンの応答を前の依頼に付けない。
// heartbeat のターンの途中で人が足した文（印のないもの）は人の依頼（turn_trigger では決めない）。
func TestCodexHeartbeat(t *testing.T) {
	beat := `"<heartbeat>\n  <automation_id>daily-check</automation_id>\n  <current_time_iso>2026-10-06T01:00:00Z</current_time_iso>\n  <instructions>\nCheck CI\n  </instructions>\n</heartbeat>\n"`
	meta := `"internal_chat_message_metadata_passthrough":{"turn_id":"t2","content_item_kinds":["user.heartbeat"]}`
	home := t.TempDir()
	writeCodex(t, home, "thr-beat",
		`{"timestamp":"2026-10-06T00:00:00.000Z","type":"session_meta","payload":{"id":"thr-beat","timestamp":"2026-10-06T00:00:00.000Z","cwd":"/Users/me/web"}}`,
		`{"timestamp":"2026-10-06T00:00:01.000Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"Fix the header"}]}}`,
		`{"timestamp":"2026-10-06T00:00:01.000Z","type":"event_msg","payload":{"type":"user_message","message":"Fix the header"}}`,
		`{"timestamp":"2026-10-06T00:00:30.000Z","type":"event_msg","payload":{"type":"agent_message","message":"Header fixed"}}`,
		`{"timestamp":"2026-10-06T01:00:00.000Z","type":"event_msg","payload":{"type":"turn_started","turn_id":"t2","turn_attribution":{"turn_trigger":"automation_heartbeat_scheduled"}}}`,
		`{"timestamp":"2026-10-06T01:00:00.100Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":`+beat+`}],`+meta+`}}`,
		`{"timestamp":"2026-10-06T01:00:00.100Z","type":"event_msg","payload":{"type":"user_message","message":`+beat+`}}`,
		`{"timestamp":"2026-10-06T01:00:20.000Z","type":"event_msg","payload":{"type":"agent_message","message":"CI is green"}}`,
		// heartbeat のターンの途中で人が足した文
		`{"timestamp":"2026-10-06T01:00:30.000Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"Also fix lint"}],"internal_chat_message_metadata_passthrough":{"turn_id":"t2"}}}`,
		`{"timestamp":"2026-10-06T01:00:30.000Z","type":"event_msg","payload":{"type":"user_message","message":"Also fix lint"}}`,
		`{"timestamp":"2026-10-06T01:00:50.000Z","type":"event_msg","payload":{"type":"agent_message","message":"Lint fixed"}}`,
	)
	// paginated。文がタグで始まらなくても、印があれば人の依頼にしない
	writeCodex(t, home, "thr-beat-p",
		`{"timestamp":"2026-10-06T02:00:00.000Z","ordinal":0,"type":"session_meta","payload":{"id":"thr-beat-p","timestamp":"2026-10-06T02:00:00.000Z","cwd":"/Users/me/web","history_mode":"paginated"}}`,
		`{"timestamp":"2026-10-06T02:00:01.000Z","ordinal":1,"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"Review open pull requests"}],`+meta+`}}`,
		`{"timestamp":"2026-10-06T02:00:01.000Z","ordinal":2,"type":"event_msg","payload":{"type":"item_completed","thread_id":"thr-beat-p","turn_id":"t2","item":{"type":"UserMessage","id":"u1","content":[{"type":"text","text":"Review open pull requests","text_elements":[]}]}}}`,
		`{"timestamp":"2026-10-06T02:00:09.000Z","ordinal":3,"type":"event_msg","payload":{"type":"item_completed","thread_id":"thr-beat-p","turn_id":"t2","item":{"type":"AgentMessage","id":"a1","content":[{"type":"Text","text":"No open pull requests"}]}}}`,
		`{"timestamp":"2026-10-06T02:01:00.000Z","ordinal":4,"type":"event_msg","payload":{"type":"item_completed","thread_id":"thr-beat-p","turn_id":"t3","item":{"type":"UserMessage","id":"u2","content":[{"type":"text","text":"Thanks, now update the docs","text_elements":[]}]}}}`,
	)
	bs := load(t, &Codex{Home: home})
	b := find(bs, "thr-beat")
	if b == nil {
		t.Fatal("thr-beat がない")
	}
	if len(b.Notes) != 1 || b.Notes[0].Kind != "agent" {
		t.Errorf("notes = %+v, want the heartbeat as one agent note", b.Notes)
	}
	f := b.Finish(15)
	if len(f.Prompts) != 2 || f.Prompts[0].Text != "Fix the header" || f.Prompts[1].Text != "Also fix lint" {
		t.Fatalf("prompts = %+v, want the two typed ones", f.Prompts)
	}
	if r := f.Prompts[0].Reply; r == nil || r.Text != "Header fixed" {
		t.Errorf("reply = %+v, want Header fixed（heartbeat のターンの応答は付けない）", r)
	}
	if r := f.Prompts[1].Reply; r == nil || r.Text != "Lint fixed" {
		t.Errorf("reply = %+v, want Lint fixed", r)
	}
	p := find(bs, "thr-beat-p")
	if p == nil {
		t.Fatal("thr-beat-p がない")
	}
	if len(p.Notes) != 1 || p.Notes[0].Kind != "agent" {
		t.Errorf("paginated notes = %+v", p.Notes)
	}
	if fp := p.Finish(15); len(fp.Prompts) != 1 || fp.Prompts[0].Text != "Thanks, now update the docs" || fp.Prompts[0].Reply != nil {
		t.Errorf("paginated prompts = %+v, want only the typed one, without the heartbeat's reply", fp.Prompts)
	}
}

// writeCodexFile は sessions/2026/10/06 に name の rollout ファイルを書く。
func writeCodexFile(t *testing.T, home, name string, lines ...string) {
	t.Helper()
	dir := filepath.Join(home, "sessions", "2026", "10", "06")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// thread/revert（巻き戻し）は、同じスレッド ID の新しいファイル（rollout-<時刻>-<スレッド ID>_<rollout ID>.jsonl）を作り、
// 残す前半を写さずに session_meta.history_base で古いファイルを指す（revert_thread.rs）。古いファイルは残る。
// 1 つのセッションにして、前半（ordinal が end_ordinal_exclusive より前）といまのファイルの行を数え、巻き戻して消したターンは数えない。
func TestCodexRevertedThread(t *testing.T) {
	home := t.TempDir()
	rec := func(ts string, ord int, id string, in int) string {
		return fmt.Sprintf(`{"timestamp":"%s","ordinal":%d,"type":"token_usage_record","payload":{"thread_id":"thr-rv","response_id":"%s","usage":{"input_tokens":%d,"cached_input_tokens":0,"output_tokens":10,"total_tokens":%d}}}`, ts, ord, id, in, in+10)
	}
	user := func(ts string, ord int, text string) string {
		return fmt.Sprintf(`{"timestamp":"%s","ordinal":%d,"type":"event_msg","payload":{"type":"item_completed","thread_id":"thr-rv","turn_id":"t","item":{"type":"UserMessage","id":"u","content":[{"type":"text","text":"%s"}]}}}`, ts, ord, text)
	}
	writeCodexFile(t, home, "rollout-2026-10-06T00-00-00-thr-rv.jsonl",
		`{"timestamp":"2026-10-06T00:00:00.000Z","ordinal":0,"type":"session_meta","payload":{"id":"thr-rv","timestamp":"2026-10-06T00:00:00.000Z","cwd":"/Users/me/web","history_mode":"paginated"}}`,
		`{"timestamp":"2026-10-06T00:00:01.000Z","ordinal":1,"type":"turn_context","payload":{"model":"gpt-6-sol"}}`,
		user("2026-10-06T00:00:02.000Z", 2, "First task"),
		rec("2026-10-06T00:00:10.000Z", 3, "r1", 1000),
		// ここから巻き戻して消したターン
		user("2026-10-06T00:01:00.000Z", 4, "Reverted task"),
		rec("2026-10-06T00:01:10.000Z", 5, "r2", 500),
		`{"timestamp":"2026-10-06T00:01:20.000Z","ordinal":6,"type":"compacted","payload":{"message":""}}`,
	)
	writeCodexFile(t, home, "rollout-2026-10-06T00-10-00-thr-rv_rollout-b.jsonl",
		`{"timestamp":"2026-10-06T00:10:00.000Z","ordinal":4,"type":"session_meta","payload":{"id":"thr-rv","timestamp":"2026-10-06T00:10:00.000Z","cwd":"/Users/me/web","history_mode":"paginated","history_base":{"thread_id":"thr-rv","end_ordinal_exclusive":4,"end_byte_offset":900}}}`,
		`{"timestamp":"2026-10-06T00:10:01.000Z","ordinal":5,"type":"turn_context","payload":{"model":"gpt-6-sol"}}`,
		user("2026-10-06T00:10:02.000Z", 6, "Second try"),
		rec("2026-10-06T00:10:10.000Z", 7, "r3", 200),
	)
	bs := load(t, &Codex{Home: home})
	if len(bs) != 1 {
		t.Fatalf("sessions = %d, want 1（巻き戻したスレッドは 1 つ）", len(bs))
	}
	b := bs[0]
	if b.ID != "thr-rv" || !strings.Contains(b.File, "_rollout-b") {
		t.Errorf("id/file = %q %q, want the current file", b.ID, b.File)
	}
	if len(b.Compactions) != 0 {
		t.Errorf("compactions = %v, want none（消したターンのもの）", b.Compactions)
	}
	f := b.Finish(15)
	if len(f.Prompts) != 2 || f.Prompts[0].Text != "First task" || f.Prompts[1].Text != "Second try" {
		t.Errorf("prompts = %+v, want First task and Second try", f.Prompts)
	}
	if f.Usage.In != 1000+200 || f.Usage.Out != 20 {
		t.Errorf("tokens = %+v, want in 1200 out 20（前半を 1 回、消したターンは数えない）", f.Usage.Tokens)
	}
}

// local_shell_call・web_search_call・tool_search_call・image_generation_call も残る項目なので（rollout の policy.rs）、
// ツール呼び出しに数える。local_shell_call で apply_patch を呼んだら、変えたファイルも拾う。
func TestCodexOtherToolCalls(t *testing.T) {
	home := t.TempDir()
	writeCodex(t, home, "thr-tools",
		`{"timestamp":"2026-10-06T00:00:00.000Z","type":"session_meta","payload":{"id":"thr-tools","timestamp":"2026-10-06T00:00:00.000Z","cwd":"/Users/me/web"}}`,
		`{"timestamp":"2026-10-06T00:00:01.000Z","type":"event_msg","payload":{"type":"user_message","message":"Update the readme"}}`,
		`{"timestamp":"2026-10-06T00:00:02.000Z","type":"response_item","payload":{"type":"local_shell_call","call_id":"c1","status":"completed","action":{"type":"exec","command":["apply_patch","*** Begin Patch\n*** Update File: docs/readme.md\n@@\n-a\n+b\n*** End Patch"]}}}`,
		`{"timestamp":"2026-10-06T00:00:03.000Z","type":"response_item","payload":{"type":"web_search_call","status":"completed","action":{"type":"search","query":"placeholder"}}}`,
		`{"timestamp":"2026-10-06T00:00:04.000Z","type":"response_item","payload":{"type":"tool_search_call","call_id":"c2","status":"completed","execution":"client","arguments":{"query":"placeholder"}}}`,
		`{"timestamp":"2026-10-06T00:00:05.000Z","type":"response_item","payload":{"type":"image_generation_call","id":"ig1","status":"completed","result":""}}`,
	)
	b := load(t, &Codex{Home: home})[0]
	tools := b.ToolCounts()
	for _, name := range []string{"local_shell", "web_search", "tool_search", "image_generation"} {
		if tools[name] != 1 {
			t.Errorf("tools = %v, want %s once", tools, name)
		}
	}
	if files := b.EditedFiles(); len(files) != 1 || files[0] != "docs/readme.md" {
		t.Errorf("edited = %v", files)
	}
	if v := nativeEn(b.Finish(15))["Tool calls"]; v.V != 4 {
		t.Errorf("tool calls = %+v, want 4", v)
	}
}

// user_message のない古い版で、タグで始まらないのに Codex が入れる文（contextual_user_message.rs）は依頼に数えない。
func TestCodexFallbackInjectedWarnings(t *testing.T) {
	home := t.TempDir()
	user := func(sec, text string) string {
		return `{"timestamp":"2026-10-06T00:00:` + sec + `.000Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"` + text + `"}]}}`
	}
	writeCodex(t, home, "thr-warn",
		`{"timestamp":"2026-10-06T00:00:00.000Z","type":"session_meta","payload":{"id":"thr-warn","timestamp":"2026-10-06T00:00:00.000Z","cwd":"/Users/me/web"}}`,
		user("01", "Fix the footer"),
		user("02", `Here is a list of plugins that are available but not installed.\n\n- example (example@placeholder)`),
		user("03", "Warning: The maximum number of unified exec processes you can keep open is 64."),
		user("04", "Warning: apply_patch was requested via exec_command. Use the apply_patch tool instead of exec_command."),
		user("05", "Warning: Your account was flagged for potentially high-risk cyber activity and this request was routed."),
	)
	b := load(t, &Codex{Home: home})[0]
	if len(b.Notes) != 4 {
		t.Errorf("notes = %+v, want 4", b.Notes)
	}
	if f := b.Finish(15); len(f.Prompts) != 1 || f.Prompts[0].Text != "Fix the footer" {
		t.Errorf("prompts = %+v, want only the typed one", f.Prompts)
	}
}

// last_token_usage のないとても古い版は、合計が増えた token_count ごとに応答 1 回。
func TestCodexOldTokenCountResponses(t *testing.T) {
	home := t.TempDir()
	writeCodex(t, home, "thr-oldest",
		`{"timestamp":"2026-10-06T00:00:00.000Z","type":"session_meta","payload":{"id":"thr-oldest","timestamp":"2026-10-06T00:00:00.000Z","cwd":"/Users/me/web"}}`,
		`{"timestamp":"2026-10-06T00:00:01.000Z","type":"event_msg","payload":{"type":"user_message","message":"Fix it"}}`,
		`{"timestamp":"2026-10-06T00:00:10.000Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":100,"output_tokens":10,"total_tokens":110}}}}`,
		`{"timestamp":"2026-10-06T00:00:11.000Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":100,"output_tokens":10,"total_tokens":110}}}}`,
		`{"timestamp":"2026-10-06T00:00:20.000Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":300,"output_tokens":30,"total_tokens":330}}}}`,
	)
	f := load(t, &Codex{Home: home})[0].Finish(15)
	if v := nativeEn(f)["Responses"]; v.V != 2 {
		t.Errorf("responses = %+v, want 2（同じ合計の書き直しは数えない）", v)
	}
}

// /review は、レビュー用のサブエージェント（session_meta.source が {"subagent":"review"}、parent_thread_id が親）に任せる
// （core の tasks/review.rs、codex_delegate.rs）。親のファイルには、entered_review_mode と exited_review_mode のあいだに
// サブエージェントの出来事が写る（process_review_events。最後の agent_message と AgentMessage の item_completed、
// task_complete・turn_aborted は写さない。token_count は codex_delegate.rs の forward_events が写さない）。
// legacy の版では、写した ItemCompleted(UserMessage) から親が作る user_message と、サブエージェントの user_message の
// 2 行に、Codex が作ったレビューの依頼の文が入る。これは人の依頼ではないので、/review を 1 つのスラッシュコマンドとして数える。
// サブエージェントの使用量はサブエージェントのファイルにだけあり、親のセッションのサブエージェントとして 1 回だけ数える。
func TestCodexReviewLegacy(t *testing.T) {
	home := t.TempDir()
	const prompt = "Review the current code changes (staged, unstaged, and untracked files) and provide prioritized findings."
	writeCodex(t, home, "thr-rv",
		// SessionMeta（history_mode がないのは legacy）
		`{"timestamp":"2026-10-06T00:00:00.000Z","type":"session_meta","payload":{"session_id":"thr-rv","id":"thr-rv","timestamp":"2026-10-06T00:00:00.000Z","cwd":"/Users/me/web","originator":"codex_cli_rs","cli_version":"0.200.0","source":"cli","model_provider":"openai"}}`,
		`{"timestamp":"2026-10-06T00:00:01.000Z","type":"turn_context","payload":{"model":"gpt-5.2-codex"}}`,
		`{"timestamp":"2026-10-06T00:00:02.000Z","type":"event_msg","payload":{"type":"user_message","message":"ボタンの色を直して"}}`,
		`{"timestamp":"2026-10-06T00:00:20.000Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1000,"cached_input_tokens":0,"output_tokens":100,"total_tokens":1100},"last_token_usage":{"input_tokens":1000,"cached_input_tokens":0,"output_tokens":100,"total_tokens":1100},"model_context_window":272000}}}`,
		`{"timestamp":"2026-10-06T00:00:21.000Z","type":"event_msg","payload":{"type":"agent_message","message":"直しました"}}`,
		`{"timestamp":"2026-10-06T00:00:22.000Z","type":"event_msg","payload":{"type":"task_complete","turn_id":"t1","last_agent_message":"直しました"}}`,
		// /review: EnteredReviewModeEvent（ReviewTarget は #[serde(tag = "type", rename_all = "camelCase")]）
		`{"timestamp":"2026-10-06T00:01:00.000Z","type":"event_msg","payload":{"type":"entered_review_mode","target":{"type":"uncommittedChanges"},"user_facing_hint":"current changes","turn_id":"r1","item_id":"i1"}}`,
		// ここからサブエージェントから写した行: TurnStartedEvent（task_started）、user_message 2 行、途中の agent_message
		`{"timestamp":"2026-10-06T00:01:01.000Z","type":"event_msg","payload":{"type":"task_started","turn_id":"rv-t1","model_context_window":272000}}`,
		`{"timestamp":"2026-10-06T00:01:01.100Z","type":"event_msg","payload":{"type":"user_message","message":"`+prompt+`","images":[],"local_images":[]}}`,
		`{"timestamp":"2026-10-06T00:01:01.100Z","type":"event_msg","payload":{"type":"user_message","message":"`+prompt+`","images":[],"local_images":[]}}`,
		`{"timestamp":"2026-10-06T00:01:10.000Z","type":"event_msg","payload":{"type":"agent_message","message":"差分を見ます"}}`,
		// exit_review_mode: user の ResponseItem::Message（<user_action>）、ExitedReviewModeEvent、assistant の応答
		`{"timestamp":"2026-10-06T00:02:00.000Z","type":"response_item","payload":{"type":"message","id":"msg_1","role":"user","content":[{"type":"input_text","text":"<user_action>\n  <context>User initiated a review task.</context>\n  <action>review</action>\n  <results>\n  問題なし\n  </results>\n  </user_action>\n"}]}}`,
		`{"timestamp":"2026-10-06T00:02:00.100Z","type":"event_msg","payload":{"type":"exited_review_mode","turn_id":"r1","item_id":"i2","review_output":{"findings":[],"overall_correctness":"patch is correct","overall_explanation":"問題なし","overall_confidence_score":0.9}}}`,
		`{"timestamp":"2026-10-06T00:02:00.200Z","type":"response_item","payload":{"type":"message","id":"msg_2","role":"assistant","content":[{"type":"output_text","text":"問題は見つかりませんでした"}]}}`,
		`{"timestamp":"2026-10-06T00:02:00.200Z","type":"event_msg","payload":{"type":"agent_message","message":"問題は見つかりませんでした"}}`,
		`{"timestamp":"2026-10-06T00:02:00.300Z","type":"event_msg","payload":{"type":"task_complete","turn_id":"r1","last_agent_message":null}}`,
		// レビューのあとの人の依頼
		`{"timestamp":"2026-10-06T00:03:00.000Z","type":"turn_context","payload":{"model":"gpt-5.2-codex"}}`,
		`{"timestamp":"2026-10-06T00:03:01.000Z","type":"event_msg","payload":{"type":"user_message","message":"ありがとう"}}`,
	)
	// レビュー用のサブエージェントのファイル（SessionMeta.parent_thread_id は親、source は SubAgentSource::Review）。
	// 新しいスレッドなので写しはなく、自分のスレッド ID の thread_settings_applied はコンパクションで初めて書く
	writeCodex(t, home, "thr-rv-r",
		`{"timestamp":"2026-10-06T00:01:00.500Z","type":"session_meta","payload":{"session_id":"thr-rv","id":"thr-rv-r","parent_thread_id":"thr-rv","timestamp":"2026-10-06T00:01:00.500Z","cwd":"/Users/me/web","originator":"codex_cli_rs","cli_version":"0.200.0","source":{"subagent":"review"},"thread_source":"subagent","model_provider":"openai"}}`,
		`{"timestamp":"2026-10-06T00:01:01.000Z","type":"turn_context","payload":{"model":"gpt-5.2-codex"}}`,
		`{"timestamp":"2026-10-06T00:01:01.100Z","type":"event_msg","payload":{"type":"user_message","message":"`+prompt+`","images":[],"local_images":[]}}`,
		`{"timestamp":"2026-10-06T00:01:20.000Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":500,"cached_input_tokens":0,"output_tokens":50,"total_tokens":550},"last_token_usage":{"input_tokens":500,"cached_input_tokens":0,"output_tokens":50,"total_tokens":550},"model_context_window":272000}}}`,
		`{"timestamp":"2026-10-06T00:01:30.000Z","type":"compacted","payload":{"message":""}}`,
		`{"timestamp":"2026-10-06T00:01:30.000Z","type":"event_msg","payload":{"type":"thread_settings_applied","thread_id":"thr-rv-r","thread_settings":{"model":"gpt-5.2-codex"}}}`,
		`{"timestamp":"2026-10-06T00:01:50.000Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":700,"cached_input_tokens":0,"output_tokens":70,"total_tokens":770},"last_token_usage":{"input_tokens":200,"cached_input_tokens":0,"output_tokens":20,"total_tokens":220},"model_context_window":272000}}}`,
	)
	bs := load(t, &Codex{Home: home})
	if len(bs) != 1 {
		t.Fatalf("sessions = %d, want 1（レビュー用のサブエージェントは親にまとめる）", len(bs))
	}
	s := bs[0].Finish(15)
	want := []core.Prompt{{Text: "ボタンの色を直して"}, {Text: "/review current changes", Kind: core.KindCommand}, {Text: "ありがとう"}}
	if len(s.Prompts) != len(want) {
		t.Fatalf("prompts = %+v, want %+v（レビューの依頼の文は人の依頼ではない）", s.Prompts, want)
	}
	for i, w := range want {
		if s.Prompts[i].Text != w.Text || s.Prompts[i].Kind != w.Kind {
			t.Errorf("prompt %d = %q (%q), want %q (%q)", i, s.Prompts[i].Text, s.Prompts[i].Kind, w.Text, w.Kind)
		}
	}
	if r := s.Prompts[0].Reply; r == nil || r.Text != "直しました" {
		t.Errorf("1 件目の応答 = %+v（レビューの文で置き換えない）", r)
	}
	if r := s.Prompts[1].Reply; r == nil || r.Text != "問題は見つかりませんでした" {
		t.Errorf("/review の応答 = %+v", r)
	}
	if s.Usage.In != 1000 || s.Usage.Out != 100 {
		t.Errorf("親のトークン = %+v（親の分だけ）", s.Usage.Tokens)
	}
	if len(s.Subagents) != 1 {
		t.Fatalf("subagents = %d, want 1", len(s.Subagents))
	}
	sa := s.Subagents[0]
	if sa.Type != "review" || sa.Usage.In != 700 || sa.Usage.Out != 70 || !strings.HasPrefix(prompt, sa.Desc) {
		t.Errorf("レビュー用のサブエージェント = %q %q %+v, want review in 700 out 70（コンパクションの前の分も数える）", sa.Type, sa.Desc, sa.Usage.Tokens)
	}
}

// paginated の版では、/review の始まりと終わりは item_completed の EnteredReviewMode / ExitedReviewMode
// （EnteredReviewModeItem は {id, target, user_facing_hint}）。写したサブエージェントの UserMessage は、
// thread_id がサブエージェントのもの。
func TestCodexReviewPaginated(t *testing.T) {
	home := t.TempDir()
	writeCodex(t, home, "thr-rp",
		`{"timestamp":"2026-10-06T00:00:00.000Z","ordinal":0,"type":"session_meta","payload":{"session_id":"thr-rp","id":"thr-rp","timestamp":"2026-10-06T00:00:00.000Z","cwd":"/Users/me/web","source":"cli","history_mode":"paginated"}}`,
		`{"timestamp":"2026-10-06T00:00:01.000Z","ordinal":1,"type":"turn_context","payload":{"model":"gpt-5.2-codex"}}`,
		`{"timestamp":"2026-10-06T00:00:02.000Z","ordinal":2,"type":"event_msg","payload":{"type":"item_completed","thread_id":"thr-rp","turn_id":"t1","item":{"type":"UserMessage","id":"u1","content":[{"type":"text","text":"直して","text_elements":[]}]},"completed_at_ms":0}}`,
		`{"timestamp":"2026-10-06T00:00:20.000Z","ordinal":3,"type":"token_usage_record","payload":{"thread_id":"thr-rp","turn_id":"t1","session_id":"thr-rp","root_turn_id":"t1","response_id":"resp-1","usage":{"input_tokens":1000,"cached_input_tokens":0,"output_tokens":100,"total_tokens":1100}}}`,
		`{"timestamp":"2026-10-06T00:00:21.000Z","ordinal":4,"type":"event_msg","payload":{"type":"item_completed","thread_id":"thr-rp","turn_id":"t1","item":{"type":"AgentMessage","id":"a1","content":[{"type":"Text","text":"直しました"}]},"completed_at_ms":0}}`,
		`{"timestamp":"2026-10-06T00:00:22.000Z","ordinal":5,"type":"event_msg","payload":{"type":"task_complete","turn_id":"t1"}}`,
		`{"timestamp":"2026-10-06T00:01:00.000Z","ordinal":6,"type":"event_msg","payload":{"type":"item_completed","thread_id":"thr-rp","turn_id":"r1","item":{"type":"EnteredReviewMode","id":"i1","target":{"type":"baseBranch","branch":"main"},"user_facing_hint":"changes against 'main'"},"completed_at_ms":0}}`,
		`{"timestamp":"2026-10-06T00:01:01.000Z","ordinal":7,"type":"event_msg","payload":{"type":"task_started","turn_id":"rv-t1"}}`,
		`{"timestamp":"2026-10-06T00:01:01.100Z","ordinal":8,"type":"event_msg","payload":{"type":"item_completed","thread_id":"thr-rp-r","turn_id":"rv-t1","item":{"type":"UserMessage","id":"u2","content":[{"type":"text","text":"Review the code changes against the base branch 'main'. Provide prioritized, actionable findings.","text_elements":[]}]},"completed_at_ms":0}}`,
		`{"timestamp":"2026-10-06T00:02:00.000Z","ordinal":9,"type":"response_item","payload":{"type":"message","id":"msg_1","role":"user","content":[{"type":"input_text","text":"<user_action>\n  <context>User initiated a review task, but was interrupted.</context>\n</user_action>\n"}]}}`,
		`{"timestamp":"2026-10-06T00:02:00.100Z","ordinal":10,"type":"event_msg","payload":{"type":"item_completed","thread_id":"thr-rp","turn_id":"r1","item":{"type":"ExitedReviewMode","id":"i2","review_output":null},"completed_at_ms":0}}`,
		`{"timestamp":"2026-10-06T00:02:00.200Z","ordinal":11,"type":"response_item","payload":{"type":"message","id":"msg_2","role":"assistant","content":[{"type":"output_text","text":"Review was interrupted. Please re-run /review and wait for it to complete."}]}}`,
		`{"timestamp":"2026-10-06T00:02:00.200Z","ordinal":12,"type":"event_msg","payload":{"type":"item_completed","thread_id":"thr-rp","turn_id":"r1","item":{"type":"AgentMessage","id":"a2","content":[{"type":"Text","text":"Review was interrupted. Please re-run /review and wait for it to complete."}]},"completed_at_ms":0}}`,
	)
	bs := load(t, &Codex{Home: home})
	if len(bs) != 1 {
		t.Fatalf("sessions = %d, want 1", len(bs))
	}
	s := bs[0].Finish(15)
	if len(s.Prompts) != 2 || s.Prompts[1].Text != "/review changes against 'main'" || s.Prompts[1].Kind != core.KindCommand {
		t.Fatalf("prompts = %+v", s.Prompts)
	}
	if r := s.Prompts[0].Reply; r == nil || r.Text != "直しました" {
		t.Errorf("1 件目の応答 = %+v", r)
	}
	if r := s.Prompts[1].Reply; r == nil || !strings.HasPrefix(r.Text, "Review was interrupted") {
		t.Errorf("/review の応答 = %+v", r)
	}
}

// codex_error_info の usage_limit_exceeded は、プランに Codex が入っていない（UsageNotIncluded）ときにも使う（error.rs）。
// その文のものは利用上限に当たったとは数えない。クォータ切れ（QuotaExceeded）は数える。
func TestCodexUsageNotIncluded(t *testing.T) {
	home := t.TempDir()
	writeCodex(t, home, "thr-uni",
		`{"timestamp":"2026-10-06T00:00:00.000Z","type":"session_meta","payload":{"id":"thr-uni","timestamp":"2026-10-06T00:00:00.000Z","cwd":"/Users/me/web"}}`,
		`{"timestamp":"2026-10-06T00:00:10.000Z","type":"event_msg","payload":{"type":"user_message","message":"直して"}}`,
		`{"timestamp":"2026-10-06T00:00:11.000Z","type":"event_msg","payload":{"type":"task_complete","turn_id":"t1","error":{"message":"To use Codex with your ChatGPT plan, upgrade to Plus: https://chatgpt.com/explore/plus.","codex_error_info":"usage_limit_exceeded"}}}`,
		`{"timestamp":"2026-10-06T00:05:00.000Z","type":"event_msg","payload":{"type":"task_complete","turn_id":"t2","error":{"message":"Quota exceeded. Check your plan and billing details.","codex_error_info":"usage_limit_exceeded"}}}`,
	)
	bs := load(t, &Codex{Home: home})
	if len(bs) != 1 {
		t.Fatalf("sessions = %d, want 1", len(bs))
	}
	if got := bs[0].Finish(15).Limits; len(got) != 1 || got[0] != 1791244800+300 {
		t.Errorf("limits = %v, want [+300s]（UsageNotIncluded は数えない）", got)
	}
}

// /review のあいだでも、サブエージェントのものと言えない発言は人の依頼として数える。
// legacy の user_message には印がないので、target から決まるレビューの依頼の文（custom は instructions）と、それと同じ文だけを
// サブエージェントのものとする。paginated の UserMessage は thread_id が親のものなら親の発言で、レビューはそこで終わる。
// 終わりの印（exited_review_mode・turn_context など）のないファイルでも、あとの依頼は消えない。
func TestCodexReviewUnclosed(t *testing.T) {
	home := t.TempDir()
	writeCodex(t, home, "thr-ru",
		`{"timestamp":"2026-10-06T00:00:00.000Z","type":"session_meta","payload":{"id":"thr-ru","timestamp":"2026-10-06T00:00:00.000Z","cwd":"/Users/me/web"}}`,
		`{"timestamp":"2026-10-06T00:00:01.000Z","type":"turn_context","payload":{"model":"gpt-5.2-codex"}}`,
		`{"timestamp":"2026-10-06T00:00:02.000Z","type":"event_msg","payload":{"type":"user_message","message":"HUMAN_1"}}`,
		`{"timestamp":"2026-10-06T00:01:00.000Z","type":"event_msg","payload":{"type":"entered_review_mode","target":{"type":"uncommittedChanges"},"user_facing_hint":"current changes","turn_id":"r1"}}`,
		`{"timestamp":"2026-10-06T00:01:01.000Z","type":"event_msg","payload":{"type":"user_message","message":"HUMAN_2"}}`,
		`{"timestamp":"2026-10-06T00:01:02.000Z","type":"event_msg","payload":{"type":"user_message","message":"HUMAN_3"}}`,
		// custom: レビューの依頼の文は instructions の前後の空白を除いたもの（review_request.rs の review_prompt）
		`{"timestamp":"2026-10-06T00:02:00.000Z","type":"event_msg","payload":{"type":"entered_review_mode","target":{"type":"custom","instructions":"  check auth  "},"user_facing_hint":"check auth","turn_id":"r2"}}`,
		`{"timestamp":"2026-10-06T00:02:01.000Z","type":"event_msg","payload":{"type":"user_message","message":"check auth"}}`,
		`{"timestamp":"2026-10-06T00:02:01.000Z","type":"event_msg","payload":{"type":"user_message","message":"check auth"}}`,
		`{"timestamp":"2026-10-06T00:02:30.000Z","type":"event_msg","payload":{"type":"user_message","message":"HUMAN_4"}}`,
	)
	writeCodex(t, home, "thr-rpu",
		`{"timestamp":"2026-10-06T00:00:00.000Z","ordinal":0,"type":"session_meta","payload":{"id":"thr-rpu","timestamp":"2026-10-06T00:00:00.000Z","cwd":"/Users/me/web","history_mode":"paginated"}}`,
		`{"timestamp":"2026-10-06T00:01:00.000Z","ordinal":1,"type":"event_msg","payload":{"type":"item_completed","thread_id":"thr-rpu","turn_id":"r1","item":{"type":"EnteredReviewMode","id":"i1","target":{"type":"uncommittedChanges"},"user_facing_hint":"current changes"},"completed_at_ms":0}}`,
		`{"timestamp":"2026-10-06T00:01:01.000Z","ordinal":2,"type":"event_msg","payload":{"type":"item_completed","thread_id":"thr-rpu-r","turn_id":"rv-t1","item":{"type":"UserMessage","id":"u1","content":[{"type":"text","text":"Review the current code changes (staged, unstaged, and untracked files) and provide prioritized findings.","text_elements":[]}]},"completed_at_ms":0}}`,
		`{"timestamp":"2026-10-06T00:01:30.000Z","ordinal":3,"type":"event_msg","payload":{"type":"item_completed","thread_id":"thr-rpu","turn_id":"t2","item":{"type":"UserMessage","id":"u2","content":[{"type":"text","text":"HUMAN_P","text_elements":[]}]},"completed_at_ms":0}}`,
		`{"timestamp":"2026-10-06T00:01:40.000Z","ordinal":4,"type":"event_msg","payload":{"type":"agent_message","message":"ok"}}`,
	)
	bs := load(t, &Codex{Home: home})
	for id, want := range map[string][]string{
		"thr-ru":  {"HUMAN_1", "/review current changes", "HUMAN_2", "HUMAN_3", "/review check auth", "HUMAN_4"},
		"thr-rpu": {"/review current changes", "HUMAN_P"},
	} {
		b := find(bs, id)
		if b == nil {
			t.Fatalf("%s がない", id)
		}
		var got []string
		for _, p := range b.Finish(15).Prompts {
			got = append(got, p.Text)
		}
		if strings.Join(got, "|") != strings.Join(want, "|") {
			t.Errorf("%s: prompts = %q, want %q", id, got, want)
		}
	}
}

// レビュー用のサブエージェントでも、写した親の session_meta が自分のスレッド ID の thread_settings_applied より前にあれば、
// それより前は写しとして数えない（いまの Codex のレビューは写さないが、写したファイルを二重に数えない）。
func TestCodexReviewSubagentCopied(t *testing.T) {
	home := t.TempDir()
	writeCodex(t, home, "thr-p",
		`{"timestamp":"2026-10-06T01:00:00.000Z","type":"session_meta","payload":{"id":"thr-p","timestamp":"2026-10-06T01:00:00.000Z","cwd":"/Users/me/web"}}`,
		`{"timestamp":"2026-10-06T01:00:01.000Z","type":"turn_context","payload":{"model":"gpt-5.2-codex"}}`,
		`{"timestamp":"2026-10-06T01:00:02.000Z","type":"event_msg","payload":{"type":"user_message","message":"親の依頼"}}`,
		`{"timestamp":"2026-10-06T01:00:20.000Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1000,"cached_input_tokens":0,"output_tokens":100,"total_tokens":1100},"last_token_usage":{"input_tokens":1000,"cached_input_tokens":0,"output_tokens":100,"total_tokens":1100},"model_context_window":272000}}}`,
	)
	writeCodex(t, home, "thr-c",
		`{"timestamp":"2026-10-06T01:01:00.000Z","type":"session_meta","payload":{"id":"thr-c","parent_thread_id":"thr-p","timestamp":"2026-10-06T01:01:00.000Z","cwd":"/Users/me/web","source":{"subagent":"review"}}}`,
		`{"timestamp":"2026-10-06T01:01:00.100Z","type":"session_meta","payload":{"id":"thr-p","timestamp":"2026-10-06T01:00:00.000Z","cwd":"/Users/me/web"}}`,
		`{"timestamp":"2026-10-06T01:01:00.100Z","type":"turn_context","payload":{"model":"gpt-5.2-codex"}}`,
		`{"timestamp":"2026-10-06T01:01:00.100Z","type":"event_msg","payload":{"type":"user_message","message":"親の依頼"}}`,
		`{"timestamp":"2026-10-06T01:01:00.100Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1000,"cached_input_tokens":0,"output_tokens":100,"total_tokens":1100},"last_token_usage":{"input_tokens":1000,"cached_input_tokens":0,"output_tokens":100,"total_tokens":1100},"model_context_window":272000}}}`,
		`{"timestamp":"2026-10-06T01:01:00.100Z","type":"event_msg","payload":{"type":"thread_settings_applied","thread_id":"thr-c","thread_settings":{"model":"gpt-5.2-codex"}}}`,
		`{"timestamp":"2026-10-06T01:01:02.000Z","type":"event_msg","payload":{"type":"user_message","message":"子の依頼"}}`,
		`{"timestamp":"2026-10-06T01:01:30.000Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1300,"cached_input_tokens":0,"output_tokens":120,"total_tokens":1420},"last_token_usage":{"input_tokens":300,"cached_input_tokens":0,"output_tokens":20,"total_tokens":320},"model_context_window":272000}}}`,
	)
	checkCodexChild(t, home, "thr-p", "子の依頼", 300, 20)
}

// 途中で終わった応答（response.incomplete）の使用量は、合計にだけ足され、last_token_usage は前の応答のまま書かれる
// （codex-rs の record_incomplete_response_usage → SpendingOnly）。token_count だけで読む部分では、前の応答を重ねて数えず、
// 合計の差をその応答の分にする。token_usage_record がある部分は、そちらを使う。
func TestCodexIncompleteResponseCountedOnce(t *testing.T) {
	tok := func(i, o int) string {
		return fmt.Sprintf(`{"input_tokens":%d,"cached_input_tokens":0,"output_tokens":%d,"total_tokens":%d}`, i, o, i+o)
	}
	tc := func(ts string, tin, tout, lin, lout int) string {
		return `{"timestamp":"` + ts + `","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":` + tok(tin, tout) + `,"last_token_usage":` + tok(lin, lout) + `,"model_context_window":272000}}}`
	}
	rec := func(ts, th, rid string, i, o int) string {
		return `{"timestamp":"` + ts + `","type":"token_usage_record","payload":{"thread_id":"` + th + `","response_id":"` + rid + `","usage":` + tok(i, o) + `}}`
	}
	head := func(id string) []string {
		return []string{`{"timestamp":"2026-10-06T00:00:00.000Z","type":"session_meta","payload":{"id":"` + id + `","timestamp":"2026-10-06T00:00:00.000Z","cwd":"/x"}}`,
			`{"timestamp":"2026-10-06T00:00:01.000Z","type":"turn_context","payload":{"model":"gpt-5.5"}}`}
	}
	home := t.TempDir()
	writeCodex(t, home, "thr-a", append(head("thr-a"),
		tc("2026-10-06T00:00:10.000Z", 1000, 100, 1000, 100),
		tc("2026-10-06T00:00:20.000Z", 1500, 100, 1000, 100), // 途中で終わった応答: 入力 500、出力 0
		tc("2026-10-06T00:00:30.000Z", 2500, 150, 1000, 50))...)
	writeCodex(t, home, "thr-b", append(head("thr-b"),
		rec("2026-10-06T00:00:10.000Z", "thr-b", "r1", 1000, 100),
		tc("2026-10-06T00:00:10.000Z", 1000, 100, 1000, 100),
		rec("2026-10-06T00:00:20.000Z", "thr-b", "r2", 500, 0),
		tc("2026-10-06T00:00:20.000Z", 1500, 100, 1000, 100),
		rec("2026-10-06T00:00:25.000Z", "thr-other", "o1", 9000, 900))...) // ほかのスレッドの使用量は数えない
	bs := load(t, &Codex{Home: home})
	for id, want := range map[string][2]float64{"thr-a": {2500, 150}, "thr-b": {1500, 100}} {
		s := find(bs, id).Finish(15)
		if s.Usage.In != want[0] || s.Usage.Out != want[1] {
			t.Errorf("%s: 入力 %v・出力 %v, want %v", id, s.Usage.In, s.Usage.Out, want)
		}
	}
}

// サブエージェント（とそのサブエージェント）のスレッドが動いた時刻は、まとめて表示する親のセッションで AI が動いた時刻に入る
// （親の最後の行のあとまで動いても、カレンダーのバーと活動時間から外れない。Kiro Crew と同じ）。孫は、子と孫のどちらを先に
// 読んでも親に入る。
func TestCodexSubagentTimesExtendParentActivity(t *testing.T) {
	for _, order := range [][]string{{"thr-c", "thr-g"}, {"thr-g", "thr-c"}} {
		home := t.TempDir()
		writeCodex(t, home, "thr-p",
			`{"timestamp":"2026-10-06T01:00:00.000Z","type":"session_meta","payload":{"id":"thr-p","timestamp":"2026-10-06T01:00:00.000Z","cwd":"/Users/me/web"}}`,
			`{"timestamp":"2026-10-06T01:00:02.000Z","type":"event_msg","payload":{"type":"user_message","message":"親の依頼"}}`,
			`{"timestamp":"2026-10-06T01:00:40.000Z","type":"event_msg","payload":{"type":"agent_message","message":"任せた"}}`,
		)
		child := []string{
			`{"timestamp":"2026-10-06T01:01:00.000Z","type":"session_meta","payload":{"id":"thr-c","timestamp":"2026-10-06T01:01:00.000Z","cwd":"/Users/me/web","source":{"subagent":{"thread_spawn":{"parent_thread_id":"thr-p","depth":1}}}}}`,
			`{"timestamp":"2026-10-06T01:01:02.000Z","type":"event_msg","payload":{"type":"user_message","message":"子の依頼"}}`,
			`{"timestamp":"2026-10-06T01:12:00.000Z","type":"event_msg","payload":{"type":"agent_message","message":"子の途中"}}`,
		}
		grand := []string{
			`{"timestamp":"2026-10-06T01:20:00.000Z","type":"session_meta","payload":{"id":"thr-g","timestamp":"2026-10-06T01:20:00.000Z","cwd":"/Users/me/web","source":{"subagent":{"thread_spawn":{"parent_thread_id":"thr-c","depth":2}}}}}`,
			`{"timestamp":"2026-10-06T01:20:02.000Z","type":"event_msg","payload":{"type":"user_message","message":"孫の依頼"}}`,
			`{"timestamp":"2026-10-06T01:30:00.000Z","type":"event_msg","payload":{"type":"agent_message","message":"孫の結果"}}`,
		}
		for _, id := range order {
			if id == "thr-c" {
				writeCodex(t, home, id, child...)
			} else {
				writeCodex(t, home, id, grand...)
			}
		}
		bs := load(t, &Codex{Home: home})
		if len(bs) != 1 {
			t.Fatalf("%v: セッション数 = %d, want 1", order, len(bs))
		}
		s := bs[0].Finish(15)
		if want := ts(`2026-10-06T01:30:00.000Z`); s.End != *want {
			t.Errorf("%v: End = %v, want %v（孫の最後の行）", order, s.End, *want)
		}
		if len(s.Segs) != 1 {
			t.Errorf("%v: Segs = %v, want 1 つ", order, s.Segs)
		}
	}
}

// 親の最初の行より前のサブエージェントの時刻は入れない。自分を親にする（壊れた）スレッドと、長い親子の連なりでも止まり、
// 連なりのいちばん下の時刻はいちばん上の親に入る。
func TestCodexSubagentActivityBounds(t *testing.T) {
	home := t.TempDir()
	meta := func(ts, id, parent string) string {
		src := ""
		if parent != "" {
			src = `,"source":{"subagent":{"thread_spawn":{"parent_thread_id":"` + parent + `"}}}`
		}
		return `{"timestamp":"` + ts + `","type":"session_meta","payload":{"id":"` + id + `","timestamp":"` + ts + `","cwd":"/Users/me/web"` + src + `}}`
	}
	msg := func(ts, text string) string {
		return `{"timestamp":"` + ts + `","type":"event_msg","payload":{"type":"agent_message","message":"` + text + `"}}`
	}
	writeCodex(t, home, "thr-p", meta("2026-10-06T05:00:00.000Z", "thr-p", ""), msg("2026-10-06T05:00:10.000Z", "親"))
	writeCodex(t, home, "thr-early", meta("2026-10-06T01:00:00.000Z", "thr-early", "thr-p"), msg("2026-10-06T01:00:10.000Z", "前"))
	writeCodex(t, home, "thr-self", meta("2026-10-06T06:00:00.000Z", "thr-self", "thr-self"), msg("2026-10-06T06:00:10.000Z", "自分"))
	const depth = 300
	prev := "thr-p"
	for i := 0; i < depth; i++ {
		id := fmt.Sprintf("thr-c%03d", i)
		writeCodex(t, home, id, meta("2026-10-06T05:01:00.000Z", id, prev), msg("2026-10-06T05:01:00.000Z", "子"))
		prev = id
	}
	writeCodex(t, home, "thr-last", meta("2026-10-06T05:30:00.000Z", "thr-last", prev), msg("2026-10-06T05:30:00.000Z", "いちばん下"))
	p := find(load(t, &Codex{Home: home}), "thr-p")
	if p == nil {
		t.Fatal("thr-p がない")
	}
	s := p.Finish(60)
	if want := ts(`2026-10-06T05:00:10.000Z`); s.Start != *want { // 親の最初の行（session_meta は作業の時刻に入らない）
		t.Errorf("Start = %v, want %v（親より前のサブエージェントの時刻は入れない）", s.Start, *want)
	}
	if want := ts(`2026-10-06T05:30:00.000Z`); s.End != *want {
		t.Errorf("End = %v, want %v（連なりのいちばん下の時刻）", s.End, *want)
	}
}

// 新しい版の token_usage_record は応答ごとに選んだモデル（model）を書く。ターンの途中でモデルが変わったら、
// turn_context のモデルではなく、その応答のモデルの料金にする。model のない行（古い版）は turn_context のモデル。
func TestCodexRecordModel(t *testing.T) {
	home := t.TempDir()
	rec := func(ts, rid, model string) string {
		m := ""
		if model != "" {
			m = `"model":"` + model + `",`
		}
		return `{"timestamp":"` + ts + `","type":"token_usage_record","payload":{"thread_id":"thr-rm","response_id":"` + rid + `",` + m +
			`"usage":{"input_tokens":100000,"output_tokens":1000,"total_tokens":101000}}}`
	}
	writeCodex(t, home, "thr-rm",
		`{"timestamp":"2026-10-06T00:00:00.000Z","type":"session_meta","payload":{"id":"thr-rm","timestamp":"2026-10-06T00:00:00.000Z","cwd":"/Users/me/web"}}`,
		`{"timestamp":"2026-10-06T00:00:01.000Z","type":"turn_context","payload":{"model":"gpt-6-sol"}}`,
		`{"timestamp":"2026-10-06T00:00:02.000Z","type":"event_msg","payload":{"type":"user_message","message":"直して"}}`,
		rec("2026-10-06T00:00:20.000Z", "r1", "gpt-5.5"),
		rec("2026-10-06T00:00:30.000Z", "r2", "gpt-5.5"),
		rec("2026-10-06T00:00:40.000Z", "r3", ""),
		// 自動の承認のレビュー（guardian）の使用量は guardian.model（codex-auto-review、料金は公開されていない）のもの。
		// ほかのモデルのトークンやコストには入らない
		`{"timestamp":"2026-10-06T00:00:45.000Z","type":"event_msg","payload":{"type":"raw_response_completed","response_id":"g1","guardian":{"parent_turn_id":"t1","model":"codex-auto-review"},"token_usage":{"input_tokens":50000,"output_tokens":500,"total_tokens":50500}}}`,
	)
	b := find(load(t, &Codex{Home: home}), "thr-rm")
	if b == nil {
		t.Fatal("thr-rm がない")
	}
	tokens, cost := map[string]float64{}, map[string]float64{}
	for _, e := range b.Usage.Events() {
		tokens[e.Model] += e.U.In
		if e.Cost != nil {
			cost[e.Model] += *e.Cost
		}
	}
	// gpt-5.5: 2 回 × (0.1M*5 + 0.001M*30)。gpt-6-sol: 0.1M*2 + 0.001M*10
	if tokens["gpt-5.5"] != 200000 || tokens["gpt-6-sol"] != 100000 {
		t.Errorf("モデルごとの入力 = %v, want gpt-5.5 200000・gpt-6-sol 100000", tokens)
	}
	if core.Round(cost["gpt-5.5"], 4) != 1.06 || core.Round(cost["gpt-6-sol"], 4) != 0.21 {
		t.Errorf("モデルごとのコスト = %v, want gpt-5.5 1.06・gpt-6-sol 0.21", cost)
	}
	if s := b.Finish(15); s.Usage.Cost != core.Round(1.06+0.21, 4) {
		t.Errorf("cost = %v, want %v", s.Usage.Cost, core.Round(1.06+0.21, 4))
	}
}

// apply_patch の Update File の中で、見出しに見える字下げされた行は中身の行なので、変えたファイルに足さない
// （core.PatchDiff・PatchLines と同じ決まり。前は other.go を、変えていないのに編集したファイルとして数えていた）。
func TestCodexPatchFilesIgnoresHeaderLikeContext(t *testing.T) {
	p := "*** Begin Patch\n*** Update File: docs.md\n@@\n example:\n  *** Update File: other.go\n-old\n+new\n*** Add File: x.go\n+package x\n  *** Delete File: y.go\n*** End Patch"
	if got := codexPatchFiles(p); fmt.Sprint(got) != "[docs.md x.go y.go]" {
		t.Errorf("codexPatchFiles = %v, want [docs.md x.go y.go]", got)
	}
}

// 自動の承認のレビュー（guardian）の使用量。ephemeral なレビュー役（guardian-v2 の sync_reviewer、guardian-v3 の会話）と
// 非同期の採点は、依頼したスレッドの raw_response_completed（guardian つき）にしか使用量を残さないので、そこから guardian.model の
// 料金で数える。プールしたレビュー役は自分の rollout（SubAgent(Other("guardian"))）に token_usage_record も書くので、
// 同じ response_id は重ねて数えない。形の違う行（使用量やモデルのないもの）は数えない。
func TestCodexGuardianUsage(t *testing.T) {
	home := t.TempDir()
	guard := func(ts, rid, model, usage string) string {
		return `{"timestamp":"` + ts + `","type":"event_msg","payload":{"type":"raw_response_completed","response_id":"` + rid +
			`","guardian":{"parent_turn_id":"t1","model":"` + model + `","incomplete_error":false},"token_usage":` + usage + `}}`
	}
	const u = `{"input_tokens":100000,"cached_input_tokens":0,"output_tokens":1000,"reasoning_output_tokens":0,"total_tokens":101000}`
	writeCodex(t, home, "thr-g",
		`{"timestamp":"2026-10-06T02:00:00.000Z","type":"session_meta","payload":{"id":"thr-g","timestamp":"2026-10-06T02:00:00.000Z","cwd":"/Users/me/web"}}`,
		`{"timestamp":"2026-10-06T02:00:01.000Z","type":"turn_context","payload":{"model":"gpt-6-sol"}}`,
		`{"timestamp":"2026-10-06T02:00:02.000Z","type":"event_msg","payload":{"type":"user_message","message":"直して"}}`,
		`{"timestamp":"2026-10-06T02:00:10.000Z","type":"token_usage_record","payload":{"thread_id":"thr-g","response_id":"r1","model":"gpt-6-sol","usage":`+u+`}}`,
		// ephemeral なレビュー役の応答（rollout は親のこの行だけ）
		guard("2026-10-06T02:00:20.000Z", "g-eph", "gpt-5.5", u),
		guard("2026-10-06T02:00:21.000Z", "g-eph", "gpt-5.5", u), // 同じ応答の書き直しは 1 回
		// プールしたレビュー役の応答（自分の rollout の token_usage_record にもある）
		guard("2026-10-06T02:00:30.000Z", "g-pool", "gpt-5.5", u),
		// 形の違うもの: 使用量がない・モデルがない・guardian がない
		`{"timestamp":"2026-10-06T02:00:40.000Z","type":"event_msg","payload":{"type":"raw_response_completed","response_id":"g-x","guardian":{"parent_turn_id":"t1","model":"gpt-5.5"},"token_usage":null}}`,
		guard("2026-10-06T02:00:41.000Z", "g-y", "", u),
		`{"timestamp":"2026-10-06T02:00:42.000Z","type":"event_msg","payload":{"type":"raw_response_completed","response_id":"g-z","token_usage":`+u+`}}`,
	)
	writeCodex(t, home, "thr-gr",
		`{"timestamp":"2026-10-06T02:00:25.000Z","type":"session_meta","payload":{"id":"thr-gr","parent_thread_id":"thr-g","timestamp":"2026-10-06T02:00:25.000Z","cwd":"/Users/me/web","source":{"subagent":{"other":"guardian"}}}}`,
		`{"timestamp":"2026-10-06T02:00:25.100Z","type":"event_msg","payload":{"type":"thread_settings_applied","thread_id":"thr-gr","thread_settings":{"model":"gpt-5.5"}}}`,
		`{"timestamp":"2026-10-06T02:00:26.000Z","type":"turn_context","payload":{"model":"gpt-5.5"}}`,
		`{"timestamp":"2026-10-06T02:00:30.000Z","type":"token_usage_record","payload":{"thread_id":"thr-gr","response_id":"g-pool","model":"gpt-5.5","usage":`+u+`}}`,
	)
	p := find(load(t, &Codex{Home: home}), "thr-g")
	if p == nil {
		t.Fatal("thr-g がない")
	}
	tokens := map[string]float64{}
	for _, e := range p.Usage.Events() {
		tokens[e.Model] += e.U.In
	}
	// 親: r1（gpt-6-sol）と ephemeral の g-eph（gpt-5.5）を 1 回ずつ。g-pool はレビュー役の rollout で数える
	if tokens["gpt-6-sol"] != 100000 || tokens["gpt-5.5"] != 100000 || len(tokens) != 2 {
		t.Errorf("親のモデルごとの入力 = %v, want gpt-6-sol 100000・gpt-5.5 100000", tokens)
	}
	s := p.Finish(15)
	// gpt-6-sol: 0.1M*2 + 0.001M*10 = 0.21。gpt-5.5: 0.1M*5 + 0.001M*30 = 0.53
	if want := core.Round(0.21+0.53, 4); s.Usage.Cost != want {
		t.Errorf("親の cost = %v, want %v", s.Usage.Cost, want)
	}
	if len(s.Subagents) != 1 || s.Subagents[0].Usage.In != 100000 || s.Subagents[0].Usage.Cost != 0.53 {
		t.Errorf("サブエージェント = %+v, want g-pool の 1 回（in 100000・cost 0.53）", s.Subagents)
	}
}

// codexFile.own の、写しの行を時刻で分ける場合: subagent_history_start_ordinal のあるファイルでも ordinal のない行は
// session_meta の時刻より前なら写し、印のない古い版（codexSkipTime）は session_meta の時刻より前の行が写し。時刻のない行は自分の行。
func TestCodexOwnByTime(t *testing.T) {
	start := ts(`2026-10-06T01:00:00.000Z`)
	line := func(at string, ord int) core.Obj {
		e := core.Obj{"type": "event_msg", "payload": core.Obj{"type": "agent_message", "message": at}}
		if at != "" {
			e["timestamp"] = at
		}
		if ord >= 0 {
			e["ordinal"] = float64(ord)
		}
		return e
	}
	cases := []struct {
		name string
		skip codexSkip
		in   []core.Obj
		want []string
	}{
		{"ordinal", codexSkipOrdinal, []core.Obj{
			line("2026-10-06T00:59:00.000Z", 3),  // ordinal が前: 写し
			line("2026-10-06T00:59:30.000Z", -1), // ordinal がなく、時刻が前: 写し
			line("2026-10-06T00:59:40.000Z", 5),  // ordinal が後: 自分の行（時刻は見ない）
			line("2026-10-06T01:00:10.000Z", -1), // ordinal がなく、時刻が後: 自分の行
			line("", -1),                         // ordinal も時刻もない: 自分の行
		}, []string{"2026-10-06T00:59:40.000Z", "2026-10-06T01:00:10.000Z", ""}},
		{"time", codexSkipTime, []core.Obj{
			line("2026-10-06T00:59:00.000Z", 3),
			line("2026-10-06T01:00:00.000Z", -1), // session_meta と同じ時刻は自分の行
			line("2026-10-06T01:00:10.000Z", 1),
			line("", -1),
		}, []string{"2026-10-06T01:00:00.000Z", "2026-10-06T01:00:10.000Z", ""}},
	}
	for _, c := range cases {
		cf := &codexFile{id: "thr", start: start, skip: c.skip, startOrdinal: 4}
		var got []string
		for _, e := range c.in {
			cf.own(e, func(e core.Obj) { got = append(got, core.Str(e["timestamp"])) })
		}
		if strings.Join(got, "|") != strings.Join(c.want, "|") {
			t.Errorf("%s: own = %q, want %q", c.name, got, c.want)
		}
	}
}

// 引数の文字列に入った JSON は、値が多すぎれば読まない（数 KB の .zst で何 GB ものメモリを使わせられるため）。
func TestCodexArgsTooManyValues(t *testing.T) {
	old := core.MaxValues
	core.MaxValues = 1000
	defer func() { core.MaxValues = old }()
	if got := codexArgs(core.Obj{"arguments": `{"cmd":"ls"}`}); core.Str(core.Map(got)["cmd"]) != "ls" {
		t.Errorf("ふつうの引数 = %v", got)
	}
	if got := codexArgs(core.Obj{"arguments": `{"cmd":"ls","x":[` + strings.Repeat("0,", 1000) + `0]}`}); got != nil {
		t.Errorf("値の多すぎる引数を読んだ: %.80v", got)
	}
}

// session_meta を探すときも、行の多すぎる .zst は断る（前は 6 KB のファイル 1 つに 5 秒かけていた）。
func TestCodexHeadRefusesTooManyLines(t *testing.T) {
	p := filepath.Join(t.TempDir(), "rollout-x.jsonl.zst")
	zstFile(t, p, []string{strings.Repeat("{}\n", 200_000)}, false)
	if h := readCodexHead(p); h.ok || h.err == nil || !strings.Contains(h.err.Error(), core.ErrZstdTooManyLines.Error()) {
		t.Errorf("head = %+v, want %v", h, core.ErrZstdTooManyLines)
	}
}
