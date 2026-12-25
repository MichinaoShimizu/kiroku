package source

import (
	"bufio"
	"encoding/json"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/MichinaoShimizu/kiroku/internal/core"
)

// Codex は OpenAI Codex CLI の履歴: <CODEX_HOME か ~/.codex>/sessions/YYYY/MM/DD/rollout-*.jsonl（新しい版は .jsonl.zst）
// と archived_sessions/。1 行は {timestamp, type, payload}。
//
//	session_meta  … id（スレッド ID）、cwd、git.branch、source（サブエージェントなら source.subagent.thread_spawn）
//	turn_context  … model
//	event_msg     … user_message（依頼）、agent_message、token_count（info.total_token_usage / last_token_usage）、
//	                thread_settings_applied（thread_settings.service_tier: サービスティア。priority が Fast、ultrafast、flex。
//	                なし・"default" は Standard。始めたとき・変えたとき・フォーク・再開で書く。そこからの応答の料金を決める）、
//	                item_completed（history_mode が paginated の版の発言。item.type は UserMessage / AgentMessage）
//	response_item … function_call / custom_tool_call / local_shell_call / web_search_call / tool_search_call /
//	                image_generation_call（ツール）、message（role が assistant なら応答。user に heartbeat の印）
//	token_usage_record … 新しい版の使用量（あればこちらを使い、token_count は使わない）
//	compacted     … コンパクション（会話を要約して文脈を空けた）1 回につき 1 行
//
// /review（レビュー）は、レビュー用のサブエージェント（session_meta.source.subagent が "review"、
// parent_thread_id が親）に任せ、その出来事の多くを親のファイルにも書き写す（LoadUnit の review）。
//
// サブエージェントやフォークのファイルは、親の履歴を自分の session_meta のあとにそのまま写している。
// 写した行の時刻は写したときのものなので、時刻では分けられない。写しの終わりは次の印で見分ける（codexFile.skip）。
//
//   - session_meta.subagent_history_start_ordinal があれば（paginated のサブエージェント）、行の ordinal がそれより前の行
//   - フォークかサブエージェントなら、自分のスレッド ID の thread_settings_applied より前の行
//     （写しと一緒に書く。写した親の thread_settings_applied は親のスレッド ID のまま。
//     印のない古い版で作ったファイルも再開すると書くので、写しと一緒に書いたものだけを印とみなす: codexSameWrite）
//   - どちらの印もない古い版は、これまでどおり session_meta の時刻より前の行
//
// thread/revert（巻き戻し）は同じスレッド ID の新しいファイルを作り、残す前半は session_meta.history_base で古いファイルを指す
// （写さない）。そういうファイルは codexChains で 1 つのスレッドにつなぐ。
type Codex struct {
	Home string

	mu    sync.Mutex
	heads map[string]codexHead // ファイルごとの session_meta（Units で親子をまとめるため。印が同じなら読み直さない）
}

// codexHead は、ファイルの先頭の session_meta から読んだスレッド ID と親のスレッド ID など。
type codexHead struct {
	stamp      string
	ok         bool // session_meta がある
	id, parent string
	start      *float64 // session_meta.timestamp（巻き戻しで作ったファイルは、作ったときの時刻）
	base       string   // history_base.thread_id（名前は thread_id だが、前半を持つファイルの rollout ID）
	baseEnd    float64  // history_base.end_ordinal_exclusive（前半として読む ordinal の上限。含まない）
	err        error    // 先頭を読めなかった（壊れた .zst など）
}

func (c *Codex) Name() string   { return "Codex" }
func (c *Codex) Family() string { return "codex" }
func (c *Codex) Where() string  { return c.Home }

// ChecksFormat は、知らない行の type を数えること（codexFormat）。
func (c *Codex) ChecksFormat() bool { return true }

// Watch は会話が入っている場所だけ。~/.codex の下にはログ（log/codex-tui.log）や history.jsonl などもあり、
// ずっと書き換わるので、Home ごと見張ると何か書かれるたびに全部を読み直してしまう。
func (c *Codex) Watch() []string {
	if c.Home == "" {
		return nil
	}
	return []string{filepath.Join(c.Home, "sessions"), filepath.Join(c.Home, "archived_sessions"), filepath.Join(c.Home, "session_index.jsonl")}
}

// DefaultCodexHome は CODEX_HOME か ~/.codex（どちらもわからなければ ""）。
func DefaultCodexHome() string {
	if d := os.Getenv("CODEX_HOME"); d != "" {
		return d
	}
	return inHome(".codex")
}

type codexFile struct {
	path                  string
	id, parent, role, cwd string
	branch, model, title  string
	tier                  string // いまのサービスティア（自分のスレッドの thread_settings_applied。core.ServiceTier でそろえた値）
	start                 *float64
	b                     *core.Builder
	events                []core.Event
	guardian              []codexGuardian    // 自動の承認のレビュー（guardian）の使用量（raw_response_completed）。読み終えてから重ならないものを events に足す
	windows               map[string]float64 // モデルごとの model_context_window（いちばん大きい値）
	skip                  codexSkip
	startOrdinal          float64    // skip が codexSkipOrdinal のとき、自分の最初の行の ordinal
	reviewer              bool       // レビュー用のサブエージェント（session_meta.source.subagent が "review"）
	copiedMeta            bool       // ほかのスレッドの session_meta（写した親のもの）があった
	copied                []core.Obj // codexSkipMarker で、印を待っているあいだの行（印があれば捨てる）
	first                 core.Obj   // 印を待っているあいだの、時刻のある最初の行（codexSameWrite。keep で copied に置かなくても）
	// keep は、印を待つあいだ copied に置く行（nil ならすべて）。CodeEdits は使う行だけを置く。
	keep func(core.Obj) bool
	// late は、印を待つあいだに first から codexCopyWindow より後の行が来た（このあとの印は写しの終わりにならない）。
	// それからは行を置かずにそのまま時刻で分け、印が来ても同じにする。overflow は、置いた行が codexCopyMax を超えた
	// （ふつうは写しと印を 1 回で書いた大きなフォーク。置いた行を捨て、印が来なければ数えない）。
	// どちらも、印のない大きなフォークでファイル全体をメモリに置かないため
	late, overflow bool
}

// meta は session_meta の行を読む。最初のものがこのスレッドのもので、2 つめからは写した親のもの。最初のものなら true。
func (cf *codexFile) meta(e core.Obj) bool {
	p := core.Map(e["payload"])
	if cf.id != "" {
		if core.Str(p["id"]) != cf.id {
			cf.copiedMeta = true // 写した親の session_meta（agent/control/spawn.rs のフォークは SessionMeta も写す）
		}
		return false
	}
	cf.id = core.Str(p["id"])
	cf.cwd = core.Str(p["cwd"])
	cf.branch = core.Str(core.Get(p, "git", "branch"))
	cf.start = ts(p["timestamp"])
	if cf.start == nil {
		cf.start = ts(e["timestamp"])
	}
	spawn := core.Map(core.Get(p, "source", "subagent", "thread_spawn"))
	cf.parent = codexParent(p)
	// レビュー用のサブエージェント（SubAgentSource::Review は {"subagent":"review"}）
	reviewer := core.Str(core.Get(p, "source", "subagent")) == "review"
	cf.reviewer = reviewer
	cf.role = firstNonEmpty(core.Str(spawn["agent_role"]), core.Str(p["agent_role"]), core.Str(spawn["agent_nickname"]), core.Str(p["agent_nickname"]))
	if reviewer && cf.role == "" {
		cf.role = "review"
	}
	if n, ok := core.Num(p["subagent_history_start_ordinal"]); ok {
		cf.skip, cf.startOrdinal = codexSkipOrdinal, n
	} else if cf.parent != "" || core.Str(p["forked_from_id"]) != "" {
		cf.skip = codexSkipMarker
	}
	return true
}

// before は、session_meta の時刻より前の行か（印のない古い版で、親から写した行）。
func (cf *codexFile) before(e core.Obj) bool {
	t := ts(e["timestamp"])
	return t != nil && cf.start != nil && *t < *cf.start
}

// own は、session_meta でない行 e を、親から写した行（フォーク・サブエージェント）でなければ handle に渡す。
// 印を待つ行は cf.copied に置き、読み終えたら flush を呼ぶ。LoadUnit と CodeEdits（/edits）が同じ分け方を使う。
func (cf *codexFile) own(e core.Obj, handle func(core.Obj)) {
	switch cf.skip {
	case codexSkipOrdinal:
		if n, ok := core.Num(e["ordinal"]); ok {
			if n < cf.startOrdinal {
				return
			}
		} else if cf.before(e) {
			return
		}
	case codexSkipMarker:
		if !codexOwnSettings(e, cf.id) {
			t := ts(e["timestamp"])
			if cf.first == nil && t != nil {
				cf.first = e
			}
			if !cf.late && t != nil {
				if f := ts(cf.first["timestamp"]); *t-*f > codexCopyWindow {
					// ここから後の印は写しと一緒に書いたものではない（codexSameWrite が偽になる）ので、印が来ても来なくても
					// 時刻で分けることになる。置いた行を渡し、このあとは置かずに分ける（時刻の順に書くファイルなら結果は同じ）
					cf.late = true
					cf.flush(handle)
				}
			}
			if cf.before(e) {
				return // 印が来ても来なくても数えない行（session_meta の時刻より前）は置かない
			}
			if cf.late {
				handle(e)
				return
			}
			if len(cf.copied) >= codexCopyMax {
				cf.overflow, cf.copied = true, nil
			}
			if !cf.overflow && (cf.keep == nil || cf.keep(e)) {
				cf.copied = append(cf.copied, e)
			}
			return
		}
		if cf.late {
			cf.skip = codexSkipTime
			break // 印より前の自分の行はもう渡した
		}
		// レビュー用のサブエージェントは親の履歴を写さずに始め（tasks/review.rs の initial_history が None）、
		// 自分のスレッド ID の thread_settings_applied はあとでコンパクションしたときに初めて書く。
		// 写した親の session_meta が印より前になければ、印より前も自分の行として時刻で分ける
		if codexSameWrite(cf.first, e) && (!cf.reviewer || cf.copiedMeta) {
			// 印より前はすべて写しで、印から後は自分の行（時刻では分けない）
			cf.skip, cf.start, cf.copied, cf.first = codexSkipTime, nil, nil, nil
			break
		}
		// 印のない古い版で作り、新しい版で再開したファイル（再開でも書く）。印より前には自分の行もあるので時刻で分ける
		cf.skip = codexSkipTime
		cf.flush(handle)
	default:
		if cf.before(e) {
			return
		}
	}
	handle(e)
}

// flush は、印を待っていた行のうち session_meta の時刻より前でないものを handle に渡す
// （印のない古い版のフォークやサブエージェントは、時刻で分ける）。
func (cf *codexFile) flush(handle func(core.Obj)) {
	for _, e := range cf.copied {
		if !cf.before(e) {
			handle(e)
		}
	}
	cf.copied, cf.first, cf.overflow = nil, nil, false
}

// codexSkip は、親から写した行をどう見分けるか。
type codexSkip int

const (
	codexSkipTime    codexSkip = iota // session_meta の時刻より前の行（印のない古い版）
	codexSkipOrdinal                  // ordinal が subagent_history_start_ordinal より前の行
	codexSkipMarker                   // 自分のスレッド ID の thread_settings_applied より前の行（見つからなければ時刻で分ける）
)

// codexOwnSettings は、ファイル自身のスレッドの thread_settings_applied か（フォークやサブエージェントの写しの終わりの印）。
func codexOwnSettings(e core.Obj, id string) bool {
	p := core.Map(e["payload"])
	return core.Str(e["type"]) == "event_msg" && core.Str(p["type"]) == "thread_settings_applied" &&
		id != "" && core.Str(p["thread_id"]) == id
}

// codexCopyWindow は、写しと印を 1 回でまとめて書いたとみなす幅（秒）。
const codexCopyWindow = 5 * 60

// codexCopyMax は、印を待つあいだ cf.copied に置く行の上限。超えたら置いた行を捨てる（codexFile.overflow）。
// 写しと印を一緒に書いたフォークなら結果は変わらない。印がなく、同じ時刻の行がこれより多いファイルは、その行を数えない。
const codexCopyMax = 20000

// codexSameWrite は、印より前の行が印と一緒に書かれた写しか（first は印より前の、時刻のある最初の行。なければ nil）。
// Codex は写しと印を 1 回でまとめて書き、写した行の時刻も書いたときのものなので、先頭の行と印の時刻はほとんど同じになる。
// 先頭の行がずっと前なら、印は古い版で作ったファイルを新しい版で再開したときのもので、その前には自分の行がある。
func codexSameWrite(first, marker core.Obj) bool {
	t := ts(marker["timestamp"])
	if f := ts(first["timestamp"]); f != nil {
		return t != nil && *t-*f <= codexCopyWindow
	}
	return true // 時刻のある行がない（時刻のない行はどのみち数えない）
}

func (c *Codex) files() []string {
	var out []string
	if c.Home == "" {
		return nil // 今のフォルダからの相対パスを読まない
	}
	seen := map[string]bool{} // archived_sessions と同じファイル名は 1 回だけ
	add := func(ps []string) {
		for _, p := range ps {
			base := strings.TrimSuffix(strings.TrimSuffix(filepath.Base(p), ".zst"), ".jsonl")
			if !seen[base] {
				seen[base] = true
				out = append(out, p)
			}
		}
	}
	for _, ext := range []string{"*.jsonl", "*.jsonl.zst"} {
		add(glob(filepath.Join(c.Home, "sessions", "*", "*", "*", ext)))
	}
	for _, ext := range []string{"*.jsonl", "*.jsonl.zst"} {
		add(glob(filepath.Join(c.Home, "archived_sessions", ext)))
	}
	return out
}

// titles は session_index.jsonl（{id, thread_name}、後のほうが新しい）。
func (c *Codex) titles() map[string]string {
	out := map[string]string{}
	if c.Home == "" {
		return out
	}
	core.ReadJSONL(filepath.Join(c.Home, "session_index.jsonl"), func(e core.Obj) {
		if id, name := core.Str(e["id"]), core.Str(e["thread_name"]); id != "" && name != "" {
			out[id] = name
		}
	})
	return out
}

// itemText は item_completed の発言（TurnItem）の文。UserMessage の content は {"type":"text","text":…} のほか画像なども並ぶので、
// 文のあるものだけをつなぐ。AgentMessage の content は {"type":"Text","text":…}。
func itemText(item core.Obj) string {
	var parts []string
	for _, b := range core.List(item["content"]) {
		if text := core.Str(core.Map(b)["text"]); text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n")
}

// codexTokens は Codex の使用量 → Tokens。cached_input_tokens と cache_write_input_tokens は
// どちらも input_tokens の内訳（Responses API の input_tokens_details.cached_tokens / cache_write_tokens）なので、
// 入力からは両方を引く。
func codexTokens(u any) core.Tokens {
	m := core.Map(u)
	in, cached, written := core.Count(m["input_tokens"]), core.Count(m["cached_input_tokens"]), core.Count(m["cache_write_input_tokens"])
	return core.Tokens{In: max(0, in-cached-written), Out: core.Count(m["output_tokens"]), CW: written, CR: cached}
}

// codexEvent は 1 つの使用量の記録。perRequest は u が応答 1 回分（last_token_usage・token_usage_record）のとき true で、
// そのときだけ入力の量で長いコンテキストの料金を選ぶ（古い形の差分は何回分かの合計なので、短いコンテキストの料金にする）。
// tier はそのときのサービスティアで、そのティアの料金にする（公式にないモデルは標準の料金で、TierStd に印を付ける）。
func codexEvent(t *float64, model, tier string, u core.Tokens, perRequest bool) core.Event {
	e := core.Event{T: t, U: u, Model: model, Req: perRequest, Tier: tier}
	if c, ok, std := core.EventCostTier(e); ok {
		e.Cost, e.TierStd = &c, std
	}
	return e
}

// codexTier は、thread_settings_applied のサービスティア。ok が false なら、このファイルのスレッドのものではない
// （/review のあいだに写したレビュー用のサブエージェントのものなど）か、thread_settings がない。
// thread_id のない古い版の行は、このファイルのスレッドのものとみなす（写した親の行は、その前に飛ばしている）。
func codexTier(p core.Obj, id string) (string, bool) {
	ts := core.Map(p["thread_settings"])
	if ts == nil {
		return "", false
	}
	if th := core.Str(p["thread_id"]); th != "" && th != id {
		return "", false
	}
	return core.ServiceTier(core.Str(ts["service_tier"])), true
}

// codexGuardian は、自動の承認のレビュー（guardian）の応答 1 回分の使用量。id は response_id。
type codexGuardian struct {
	id string
	ev core.Event
}

// codexGuardianUsage は、guardian の帰属（guardian.model）と使用量のある raw_response_completed の、応答 ID・モデル・使用量。
// Codex はレビュー役の応答ごとに、依頼したスレッドの rollout へこの行を書く（session/mod.rs の forward_guardian_usage、
// guardian-v2 の非同期の採点は record_guardian_usage）。guardian のない raw_response_completed は rollout に残らない
// （rollout の policy.rs）。形が違うもの（応答 ID・モデル・使用量のどれかがない）は ok が false で、数えない。
func codexGuardianUsage(p core.Obj) (id, model string, u core.Obj, ok bool) {
	g := core.Map(p["guardian"])
	id, model, u = core.Str(p["response_id"]), core.Str(g["model"]), core.Map(p["token_usage"])
	return id, model, u, g != nil && id != "" && model != "" && u != nil
}

// codexClaim は Codex のスレッドの Claim の鍵（core.Builder.Claim）。Kiro Crew の Codex の backend の会話（ACP の会話 ID がスレッド ID）は、
// Crew の記録から作るセッションに同じ鍵の Yield をつけ、Codex の記録のセッションがあればそちらだけを数える。
func codexClaim(id string) string { return "codex:" + id }

// Load は全部の会話を読む。読めないファイルがあっても残りは読み、最初のエラー（と残りの数）を返す。
func (c *Codex) Load(emit func(*core.Builder)) error {
	var errs fileErrs
	for _, u := range c.Units() {
		errs.add(c.LoadUnit(u, emit))
	}
	return errs.err()
}

// Units は、親のスレッドのファイルと、そのサブエージェント（孫も）のファイルのまとまり。
// サブエージェントは親のセッションにまとめるので、親子は一緒に読み直す。
// スレッド名（session_index.jsonl）は Tag に入れる。名前が変わったまとまりだけ読み直す。
func (c *Codex) Units() []Unit {
	if !isDir(c.Home) {
		return nil
	}
	files := c.files()
	heads := c.readHeads(files)
	parentOf := map[string]string{}
	for _, h := range heads {
		if h.ok && h.id != "" {
			parentOf[h.id] = h.parent
		}
	}
	// root はいちばん上の親のスレッド ID（親のファイルがなければ自分）
	root := func(id string) string {
		seen := map[string]bool{}
		for !seen[id] {
			seen[id] = true
			p, ok := parentOf[id]
			if !ok || p == "" {
				break
			}
			if _, ok := parentOf[p]; !ok {
				break
			}
			id = p
		}
		return id
	}
	titles := c.titles()
	var out []Unit
	at := map[string]int{}
	for i, path := range files {
		h := heads[i]
		if !h.ok {
			if h.err != nil { // 先頭すら読めなかったファイルは、それだけで 1 つにして LoadUnit でエラーを返す
				out = append(out, Unit{Key: path, Files: []string{path}})
			}
			continue // session_meta のないファイルは読まない（Load と同じ）
		}
		key := path
		if h.id != "" {
			key = root(h.id)
		}
		if j, ok := at[key]; ok {
			out[j].Files = append(out[j].Files, path)
			continue
		}
		at[key] = len(out)
		out = append(out, Unit{Key: path, Files: []string{path}, Tag: titles[key]})
	}
	return out
}

// readHeads は files それぞれの session_meta。前回と印が同じファイルは読み直さない。
func (c *Codex) readHeads(files []string) []codexHead {
	c.mu.Lock()
	defer c.mu.Unlock()
	next := map[string]codexHead{}
	out := make([]codexHead, len(files))
	for i, p := range files {
		stamp := Stamp([]string{p})
		h, ok := c.heads[p]
		if !ok || h.stamp != stamp {
			h = readCodexHead(p)
			h.stamp = stamp
		}
		next[p], out[i] = h, h
	}
	c.heads = next
	return out
}

// head は、1 つのファイルの session_meta（印が同じなら前に読んだものを使う）。
func (c *Codex) head(p string) codexHead {
	c.mu.Lock()
	defer c.mu.Unlock()
	stamp := Stamp([]string{p})
	if h, ok := c.heads[p]; ok && h.stamp == stamp {
		return h
	}
	h := readCodexHead(p)
	h.stamp = stamp
	if c.heads == nil {
		c.heads = map[string]codexHead{}
	}
	c.heads[p] = h
	return h
}

// readCodexHead は、最初の session_meta までだけ読む（ふつうは 1 行目）。
// err は、session_meta にたどり着く前に読めなくなったとき（消えていたときは nil）。
func readCodexHead(path string) codexHead {
	f, err := core.OpenRegular(path) // 名前つきパイプなどは開かない（読めないファイルとして知らせる）
	if err != nil {
		return codexHead{err: fileErr(path, err)}
	}
	defer f.Close()
	var src io.Reader = f
	zst := strings.HasSuffix(path, ".zst")
	if zst {
		d, err := core.NewZstdFileReader(f) // LoadUnit と同じ上限（session_meta のない短い行ばかりの .zst を、何秒もかけて読まない）
		if err != nil {
			return codexHead{err: fileErr(path, err)}
		}
		defer d.Close()
		src = d
	}
	r := bufio.NewReaderSize(src, 1<<16)
	for {
		line, long, err := core.ReadLine(r, core.MaxLine) // 長すぎる行・値の多すぎる行は飛ばす（LoadUnit が読めない行として知らせる）
		var e core.Obj
		if !long && !(zst && core.TooManyValues(line)) && json.Unmarshal(line, &e) == nil && core.Str(e["type"]) == "session_meta" {
			p := core.Map(e["payload"])
			h := codexHead{ok: true, id: core.Str(p["id"]), parent: codexParent(p), start: ts(p["timestamp"])}
			if h.start == nil {
				h.start = ts(e["timestamp"])
			}
			base := core.Map(p["history_base"])
			if end, ok := core.Num(base["end_ordinal_exclusive"]); ok {
				h.base, h.baseEnd = core.Str(base["thread_id"]), end
			}
			return h
		}
		if err == io.EOF {
			return codexHead{}
		}
		if err != nil {
			return codexHead{err: fileErr(path, err)}
		}
	}
}

// codexRolloutID は、ファイル名の rollout ID。ふつうは rollout-<時刻>-<スレッド ID>.jsonl でスレッド ID と同じ。
// thread/revert（巻き戻し）で作ったファイルは rollout-<時刻>-<スレッド ID>_<rollout ID>.jsonl（rollout_file_name.rs）。
func codexRolloutID(path string) string {
	base := strings.TrimSuffix(strings.TrimSuffix(filepath.Base(path), ".zst"), ".jsonl")
	rest, ok := strings.CutPrefix(base, "rollout-")
	if !ok || len(rest) <= 20 || rest[19] != '-' {
		return ""
	}
	ids := rest[20:]
	if _, r, ok := strings.Cut(ids, "_"); ok {
		return r
	}
	return ids
}

// codexSegment は、1 つのスレッドとして続けて読むファイルの 1 つ。limit が 0 以上なら、ordinal がそれより前の行だけを読む。
type codexSegment struct {
	path  string
	limit float64
}

// codexChains は、まとまりのファイルを、1 つのスレッドとして読むファイルの並び（古いほうから）に分ける。
// thread/revert（巻き戻し、paginated だけ）は、残す前半を写さずに新しいファイルを作り、session_meta.history_base で
// 古いファイルの前半（ordinal が end_ordinal_exclusive より前の行）を指す。古いファイルはそのまま残り、どちらも同じスレッド ID。
// 同じスレッド ID のファイルが history_base でつながっていれば、いまのファイル（ほかのどれからも指されていない、
// いちばん新しいもの）だけを、指している前半とつないで 1 つにする。巻き戻して消したターン（前半より後の行）と、
// いまのファイルからたどれない古いファイルは読まない。ほかのスレッドを指す history_base（paginated のフォーク）はたどらない。
func (c *Codex) codexChains(files []string) [][]codexSegment {
	if len(files) < 2 {
		var out [][]codexSegment
		for _, p := range files {
			out = append(out, []codexSegment{{path: p, limit: -1}})
		}
		return out
	}
	heads := make([]codexHead, len(files))
	at := map[[2]string]int{} // スレッド ID と rollout ID → files の位置
	for i, p := range files {
		heads[i] = c.head(p)
		if h := heads[i]; h.ok && h.id != "" {
			at[[2]string{h.id, codexRolloutID(p)}] = i
		}
	}
	referenced := map[int]bool{}
	reverted := map[string]bool{} // 巻き戻したことのあるスレッド ID
	for i, h := range heads {
		if h.base == "" {
			continue
		}
		if j, ok := at[[2]string{h.id, h.base}]; ok && j != i {
			referenced[j], reverted[h.id] = true, true
		}
	}
	// 巻き戻したスレッドごとに、いまのファイル（指されていないもののうち、いちばん新しいもの）
	current := map[string]int{}
	for i, h := range heads {
		if !h.ok || !reverted[h.id] || referenced[i] {
			continue
		}
		j, ok := current[h.id]
		if !ok || codexNewer(heads[i], files[i], heads[j], files[j]) {
			current[h.id] = i
		}
	}
	var out [][]codexSegment
	for i, p := range files {
		h := heads[i]
		if !h.ok || !reverted[h.id] {
			out = append(out, []codexSegment{{path: p, limit: -1}})
			continue
		}
		if current[h.id] != i {
			continue // 前半として読むか、巻き戻しで使われなくなったファイル
		}
		chain := []codexSegment{{path: p, limit: -1}}
		seen := map[int]bool{i: true}
		limit := -1.0
		for h.base != "" {
			j, ok := at[[2]string{h.id, h.base}]
			if !ok || seen[j] {
				break
			}
			seen[j] = true
			if limit < 0 || h.baseEnd < limit {
				limit = h.baseEnd
			}
			chain = append([]codexSegment{{path: files[j], limit: limit}}, chain...)
			h = heads[j]
		}
		out = append(out, chain)
	}
	return out
}

// codexNewer は、a のファイルが b より新しいか（session_meta の時刻。同じならファイルの名前の後ろのほう）。
func codexNewer(a codexHead, pa string, b codexHead, pb string) bool {
	if a.start != nil && b.start != nil && *a.start != *b.start {
		return *a.start > *b.start
	}
	return pa > pb
}

// codexParent は、サブエージェントのスレッドの親のスレッド ID（サブエージェントでなければ空）。
func codexParent(p core.Obj) string {
	spawn := core.Map(core.Get(p, "source", "subagent", "thread_spawn"))
	return firstNonEmpty(core.Str(spawn["parent_thread_id"]), core.Str(p["parent_thread_id"]))
}

// codexArgs は、function_call の引数（文字列に入った JSON）。値が多すぎるもの（core.TooManyValues）は読まない。
func codexArgs(p core.Obj) any {
	raw := core.Str(p["arguments"])
	if core.TooManyValues(raw) {
		return nil
	}
	var args any
	json.Unmarshal([]byte(raw), &args)
	return args
}

// LoadUnit は 1 つのまとまり（Units の 1 つ）を読む。
// 読めないファイルがあっても、読めた分は出す。
func (c *Codex) LoadUnit(u Unit, emit func(*core.Builder)) error {
	var errs fileErrs
	var all []*codexFile
	var fm core.Format // 形の手がかり（kiroku serve --check の「Format check」）。このまとまりで最初に出すセッションに付ける
	// unitRecords は、このまとまりのどれかのファイルの token_usage_record の response_id。プールしたレビュー役（guardian）は
	// 自分の rollout（サブエージェント）に token_usage_record を書き、同じ応答を依頼したスレッドにも raw_response_completed で書くので、
	// そちらにある応答は raw_response_completed から数えない
	unitRecords := map[string]bool{}
	for _, chain := range c.codexChains(u.Files) {
		cf := &codexFile{path: chain[len(chain)-1].path, windows: map[string]float64{}}
		var userMsgs, fallback []codexMsg
		sawEvents := false // user_message か item_completed の UserMessage がある（なければ response_item の user を使う）
		// heartbeats は、response_item に印（content_item_kinds が user.heartbeat だけ）のあった、予定（heartbeat）が入れた文。
		// Codex はその response_item を書いてから、同じ文の user_message（paginated は item_completed）を書く。
		// beat は、いまのターンが heartbeat のものか（そのあいだの応答は、人の依頼への応答として割り当てない）
		var heartbeats []string
		beat := false
		// review は、/review のあいだ（親のファイルの entered_review_mode から exited_review_mode まで）か。
		// そのあいだの user_message・UserMessage と agent_message には、レビュー用のサブエージェントの行を写したものがまじる
		// （tasks/review.rs の process_review_events）。親しか書かない行（codexParentOnly）が来たら終える。
		// reviewTarget は entered_review_mode の target、reviewPrompt はそのあいだで見たレビューの依頼の文
		review := false
		var reviewTarget core.Obj
		reviewPrompt := ""
		startReview := func(t *float64, hint string, target core.Obj) {
			sawEvents, review, beat, reviewTarget, reviewPrompt = true, true, false, target, ""
			cf.b.Tick(t) // 人が始めた
			cf.b.Turn()
			userMsgs = append(userMsgs, codexMsg{t: t, text: strings.TrimSpace("/review " + strings.TrimSpace(hint)), review: true})
		}
		// input は、user_message・UserMessage の文。heartbeat の印のあった文なら人の依頼にしない。
		// thread は item_completed の thread_id（user_message にはない）
		input := func(t *float64, text, thread string) {
			sawEvents = true
			if review && codexReviewerInput(thread, cf.id, text, reviewTarget, &reviewPrompt) {
				cf.b.Agent(t) // Codex が作ったレビューの依頼の文（サブエージェントのもの）。人の依頼ではない
				return
			}
			review = false // サブエージェントのものと言えない文は、人の依頼として数える
			m := codexMsg{t: t, text: text}
			for i, h := range heartbeats {
				if h == strings.TrimSpace(text) {
					m.beat = true
					heartbeats = append(heartbeats[:i:i], heartbeats[i+1:]...)
					break
				}
			}
			beat = m.beat
			if m.beat {
				cf.b.Agent(t) // 人が打ったものではない
			} else {
				cf.b.Tick(t)
			}
			cf.b.Turn() // 依頼はあとでまとめて足すので、ここで応答の区切りを入れる
			if text != "" {
				userMsgs = append(userMsgs, m)
			}
		}
		reply := func(t *float64, text string) {
			cf.b.Agent(t)
			if !beat && !review { // heartbeat のターンの応答と、写したサブエージェントの途中の文は、人の依頼への応答ではない
				cf.b.Reply(t, "", text)
			}
		}
		var lastTotal float64 = -1
		// recModel は、直前の token_usage_record のモデル（応答ごとに選んだモデル）。Codex は応答ごとに token_usage_record を
		// 書いてから token_count を書くので、次の token_count の model_context_window はこのモデルの分として覚える
		// （料金と同じモデルで引けるように）。使ったら空にする
		recModel := ""
		var lastInfo, lastLimits, lastLast string // lastLast: 前の token_count の last_token_usage
		var prevTotal core.Tokens
		records := map[string]bool{}
		prs := newPRCalls() // PR の操作（作成・マージ・レビュー）の呼び出し（gh pr create・create_pull_request）。結果（*_call_output）が成功なら数える
		var fromCounts, fromRecords []core.Event
		var countMeas, recordMeas []core.Measure
		// cutEvents・cutMeas は、最初の token_usage_record を読んだときの fromCounts・countMeas の長さ（-1 はまだ無い）。
		// 古い版で始めて新しい版で再開したファイルは、そこまでを token_count から、そこからを token_usage_record から数える
		cutEvents, cutMeas := -1, -1
		handle := func(e core.Obj) {
			t := ts(e["timestamp"])
			p := core.Map(e["payload"])
			typ := core.Str(e["type"])
			if t == nil {
				return
			}
			s := cf.b
			if review && codexParentOnly(e, cf.id) {
				review = false
			}
			switch typ {
			case "turn_context":
				if m := core.Str(p["model"]); m != "" {
					cf.model = m
				}
				if cwd := core.Str(p["cwd"]); cwd != "" && cf.cwd == "" {
					cf.cwd = cwd
				}
				s.Agent(t)
			case "event_msg":
				switch core.Str(p["type"]) {
				case "user_message":
					input(t, core.Str(p["message"]), "")
				case "agent_message": // 人に返した文（依頼の流れに出す）
					reply(t, core.Str(p["message"]))
				case "token_count":
					s.Agent(t)
					if rl := core.Map(p["rate_limits"]); rl != nil {
						// rate_limit_reached_type は使用量の上限の 429（usage_limit_reached）のときだけ入る。
						// Codex は最後のスナップショットを次の token_count にもそのまま書くので、同じものの書き直しは数えない
						raw, _ := json.Marshal(rl)
						if core.Str(rl["rate_limit_reached_type"]) != "" && string(raw) != lastLimits {
							s.LimitUntil(t, codexResetAt(rl))
						}
						lastLimits = string(raw)
						codexRateLimits(s, t, rl)
					}
					info := core.Map(p["info"])
					if info == nil {
						return
					}
					model := cf.model
					if recModel != "" {
						model, recModel = recModel, ""
					}
					if w := core.NumOr0(info["model_context_window"]); w > 0 {
						cf.windows[model] = max(cf.windows[model], w)
					}
					raw, _ := json.Marshal(info)
					total := core.NumOr0(core.Get(info, "total_token_usage", "total_tokens"))
					if string(raw) == lastInfo || total == lastTotal {
						return // 同じ値の書き直し
					}
					if codexFull(info) {
						// コンテキストがあふれた（ContextWindowExceeded）ときに Codex が書く「満杯」の印。応答ではない
						lastInfo, lastTotal, prevTotal = string(raw), total, codexTokens(info["total_token_usage"])
						countMeas = append(countMeas, core.Measure{Key: "context_used", T: t, V: 1})
						return
					}
					cur := codexTokens(info["total_token_usage"])
					u := cur // 1 回目は合計がそのまま 1 回分
					perRequest, stale := false, false
					lastRaw, _ := json.Marshal(info["last_token_usage"])
					delta := core.Tokens{In: max(0, cur.In-prevTotal.In), Out: max(0, cur.Out-prevTotal.Out),
						CW: max(0, cur.CW-prevTotal.CW), CR: max(0, cur.CR-prevTotal.CR)}
					if last := core.Map(info["last_token_usage"]); last != nil && lastTotal >= 0 && string(lastRaw) == lastLast && delta != codexTokens(last) {
						// 途中で終わった応答（response.incomplete）の使用量は、合計にだけ足して last_token_usage は前の応答のまま書く
						// （codex-rs の record_incomplete_response_usage → SpendingOnly）。前の応答を重ねて数えず、合計の差をその応答の分にする
						u, perRequest, stale = delta, true, true
					} else if last != nil {
						u, perRequest = codexTokens(last), true
					} else if lastTotal >= 0 { // 古い形: 前回の合計との差
						u = core.Tokens{In: max(0, cur.In-prevTotal.In), Out: max(0, cur.Out-prevTotal.Out),
							CW: max(0, cur.CW-prevTotal.CW), CR: max(0, cur.CR-prevTotal.CR)}
					}
					if !perRequest && total > lastTotal {
						// last_token_usage のないとても古い版: 合計が増えたら応答 1 回（中身の内訳はない）
						countMeas = append(countMeas, core.Measure{Key: "responses", T: t, V: 1})
					}
					lastInfo, lastTotal, prevTotal, lastLast = string(raw), total, cur, string(lastRaw)
					fromCounts = append(fromCounts, codexEvent(t, cf.model, cf.tier, u, perRequest))
					if stale { // 前の応答の last_token_usage で、出力やコンテキストの使用率を重ねて測らない
						countMeas = append(countMeas, core.Measure{Key: "responses", T: t, V: 1}, core.Measure{Key: "output", T: t, V: u.Out})
					} else {
						countMeas = append(countMeas, codexMeasures(t, core.Map(info["last_token_usage"]), core.NumOr0(info["model_context_window"]))...)
					}
				case "raw_response_completed":
					// 自動の承認のレビュー（guardian）の応答の使用量。guardian.model（レビュー役が実際に使ったモデル）の料金にする。
					// 読み終えてから、レビュー役の rollout の token_usage_record と同じ応答を除いて足す
					s.Agent(t)
					if id, model, u, ok := codexGuardianUsage(p); ok {
						cf.guardian = append(cf.guardian, codexGuardian{id: id, ev: codexEvent(t, model, "", codexTokens(u), true)})
					}
				case "thread_settings_applied": // スレッドの設定（全部を書き直す）。サービスティアはここにしかない
					s.Agent(t)
					if tier, ok := codexTier(p, cf.id); ok {
						cf.tier = tier
					}
				case "entered_review_mode": // legacy の版の /review の始まり（paginated は item_completed の EnteredReviewMode）
					startReview(t, core.Str(p["user_facing_hint"]), core.Map(p["target"]))
				case "task_complete", "turn_complete": // 名前は task_complete（turn_complete も同じものとして読む）
					s.Agent(t)
					if e := core.Map(p["error"]); e != nil { // うまく終わらなかったターン（時間は数えない）
						if codexLimitError(e) {
							s.Limit(t, "")
						}
						return
					}
					if v, ok := core.Num(p["time_to_first_token_ms"]); ok && v >= 0 {
						s.Measure("ttft", t, v/1000)
					}
					if v, ok := core.Num(p["duration_ms"]); ok && v >= 0 {
						s.Measure("turn_duration", t, v/1000)
					}
				case "mcp_tool_call_end":
					// legacy の版が残す MCP のツールの呼び出しの終わり。result は Rust の Result（{"Err": 文} か {"Ok": {…, "isError": true}}）。
					// 結果（function_call_output）には success がないので、失敗したものはここで PR の操作から外す
					s.Agent(t)
					if id := core.Str(p["call_id"]); prs.waiting(id) {
						if r := core.Map(p["result"]); r["Err"] != nil || core.Map(r["Ok"])["isError"] == true {
							prs.result(s, id, false, "", t)
						}
					}
				case "turn_aborted":
					s.Agent(t)
					if core.Str(p["reason"]) == "interrupted" { // 人が止めた（replaced・review_ended・budget_limited は数えない）
						s.Interrupt(t)
					}
				case "item_completed":
					// Paginated rollouts persist user turns as ItemCompleted(UserMessage)
					// instead of the legacy UserMessage event.
					item := core.Map(p["item"])
					// TurnItem は #[serde(tag = "type")] だけで名前を変えていないので、型の名前がそのまま入る
					switch core.Str(item["type"]) {
					case "UserMessage":
						input(t, itemText(item), core.Str(p["thread_id"]))
					case "AgentMessage": // 人に返した文（依頼の流れに出す）
						reply(t, itemText(item))
					case "EnteredReviewMode":
						startReview(t, core.Str(item["user_facing_hint"]), core.Map(item["target"]))
					default:
						s.Agent(t)
					}
				default:
					s.Agent(t)
				}
			case "compacted":
				// コンパクション（会話を要約して文脈を空けた）。ローカル・リモート（v2 も）・トークン予算のどれも
				// replace_compacted_history で 1 回につき 1 行書き、履歴の形（legacy・paginated）によらず残る
				// （rollout の policy.rs）。同じ 1 回の context_compacted（legacy だけ）や item_completed の
				// ContextCompaction（paginated）は数えない。フォークやサブエージェントが写した親の行は、上で飛ばしている
				s.Agent(t)
				s.Compact(t, "")
			case "token_usage_record":
				if th := core.Str(p["thread_id"]); th != "" && cf.id != "" && th != cf.id {
					return // ほかのスレッドの使用量（Codex は自分の thread_id で書く。写した親の行は上で飛ばしている）
				}
				s.Agent(t)
				id := core.Str(p["response_id"])
				if id != "" && records[id] {
					return
				}
				records[id] = true
				if id != "" {
					unitRecords[id] = true
				}
				if cutEvents < 0 {
					cutEvents, cutMeas = len(fromCounts), len(countMeas)
				}
				// 新しい版は応答ごとに選んだモデル（model）を書く。ターンの途中でモデルが変わっても、その応答のモデルの料金にする。
				// ない（古い版）なら turn_context のモデル
				model := cf.model
				if m := core.Str(p["model"]); m != "" {
					model = m
				}
				recModel = model
				fromRecords = append(fromRecords, codexEvent(t, model, cf.tier, codexTokens(p["usage"]), true))
				recordMeas = append(recordMeas, codexMeasures(t, core.Map(p["usage"]), 0)...)
			case "response_item":
				switch core.Str(p["type"]) {
				case "function_call":
					args := codexArgs(p)
					s.Tool(core.Str(p["name"]), args)
					codexEdited(s, core.Str(p["name"]), args)
					prs.call(core.Str(p["call_id"]), core.Str(p["name"]), args, t)
					s.Measure("tool_calls", t, 1)
					s.Agent(t)
				case "custom_tool_call":
					s.Tool(core.Str(p["name"]), nil)
					codexEdited(s, core.Str(p["name"]), core.Str(p["input"]))
					// 自由形式の入力（apply_patch のパッチなど）はコマンドとは限らないので、名前（create_pull_request）だけで見る
					prs.call(core.Str(p["call_id"]), core.Str(p["name"]), nil, t)
					s.Measure("tool_calls", t, 1)
					s.Agent(t)
				case "local_shell_call":
					// モデルが直接呼ぶシェル（Responses API の local_shell）。action は {"type":"exec","command":[…]}
					action := core.Map(p["action"])
					s.Tool("local_shell", nil)
					codexEdited(s, "local_shell", action)
					prs.call(core.Str(p["call_id"]), "local_shell", action, t)
					s.Measure("tool_calls", t, 1)
					s.Agent(t)
				case "web_search_call", "tool_search_call", "image_generation_call":
					// サーバーやクライアントで動くツール（ウェブ検索・ツールの検索・画像の生成）。function_call とは別の項目で残る
					s.Tool(strings.TrimSuffix(core.Str(p["type"]), "_call"), nil)
					s.Measure("tool_calls", t, 1)
					s.Agent(t)
				case "function_call_output", "custom_tool_call_output":
					// ツールの結果。PR の操作の呼び出しなら、成功したか（終了コード）を見て、出力から PR の URL を探す
					if id := core.Str(p["call_id"]); prs.waiting(id) {
						text, ok := codexCallOutput(p["output"])
						prs.result(s, id, ok, text, t)
					}
					s.Agent(t)
				case "message":
					var parts []string
					for _, b := range core.List(p["content"]) {
						parts = append(parts, core.Str(core.Map(b)["text"]))
					}
					switch core.Str(p["role"]) {
					case "user":
						if review { // レビューの終わりに Codex が書く結果（<user_action>）。人の発言ではない
							s.Agent(t)
							break
						}
						text := strings.Join(parts, "\n")
						m := codexMsg{t: t, text: text, beat: codexHeartbeat(p)}
						if m.beat {
							heartbeats = append(heartbeats, strings.TrimSpace(text))
							beat = true
							s.Agent(t)
						} else {
							if codexHuman(text) {
								beat = false
							}
							s.Tick(t)
						}
						s.Turn() // 依頼はあとでまとめて足すので、ここで応答の区切りを入れる
						fallback = append(fallback, m)
					case "assistant":
						reply(t, strings.Join(parts, "\n")) // 人に返した文
					default: // developer（Codex が足す指示）などは応答ではない
						s.Agent(t)
					}
				default:
					s.Agent(t)
				}
			default:
				s.Agent(t)
			}
		}
		line := func(e core.Obj) {
			if core.Str(e["type"]) == "session_meta" {
				if cf.meta(e) {
					cf.b = core.NewBuilder("Codex", cf.id)
					cf.b.File = cf.path
				}
				return
			}
			if cf.b == nil {
				return
			}
			cf.own(e, handle) // 親から写した履歴は数えない
		}
		for _, seg := range chain {
			errs.file(seg.path, core.ReadJSONLBad(seg.path, func(e core.Obj) {
				codexFormat(&fm, e)
				if seg.limit >= 0 && core.Str(e["type"]) != "session_meta" {
					// 巻き戻したスレッドの前半: ordinal が history_base の上限より前の行だけ（後ろは巻き戻して消したターン）
					if n, ok := core.Num(e["ordinal"]); !ok || n >= seg.limit {
						return
					}
				}
				line(e)
			}, &fm.Bad))
		}
		if cf.b == nil {
			continue
		}
		cf.b.File = cf.path
		cf.flush(handle)
		pending, meas := fromCounts, countMeas
		if cutEvents >= 0 {
			// 新しい版は応答ごとに token_usage_record を書いてから token_count を書く（同じ応答を重ねて書いている）。
			// 最初の token_usage_record より前の token_count は、古い版で書いた分（再開すると同じファイルに足していく）
			pending = append(append([]core.Event(nil), fromCounts[:cutEvents]...), fromRecords...)
			meas = append(append([]core.Measure(nil), countMeas[:cutMeas]...), recordMeas...)
			for _, m := range countMeas[cutMeas:] { // コンテキストの使用率は token_count にしかない
				if m.Key == "context_used" {
					meas = append(meas, m)
				}
			}
		}
		cf.b.Measures = append(cf.b.Measures, meas...)
		// 依頼の文は event_msg.user_message（paginated は item_completed の UserMessage）を使う。ない古い版だけ response_item の user を使う
		msgs := userMsgs
		if !sawEvents {
			msgs = fallback
		}
		for _, m := range msgs {
			if m.review {
				cf.b.Command(m.t, m.text)
				continue
			}
			if m.beat { // 予定（heartbeat）が入れた文。人の依頼ではない
				cf.b.Inject(m.t, "agent", m.text)
				continue
			}
			if !sawEvents && codexInjected(m.text) { // Codex が足した文（<environment_context> などのタグは Prompt が分ける）
				cf.b.Inject(m.t, "other", m.text)
				continue
			}
			cf.b.Prompt(m.t, m.text)
		}
		cf.events = pending
		cf.title = u.Tag
		all = append(all, cf)
	}
	// guardian の使用量は、レビュー役の rollout（token_usage_record）にない応答だけを、1 回ずつ足す
	seenGuardian := map[string]bool{}
	for _, cf := range all {
		for _, g := range cf.guardian {
			if !unitRecords[g.id] && !seenGuardian[g.id] {
				seenGuardian[g.id] = true
				cf.events = append(cf.events, g.ev)
			}
		}
		cf.guardian = nil
	}
	// サブエージェントのファイルは親のセッションにまとめる
	byID := map[string]*codexFile{}
	for _, cf := range all {
		byID[cf.id] = cf
	}
	// topOf は、まとめて表示するいちばん上の親のスレッド（親のファイルがなければ自分）。親をたどった結果を覚えて、
	// 長い親子の連なりでもスレッドごとに 1 度だけたどる。自分を親にする（壊れた）スレッドでも止まる
	tops := map[string]*codexFile{}
	topOf := func(cf *codexFile) *codexFile {
		if t := tops[cf.id]; t != nil {
			return t
		}
		path := []*codexFile{}
		seen := map[string]bool{}
		x := cf
		for !seen[x.id] && tops[x.id] == nil {
			seen[x.id] = true
			path = append(path, x)
			p := byID[x.parent]
			if x.parent == "" || p == nil {
				break
			}
			x = p
		}
		top := x
		if t := tops[x.id]; t != nil {
			top = t
		}
		for _, y := range path {
			tops[y.id] = top
		}
		return top
	}
	// 親の最初の時刻。サブエージェントは親より前には動かないので、それより前の時刻は親の活動に入れない
	firsts := map[*codexFile]float64{}
	for _, cf := range all {
		if cf.parent == "" || byID[cf.parent] == nil {
			continue
		}
		top := topOf(cf)
		first, ok := firsts[top]
		if !ok {
			first = math.Inf(1)
			for _, t := range top.b.Times {
				if t != 0 && t < first {
					first = t
				}
			}
			firsts[top] = first
		}
		if top != cf { // 自分を親にするスレッドは、自分に足さない
			// サブエージェントが動いた時刻は、いちばん上の親のセッションで AI が動いていた時刻にする（Kiro Crew と同じ）。
			// サブエージェントのサブエージェントは、先に親へまとめたかどうかによらず、まとめて表示するセッションに入れる
			for i := range cf.b.Times {
				if cf.b.Times[i] >= first {
					top.b.Agent(&cf.b.Times[i])
				}
			}
		}
	}
	for _, cf := range all {
		if cf.parent == "" || byID[cf.parent] == nil {
			continue
		}
		parent := byID[cf.parent].b
		parent.Measures = append(parent.Measures, cf.b.Measures...) // サブエージェントの分も親のセッションの数字に入れる
		parent.Outputs = append(parent.Outputs, cf.b.Outputs...)    // サブエージェントが作った・マージした・レビューした PR も、親のセッションのアウトプット
		parent.Limits = append(parent.Limits, cf.b.Limits...)       // サブエージェントが上限に当たっても、止まったのは親のセッションの作業
		parent.LimitResets = append(parent.LimitResets, cf.b.LimitResets...)
		parent.LimitResetAt = append(parent.LimitResetAt, cf.b.LimitResetAt...)
		var start, end *float64
		if len(cf.b.Times) > 0 {
			ts := append([]float64(nil), cf.b.Times...)
			sort.Float64s(ts)
			start, end = &ts[0], &ts[len(ts)-1]
		}
		var model *string
		if cf.model != "" {
			model = &cf.model
		}
		tools := 0.0
		for _, n := range cf.b.ToolCounts() {
			tools += float64(n)
		}
		parent.Subagents = append(parent.Subagents, core.Subagent{Type: firstNonEmpty(cf.role, "subagent"), Desc: firstPrompt(cf.b),
			Start: start, End: end, Model: model, Tools: tools, Usage: core.SumUsage(cf.events), Events: cf.events})
	}
	for _, cf := range all {
		if cf.parent != "" && byID[cf.parent] != nil {
			continue
		}
		s := cf.b
		s.Project, s.Branch = cf.cwd, cf.branch
		s.Title = cf.title
		// サブエージェントの分を足したので、時刻の順に並べ直して 1 分以内のものをまとめ直す
		type hit struct{ t, at float64 }
		hits := make([]hit, len(s.Limits))
		for i, t := range s.Limits {
			hits[i] = hit{t, s.LimitResetAt[i]}
		}
		sort.SliceStable(hits, func(a, b int) bool { return hits[a].t < hits[b].t })
		s.Limits, s.LimitResets, s.LimitResetAt = nil, nil, nil // Codex の上限には解除の時刻の文がない（時刻は resets_at）
		for i := range hits {
			s.LimitUntil(&hits[i].t, hits[i].at)
		}
		for _, ev := range cf.events {
			s.AddEvent(ev)
		}
		s.CtxWindow = core.PeakContextWindowFrom(cf.events, cf.windows) // 「長い会話」の最大の目安（ウィンドウの半分）
		if s.Project != "" {
			s.Resume = core.ResumeCmd(s.Project, "codex resume", s.ID)
		}
		if s.ID != "" {
			s.Claim = codexClaim(s.ID) // Kiro Crew の Codex の backend の会話（CrewInfo.codexClaim）は、こちらだけを数える
		}
		if !fm.Empty() {
			f := fm
			s.Format, fm = &f, core.Format{} // 2 つめからは付けない（同じまとまりを 2 度数えない）
		}
		emit(s)
	}
	return errs.err()
}

// codexKinds は、kiroku が知っている rollout の行の type。codexEvents と codexItems は event_msg と response_item の payload.type。
// どれも、読むものと、あることを知っていてわざと読まないもの（作業の時刻にだけ入れる）を並べる。ここにないものは、
// kiroku serve --check の「Format check」で知らない種類に数える（event_msg と response_item の中のものは「event_msg:名前」の形）。
// 名前は codex-rs の protocol（RolloutItem・EventMsg・ResponseItem）から。item_completed の中の TurnItem は数えない
var (
	codexKinds = map[string]bool{"session_meta": true, "turn_context": true, "event_msg": true, "response_item": true, "compacted": true, "token_usage_record": true,
		// わざと読まないもの（0.162 からの rollout の policy.rs で残す種類。エージェントどうしのやりとり・状態の控えなど）
		"world_state": true, "retained_context": true, "security_risk_score": true, "inter_agent_communication": true,
		"inter_agent_communication_metadata": true, "realtime_item": true,
		// app-server のホストが動的なツールを入れかえたとき（0.170 の policy.rs・rollout_payload.rs）
		"dynamic_tools_updated": true}
	// codexEvents の 1 段めは読むもの、残りはわざと読まないもの
	codexEvents = map[string]bool{
		"user_message": true, "agent_message": true, "token_count": true, "thread_settings_applied": true, "entered_review_mode": true,
		"task_complete": true, "turn_complete": true, "turn_aborted": true, "item_completed": true, "mcp_tool_call_end": true,

		"exited_review_mode": true, "task_started": true, "turn_started": true, "item_started": true, "error": true, "warning": true,
		"stream_error": true, "background_event": true, "session_configured": true, "shutdown_complete": true, "deprecation_notice": true,
		"agent_message_delta": true, "agent_message_content_delta": true, "agent_reasoning": true, "agent_reasoning_delta": true,
		"agent_reasoning_raw_content": true, "agent_reasoning_raw_content_delta": true, "agent_reasoning_section_break": true,
		"reasoning_content_delta": true, "reasoning_raw_content_delta": true, "context_compacted": true, "thread_rolled_back": true,
		"thread_name_updated": true, "undo_started": true, "undo_completed": true, "plan_update": true, "turn_diff": true,
		"exec_command_begin": true, "exec_command_output_delta": true, "exec_command_end": true, "terminal_interaction": true,
		"exec_approval_request": true, "apply_patch_approval_request": true, "elicitation_request": true, "request_user_input": true,
		"patch_apply_begin": true, "patch_apply_end": true, "mcp_tool_call_begin": true,
		"mcp_startup_update": true, "mcp_startup_complete": true, "mcp_list_tools_response": true,
		"web_search_begin": true, "web_search_end": true, "image_generation_begin": true, "image_generation_end": true,
		"view_image_tool_call": true, "get_history_entry_response": true, "list_custom_prompts_response": true, "list_skills_response": true,
		"raw_response_item": true, "model_reroute": true,
		"collab_agent_spawn_begin": true, "collab_agent_spawn_end": true, "collab_agent_interaction_begin": true, "collab_agent_interaction_end": true,
		"collab_waiting_begin": true, "collab_waiting_end": true, "collab_close_begin": true, "collab_close_end": true,
		"thread_goal_updated": true, "sub_agent_activity": true,
		// 自動の承認のレビュー（guardian）の応答の使用量（guardian のあるものだけ残る）。上の handle で読む
		"raw_response_completed": true,
	}
	// codexItems の 1 段めは読むもの、残りはわざと読まないもの
	codexItems = map[string]bool{
		"message": true, "function_call": true, "custom_tool_call": true, "local_shell_call": true, "web_search_call": true,
		"tool_search_call": true, "image_generation_call": true, "function_call_output": true, "custom_tool_call_output": true,

		"reasoning": true, "tool_search_output": true,
		"ghost_snapshot": true, "compaction": true, "compaction_summary": true, "other": true,
		// agent_message はエージェントどうしのメッセージ（author・recipient つき）で、あなたのプロンプトでも返事でもない
		"agent_message": true, "additional_tools": true, "configuration_update": true, "context_compaction": true,
	}
)

// codexFormat は、rollout の 1 行の種類を確かめ、知らないものを数える。session_meta の cli_version は版として覚える。
func codexFormat(fm *core.Format, e core.Obj) {
	typ := core.Str(e["type"])
	if !codexKinds[typ] {
		fm.Kind(typ)
		return
	}
	switch typ {
	case "session_meta":
		fm.SawVersion(core.Str(core.Map(e["payload"])["cli_version"]))
	case "event_msg":
		if pt := core.Str(core.Map(e["payload"])["type"]); !codexEvents[pt] {
			fm.Kind("event_msg:" + pt)
		}
	case "response_item":
		if pt := core.Str(core.Map(e["payload"])["type"]); !codexItems[pt] {
			fm.Kind("response_item:" + pt)
		}
	}
}

// codexMsg は人の発言の候補（user_message・UserMessage、古い版は response_item の user）と、/review を始めた印。
// beat は、予定（heartbeat）が入れた文か。
type codexMsg struct {
	t      *float64
	text   string
	beat   bool
	review bool // /review を始めた（text は「/review 対象」。スラッシュコマンドとして数える）
}

// codexParentOnly は、/review のあいだに来ても親のものとわかる行か（レビューの終わりの印になる）。
// process_review_events（tasks/review.rs）は、サブエージェントの task_complete・turn_aborted と、
// AgentMessage の item_completed を写さない。token_count は codex_delegate.rs の forward_events が写さない。
// turn_context・compacted・token_usage_record は出来事（event_msg）ではないので写らない。
// レビューは親のターンを動かさないので、親の turn_context は、終わりの印のないまま止まったあとの新しいターン。
func codexParentOnly(e core.Obj, id string) bool {
	switch core.Str(e["type"]) {
	case "turn_context", "compacted", "token_usage_record":
		return true
	case "event_msg":
	default:
		return false
	}
	p := core.Map(e["payload"])
	switch core.Str(p["type"]) {
	case "token_count", "task_complete", "turn_complete", "turn_aborted", "exited_review_mode":
		return true
	case "thread_settings_applied":
		return codexOwnSettings(e, id)
	case "item_completed":
		item := core.Map(p["item"])
		switch core.Str(item["type"]) {
		case "AgentMessage", "ExitedReviewMode":
			return true
		case "UserMessage":
			return id != "" && core.Str(p["thread_id"]) == id
		}
	}
	return false
}

// codexReviewerInput は、/review のあいだの user_message・UserMessage が、写したサブエージェントのもの（レビューの依頼）か。
// paginated の版は thread_id で決める（サブエージェントのものはサブエージェントのスレッド ID）。
// legacy の版の user_message にはどちらのものかの印がない。サブエージェントは依頼 1 つで動き（run_codex_thread_one_shot）、
// 親には同じ文が 2 行（写した ItemCompleted から親が作るものと、写した user_message）来る。その文は target から決まる
// （prompts の review_request.rs: custom は instructions の前後の空白を除いたもの、ほかは決まった文）。
// それに合う最初の文（*prompt に入れる）と、それと同じ文だけをサブエージェントのものとし、ほかは人の依頼として数える。
func codexReviewerInput(thread, id, text string, target core.Obj, prompt *string) bool {
	if thread != "" {
		return thread != id
	}
	if *prompt != "" {
		return text == *prompt
	}
	ok := false
	if core.Str(target["type"]) == "custom" {
		ok = text != "" && text == strings.TrimSpace(core.Str(target["instructions"]))
	} else {
		for _, pre := range codexReviewPrompts {
			ok = ok || strings.HasPrefix(text, pre)
		}
	}
	if ok {
		*prompt = text
	}
	return ok
}

// codexReviewPrompts は、custom 以外のレビューの依頼の文の始まり（review_request.rs の UNCOMMITTED_PROMPT・
// BASE_BRANCH_PROMPT（_BACKUP も）・COMMIT_PROMPT（_WITH_TITLE も））。
var codexReviewPrompts = []string{
	"Review the current code changes (staged, unstaged, and untracked files)",
	"Review the code changes against the base branch '",
	"Review the code changes introduced by commit ",
}

// codexHeartbeatKind は、予定（heartbeat）が入れた文の印（history の heartbeat.rs の HEARTBEAT_CONTENT_KIND）。
const codexHeartbeatKind = "user.heartbeat"

// codexHeartbeat は、response_item の user の message が、予定（heartbeat）が入れた文か。
// Codex（UserInputOrigin::from_message）と同じく、internal_chat_message_metadata_passthrough.content_item_kinds が
// user.heartbeat 1 つだけのものに限る。ターンの turn_trigger では決めない（heartbeat のターンの途中で人が足した文は人のもの）。
func codexHeartbeat(p core.Obj) bool {
	kinds := core.List(core.Get(p, "internal_chat_message_metadata_passthrough", "content_item_kinds"))
	return len(kinds) == 1 && core.Str(kinds[0]) == codexHeartbeatKind
}

// codexInjectedPrefixes は、タグで始まらないのに Codex が user の発言として会話に入れる文の始まり
// （core の contextual_user_message.rs の CONTEXTUAL_USER_FRAGMENT_MATCHERS のうちタグのないもの）。
var codexInjectedPrefixes = []string{
	"Here is a list of plugins that are available but not installed.",            // RecommendedPluginsInstructions（古い rollout の user の発言）
	"Warning: The maximum number of unified exec processes you can keep open is", // LegacyUnifiedExecProcessLimitWarning
	"Warning: Your account was flagged for potentially high-risk cyber activity", // LegacyModelMismatchWarning
}

// codexInjected は、response_item の user の文が、Codex が会話に入れたものか（user_message のない古い版で使う）。
// core の UserInstructions は「# AGENTS.md instructions（ for ディレクトリ）」で始まり </INSTRUCTIONS> で終わる。
// Codex と同じく、その始まりは大文字と小文字を区別しない。<environment_context> などのタグで始まるものは Prompt が分ける。
func codexInjected(text string) bool {
	const agentsMD = "# AGENTS.md instructions"
	t := strings.TrimSpace(text)
	if len(t) >= len(agentsMD) && strings.EqualFold(t[:len(agentsMD)], agentsMD) {
		return true
	}
	for _, p := range codexInjectedPrefixes {
		if strings.HasPrefix(t, p) {
			return true
		}
	}
	// LegacyApplyPatchExecCommandWarning
	return strings.HasPrefix(t, "Warning: apply_patch was requested via ") &&
		strings.HasSuffix(t, "Use the apply_patch tool instead of exec_command.")
}

// codexHuman は、response_item の user の文が人の打ったものに見えるか（タグで始まるものや Codex が足した文ではない）。
func codexHuman(text string) bool {
	t := strings.TrimSpace(text)
	return t != "" && !strings.HasPrefix(t, "<") && !codexInjected(t)
}

// codexBaseline は、Codex がコンテキストの使用率から除くトークン（システムプロンプトやツールの説明など、いつも入っている分）。
// protocol の BASELINE_TOKENS と同じ値。
const codexBaseline = 12000

// codexMeasures は 1 回の応答の使用量から参考指標を作る。
// コンテキストの使用率は Codex の表示（percent_of_context_window_remaining）と同じく、
// last_token_usage.total_tokens と上限の両方から codexBaseline を引いて割る（0〜100% に収める）。
func codexMeasures(t *float64, u core.Obj, window float64) []core.Measure {
	if u == nil {
		return nil
	}
	ms := []core.Measure{
		{Key: "responses", T: t, V: 1},
		{Key: "reasoning", T: t, V: core.NumOr0(u["reasoning_output_tokens"])},
		{Key: "output", T: t, V: core.NumOr0(u["output_tokens"])},
	}
	if window > codexBaseline {
		used, ok := core.Num(u["total_tokens"])
		if !ok {
			used = core.NumOr0(u["input_tokens"]) + core.NumOr0(u["output_tokens"])
		}
		v := min(1, max(0, (used-codexBaseline)/(window-codexBaseline)))
		ms = append(ms, core.Measure{Key: "context_used", T: t, V: v})
	}
	return ms
}

// codexFull は、コンテキストがあふれたあとに Codex が書く token_count か（set_total_tokens_full → fill_to_context_window）。
// total_token_usage は total_tokens だけが上限と同じ値で、ほかは 0。last_token_usage も total_tokens（上限までの残り）のほかは 0。
func codexFull(info core.Obj) bool {
	window := core.NumOr0(info["model_context_window"])
	total, last := core.Map(info["total_token_usage"]), core.Map(info["last_token_usage"])
	if window <= 0 || total == nil || core.NumOr0(total["total_tokens"]) != window {
		return false
	}
	for _, u := range []core.Obj{total, last} {
		for _, k := range []string{"input_tokens", "cached_input_tokens", "output_tokens", "reasoning_output_tokens"} {
			if core.NumOr0(u[k]) != 0 {
				return false
			}
		}
	}
	return true
}

// codexLimitError は、ターンを止めたエラー（ErrorEvent の codex_error_info）が利用上限か。
// usage_limit_exceeded は使用量の上限（ChatGPT のプランの 429 usage_limit_reached、クォータ切れなど）、
// api_key_spend_limit_exceeded・project_spend_limit_exceeded・organization_spend_limit_exceeded は API の使用額の上限、
// gateway_spend_limit_exceeded は組織のゲートウェイの使用額の上限（0.178 から）
// （protocol.rs の CodexErrorInfo::is_usage_limit が使用量の上限に数えるもの）、
// rate_limit_exceeded は API のレート制限。context_window_exceeded（会話が長すぎる）や
// session_budget_exceeded（Codex 自身の予算）は利用上限ではない。
// CodexErrorInfo は snake_case の文字列（フィールドのある種類は {"名前": {...}} なので、ここでは当たらない）。
// usage_limit_exceeded には、プランに Codex が入っていない（UsageNotIncluded）ものもまじる。上限に当たったのではないので、
// その決まった文（message）のものは数えない。
func codexLimitError(e core.Obj) bool {
	switch core.Str(e["codex_error_info"]) {
	case "usage_limit_exceeded":
		return !strings.Contains(core.Str(e["message"]), codexUsageNotIncluded)
	case "rate_limit_exceeded", "api_key_spend_limit_exceeded", "project_spend_limit_exceeded", "organization_spend_limit_exceeded", "gateway_spend_limit_exceeded":
		return true
	}
	return false
}

// codexUsageNotIncluded は、UsageNotIncluded のエラーの文（protocol の error.rs）。
// 前に「Error running remote compact task: 」などが付くことがあるので、含むかで見る。
const codexUsageNotIncluded = "To use Codex with your ChatGPT plan, upgrade to Plus"

// codexRateLimits は token_count.rate_limits の primary と secondary の使用率（%）を、枠の長さごとの指標にする。
// limit_id が codex（古い版は無し）のものだけを使う。ほかの id はモデルごとの別の枠。
func codexRateLimits(s *core.Builder, t *float64, rl core.Obj) {
	if id := core.Str(rl["limit_id"]); id != "" && !strings.EqualFold(id, "codex") {
		return
	}
	for _, slot := range []string{"primary", "secondary"} {
		w := core.Map(rl[slot])
		if v, ok := core.Num(w["used_percent"]); ok {
			s.Measure(codexWindowKey(w["window_minutes"], slot == "secondary"), t, v)
		}
	}
}

// codexResetAt は、上限に当たったスナップショット（token_count.rate_limits）から解除の時刻（UNIX 秒）を取る。
// 使用率が 100% 以上の枠（primary・secondary。100 を超えることもある）の resets_at で、どちらも当たっていれば遅いほう
// （両方が戻るまで使えない）。当たった枠がない（クレジットの使い切りなど）か、resets_at がなければ 0。
// limit_id が codex 以外（モデルごとの別の枠）のものも、当たったのはその枠なので同じに読む。
// 当たった枠がなく、ワークスペースの使用量の上限（rate_limit_reached_type が workspace_owner_usage_limit_reached・
// workspace_member_usage_limit_reached。管理者が決めた一人あたりの上限）に当たったときは、individual_limit の resets_at を使う
// （protocol.rs の SpendControlLimitSnapshot）。クレジットの使い切り（*_credits_depleted）には解除の時刻がない。
func codexResetAt(rl core.Obj) float64 {
	at := 0.0
	for _, slot := range []string{"primary", "secondary"} {
		w := core.Map(rl[slot])
		if p, ok := core.Num(w["used_percent"]); !ok || p < 100 {
			continue
		}
		if r, ok := core.Num(w["resets_at"]); ok && r > at {
			at = r
		}
	}
	if at == 0 {
		switch core.Str(rl["rate_limit_reached_type"]) {
		case "workspace_owner_usage_limit_reached", "workspace_member_usage_limit_reached":
			if r, ok := core.Num(core.Get(rl, "individual_limit", "resets_at")); ok && r > 0 {
				at = r
			}
		}
	}
	return at
}

// codexWindows は枠の長さ（分）と指標の名前。Codex の画面（get_limits_duration）と同じく、前後 5% までを同じ長さとみなす。
var codexWindows = []struct {
	minutes float64
	key     string
}{
	{5 * 60, "rate_limit_5h"},
	{24 * 60, "rate_limit_daily"},
	{7 * 24 * 60, "rate_limit_weekly"},
	{30 * 24 * 60, "rate_limit_monthly"},
	{365 * 24 * 60, "rate_limit_annual"},
}

// codexWindowKey は枠の指標の名前。window_minutes がないか、どの長さにも近くなければ primary / secondary の名前にする。
func codexWindowKey(minutes any, secondary bool) string {
	if m, ok := core.Num(minutes); ok {
		for _, w := range codexWindows {
			if m >= w.minutes*0.95 && m <= w.minutes*1.05 {
				return w.key
			}
		}
	}
	if secondary {
		return "rate_limit_secondary"
	}
	return "rate_limit"
}

func firstPrompt(b *core.Builder) string {
	if len(b.Prompts) == 0 {
		return ""
	}
	return core.Runes(strings.SplitN(b.Prompts[0].Text, "\n", 2)[0], 120)
}

// codexPatchMarkers は apply_patch のパッチで、変えるファイルの名前が続く行の頭（apply-patch の parser.rs）。
var codexPatchMarkers = []string{"*** Add File: ", "*** Delete File: ", "*** Update File: ", "*** Move to: "}

// codexEdited は、apply_patch で変えたファイルを編集したファイルに足す。Codex はファイルを apply_patch で変え、
// その引数はパッチの文なので（file_path の形ではない）、Builder.Tool では数えられない。
// apply_patch は自由形式のツール（custom_tool_call の input）、関数（arguments の input）、
// シェルから（["apply_patch", パッチ] や bash -lc "apply_patch <<'EOF' …"）の形で呼ばれる。
func codexEdited(s *core.Builder, name string, args any) {
	text := codexPatchText(name, args)
	files := codexPatchFiles(text)
	if len(files) == 0 {
		return
	}
	lines := core.PatchLines(text) // ファイルごとの追加・削除の行（移したファイルは、移した先の名前で）
	for _, f := range files {
		if n, ok := lines[f]; ok {
			s.EditedLines(f, n[0], n[1])
		} else {
			s.Edited(f)
		}
	}
}

// codexPatchText は、ツール呼び出しの引数から apply_patch のパッチの文を取り出す（なければ空）。
func codexPatchText(name string, args any) string {
	if text, ok := args.(string); ok { // custom_tool_call
		if name == "apply_patch" {
			return text
		}
		return ""
	}
	m := core.Map(args)
	if name == "apply_patch" {
		return core.Str(m["input"])
	}
	var argv []string // シェルのコマンド（shell の command は配列、exec_command の cmd は文）
	for _, a := range core.List(m["command"]) {
		argv = append(argv, core.Str(a))
	}
	if cmd := core.Str(m["cmd"]); cmd != "" {
		argv = []string{cmd}
	}
	if len(argv) == 2 && (argv[0] == "apply_patch" || argv[0] == "applypatch") {
		return argv[1]
	}
	if len(argv) > 0 {
		script := argv[len(argv)-1]
		if strings.Contains(script, "apply_patch") || strings.Contains(script, "applypatch") {
			return script
		}
	}
	return ""
}

// codexPatchFiles は、パッチの文から変えるファイルの名前を取り出す（Begin Patch のないものは空）。
func codexPatchFiles(patch string) []string {
	if !strings.Contains(patch, "*** Begin Patch") {
		return nil
	}
	var files []string
	update := false // 今のファイルが Update File のもの（その中の「 」で始まる行は中身。core.PatchHeader）
	for _, l := range strings.Split(patch, "\n") {
		l = strings.TrimSuffix(l, "\r")
		if !core.PatchHeader(l, update) {
			continue
		}
		line := strings.TrimSpace(l)
		for _, mk := range codexPatchMarkers {
			if f, ok := strings.CutPrefix(line, mk); ok {
				if f = strings.TrimSpace(f); f != "" {
					files = append(files, f)
				}
				if mk != "*** Move to: " {
					update = mk == "*** Update File: "
				}
			}
		}
	}
	return files
}

// codexCallOutput は、ツールの結果（function_call_output・custom_tool_call_output の output）の文と、
// 失敗でなかったかを返す。output は文か、内容の並び（{type, text}）か、{content, success}。
// 古い版のシェルは {"output": …, "metadata": {"exit_code": N}} の JSON を文にして書く。失敗の見分けは core.ResultFailed。
func codexCallOutput(output any) (string, bool) {
	var text string
	switch o := output.(type) {
	case string:
		text = o
	case []any:
		var parts []string
		for _, b := range o {
			if t := core.Str(core.Map(b)["text"]); t != "" {
				parts = append(parts, t)
			}
		}
		text = strings.Join(parts, "\n")
	default:
		m := core.Map(output)
		text = core.Str(m["content"])
		if core.Falsy(m["success"]) {
			return text, false
		}
	}
	return text, !core.ResultFailed(text) && !codexDeclined(text)
}

// codexDeclinedRe は、Codex が実行しなかった（断られた・止められた）ツールの呼び出しの結果に書く決まった文
// （codex-rs の core/src/tools の events.rs・approvals.rs・context.rs）。終了コードがないので ResultFailed では見分けられない。
//   - 人が断った: 「exec command rejected by user」「patch rejected by user」「rejected by user」
//   - 自動の承認のレビューが断った: 「automatic approval review denied the action」
//   - フックが断った: 「rejected by configuration」
//   - 人が止めた: 「aborted by user after 1.2s」、exec_command は「Wall time: 1.2 seconds\naborted by user」
//   - MCP のツールの呼び出しを実行しなかった（core/src/mcp_tool_call.rs の notify_mcp_tool_call_skip。結果には success がない）:
//     「user rejected MCP tool call」「user cancelled MCP tool call」「MCP tool call cancelled before approval」
//     「MCP tool call cancelled: interactive approval is unavailable in exec mode」「MCP tool call blocked by app configuration」
//     「MCP tool call requires approval, but approval policy is never」。これらは結果の文の全体
//
// 断った理由を人が書いたもの（自由な文）は見分けられないので数える。決まった文だけを、結果の文の先頭で見る。
var codexDeclinedRe = regexp.MustCompile(`^(?:(?:(?:exec command |patch )?rejected by user|rejected by configuration|automatic approval review denied the action)\b|aborted by user after \d+\.\ds\b|Wall time: \d+\.\d seconds\naborted by user$|(?:user rejected MCP tool call|user cancelled MCP tool call|MCP tool call cancelled before approval|MCP tool call cancelled: interactive approval is unavailable in exec mode|MCP tool call blocked by app configuration|MCP tool call requires approval, but approval policy is never)$)`)

// codexDeclined は、ツールの結果の文が、Codex が呼び出しを実行しなかったことを示すか。
// Codex だけで見る（ほかのエージェントでは、ツールの出力がたまたまこの文で始まることがあり得るので core.ResultFailed には入れない）。
func codexDeclined(text string) bool {
	return codexDeclinedRe.MatchString(strings.TrimSpace(text))
}
