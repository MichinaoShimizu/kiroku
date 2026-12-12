package core

import (
	"math"
	"os"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

// 言い直し・差し戻しっぽい依頼（こじれたセッションの目印）の言い回し。依頼の冒頭（humanHead）だけを見る。
// 「違う色にして」「undo ボタンを足して」のような、言葉が同じだけのふつうの依頼は拾わない。
var (
	correctionStart = regexp.MustCompile(`(?im)^\s*(?:(?:違う|ちがう|違います|違いました)(?:[、。,.!！?？\s]|よ|って|ね|$)|(?:いや|いいえ)[、。,\s]|(?:no|nope)(?:[,.!]|\s*$)|nope\b|(?:wrong|incorrect|not quite)\b)`)
	correctionAny   = regexp.MustCompile(`(?i)それは違|そうじゃな|そうではな|じゃなくて|ではなくて|やり直して|やりなおして|元に戻|戻して|取り消して|まだ直って|直ってな|直っていな|\b(?:(?:that|this|it)(?:'s| is) (?:not (?:what|right|it)\b|wrong\b|incorrect\b)|not what i (?:asked|wanted|meant)|(?:revert|undo|roll ?back) (?:it|that|this|these|those|your|the (?:last|previous|latest)|what you|everything|all)\b|start over|you broke|(?:still|is still|it's still) (?:not working|broken|failing|fails|wrong|not fixed)|(?:doesn't|does not|didn't|did not|isn't|is not|still doesn't|still does not) work(?:ing)?\b)|(?:^|[.!,;]\s*)try again\b`)
)

// humanHead は依頼の冒頭の、人が書いた部分（コードブロック・引用・字下げしたログより前の 3 行まで）。
// 貼り付けたエラーやログの中の言葉を、言い直しと取り違えないため。
func humanHead(text string) string {
	var lines []string
	for _, l := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "```") {
			break
		}
		if strings.TrimSpace(l) == "" || strings.HasPrefix(l, ">") || strings.HasPrefix(l, " ") || strings.HasPrefix(l, "\t") {
			continue
		}
		if lines = append(lines, l); len(lines) == 3 {
			break
		}
	}
	return Runes(strings.Join(lines, "\n"), 200)
}

// IsCorrection は、依頼が言い直し・差し戻しっぽいか。会話の最初の依頼（first）は、まだ直すものがないので拾わない。
func IsCorrection(text string, first bool) bool {
	if first {
		return false
	}
	h := humanHead(text)
	return correctionStart.MatchString(h) || (mayCorrect(h) && correctionAny.MatchString(h))
}

// correctionHints は、correctionAny のどの言い回しにも必ず入っている語句（小文字）。correctionAny は大きく、
// 依頼ごとに試すと履歴の読み込みの半分ほどを使っていたので、どれも入っていない依頼では試さない。
// correctionAny を変えたらここも見直す（TestCorrectionHints と FuzzCorrectionHints が確かめる）。
var correctionHints = []string{
	"それは違", "そうじゃな", "そうではな", "じゃなくて", "ではなくて", "やり直して", "やりなおして", "元に戻", "戻して", "取り消して", "直って",
	"s not ", "s wrong", "s incorrect", // (that|this|it)('s| is) ...
	"not what i ", "revert ", "undo ", "roll back ", "rollback ", "start over", "you broke", "still ",
	"n't work", "not work", "try again",
}

// mayCorrect は、h が correctionAny に合うかもしれないか（false なら合わない）。
// (?i) は ASCII の文字では k を K（U+212A）に、s を ſ（U+017F）にも合わせる。K は ToLower で k になるので、ſ だけを s にしてから比べる。
func mayCorrect(h string) bool {
	l := strings.ToLower(strings.ReplaceAll(h, "ſ", "s"))
	for _, w := range correctionHints {
		if strings.Contains(l, w) {
			return true
		}
	}
	return false
}

var editTools = map[string]bool{
	"Edit": true, "Write": true, "MultiEdit": true, "NotebookEdit": true, // Claude Code
	"fsWrite": true, "fsAppend": true, "strReplace": true, "fs_write": true, "write": true, "editCode": true, // Kiro
}

// Prompt は人が出した依頼。Text は先頭 PromptRunes 文字まで（HTML に入れるので）。
type Prompt struct {
	T     *float64 `json:"t"`
	Text  string   `json:"text"`
	Len   int      `json:"len,omitempty"`   // Text を切ったとき、元の文字数
	Work  float64  `json:"work,omitempty"`  // 依頼から、次の依頼までに AI が最後に動いた時刻までの秒数（推定）
	Wait  float64  `json:"wait,omitempty"`  // AI が最後に動いてから、次の依頼までの秒数（待たせ）
	Kind  string   `json:"kind,omitempty"`  // "" は書いたもの、command はスラッシュコマンド、shell は ! で打ったコマンド（kind.go）
	Reply *Reply   `json:"reply,omitempty"` // この依頼に対してエージェントが最後に返した文（なければ nil）
	full  string   // 切る前の依頼文（kiroku serve で全文を見せるため。HTML・JSON には入れない）
}

// PromptRunes は、HTML に入れる依頼文の長さ（文字数）。
const PromptRunes = 400

// clipSlack は、切らずにそのまま入れる超過分（文字数）。隠れるのが数文字だけなら、「続きを読む」より全文を見せる。
const clipSlack = 20

// clipText は s を先頭 n 文字に切り、切ったときは元の文字数を返す（切らなければ 0）。
// 隠れるのが clipSlack 文字以下なら切らない。
func clipText(s string, n int) (string, int) {
	if c := utf8.RuneCountInString(s); c > n+clipSlack {
		return Runes(s, n), c
	}
	return s, 0
}

// fullRunes は、kiroku serve が全文として覚えておく長さの上限（貼り付けた長いログでメモリを使い切らないように）。
const fullRunes = 100000

// Full は切る前の依頼文。切っていなければ Text と同じ。
func (p Prompt) Full() string {
	if p.full != "" {
		return p.full
	}
	return p.Text
}

// Reply は、1 つの依頼に対してエージェントが人に返した文（ツール呼び出しや思考ではなく、会話に出た文）のうち、
// 最後のもの。Text は先頭 ReplyRunes 文字まで（HTML に入れるので）。
type Reply struct {
	T    *float64 `json:"t"`
	Text string   `json:"text"`
	Len  int      `json:"len,omitempty"` // Text を切ったとき、元の文字数
	full string   // 切る前の応答（kiroku serve で全文を見せるため。HTML・JSON には入れない）
}

// ReplyRunes は、HTML に入れる応答の長さ（文字数）。依頼（PromptRunes）より短いのは、
// 応答のほうが長くなりがちで、HTML は 1 ファイルに全部入るため。
const ReplyRunes = 160

// Full は切る前の応答。切っていなければ Text と同じ。
func (r Reply) Full() string {
	if r.full != "" {
		return r.full
	}
	return r.Text
}

// pendingReply は、まだどの依頼のものか決めていない応答（Finish で時刻から割り当てる）。
// text は切る前の文（fullRunes まで）。turn は読んだときのターンの番号で、同じターンの応答は後のもので置き換える。
type pendingReply struct {
	t    *float64
	turn int
	key  string
	text string
}

// Subagent はサブエージェント（子のエージェント）の 1 回の実行。
type Subagent struct {
	Type   string     `json:"type"`
	Desc   string     `json:"desc"`
	BG     bool       `json:"bg"`
	Start  *float64   `json:"start"`
	End    *float64   `json:"end"`
	Model  *string    `json:"model"`
	Tools  float64    `json:"tools"`
	Usage  UsageTotal `json:"usage"`
	Events []Event    `json:"-"`
}

// Credit は Kiro などのクレジット。
type Credit struct {
	T *float64
	V float64
	M string // そのクレジットを使ったモデル（わかるときだけ。サマリーのモデル別に使う）
}

// Builder は 1 つのセッションを読みながら組み立てる。アダプターはこれだけを触る。
type Builder struct {
	Source, ID string
	Key        string // 同じ会話が 2 つの場所に残るとき、先に読んだほうだけを使うための鍵
	// Claim と Yield は、片方の場所だけを使う組（Kiro IDE の v1.0 と v1.0 より前の写し）。
	// Yield の会話は、同じ鍵を Claim した会話がセッションになっていれば数えない。Claim の会話どうしは落とし合わない
	Claim, Yield                   string
	Project, Branch, Title, Resume string
	TitleByKiroku                  bool // Title は kiroku が決めた英語の文（Crew の中身を残さない会話など）。画面がその言語にする（Session.Synthetic）
	Prompts                        []Prompt
	Notes                          []Note // エージェントや仕組みが会話に入れたもの（kind.go）
	Times                          []float64
	AgentTimes                     []float64
	Interrupts                     int
	InterruptTS                    []float64 // 中断した時刻
	Limits                         []float64 // 利用上限（使用量の上限・レート制限）に当たった時刻
	LimitResets                    []string  // Limits と同じ並びで、エラー文にあった解除の時刻の文（"3:45pm" など。なければ空）
	LimitResetAt                   []float64 // Limits と同じ並びで、履歴に UNIX 秒で残っていた解除の時刻（Codex の rate_limits の resets_at、Kiro Crew の meta.reset_at。なければ 0）
	CreditLimits                   []float64 // Limits のうち、前払いのクレジットが尽きたもの（"Credit balance is too low"）の時刻。解除を待っても続かない
	Compactions                    []float64 // 会話を要約して文脈を空けた（コンパクション）時刻
	CompactKinds                   []string  // Compactions と同じ並びで、自動か手動か（"auto"・"manual"。わからなければ空）
	CtxWindow                      float64   // 文脈がいちばん大きかった応答のモデルのコンテキストウィンドウ（わからなければ 0。PeakContextWindow）
	FixTS                          []float64
	Usage                          *Usage
	Subagents                      []Subagent
	Credits                        []Credit
	Measures                       []Measure      // そのエージェントだけが記録している数字（native.go）
	Outputs                        []Output       // アウトプット（output.go）。成功したツール呼び出しだけを入れる
	Reported                       []ReportedCost // エージェント自身が記録した使用料（reported.go）
	File                           string         // 履歴のファイル（画面から開けるように）
	PrivateFiles                   []string       // 中身を出さない会話（HideText）の履歴のファイル。画面には出さず、AI 分析に読ませない（Session.PrivateFiles）
	Format                         *Format        // 読んだファイルの形の手がかり（知らない種類・読めない行・版）。Source の読む単位ごとに 1 つの Builder だけに付ける
	replies                        []pendingReply // 応答（Reply で入れ、Finish で依頼に割り当てる）
	turn                           int            // 人の発言を読んだ回数（1 ターンの最後の応答だけを残すための区切り）
	toolOrder                      []string
	tools                          map[string]int
	files                          map[string]bool
	fileEdits                      map[string]*FileEdit // 編集したファイルごとの、編集の回数と変えた行の目安（edit.go）
	modelOrder                     []string
	models                         map[string]int
}

// IsAIRunDir reports whether dir is the temporary folder kiroku 1.x–3.x ran "Analyze with AI" in (removed in 4.0)
// (os.MkdirTemp("", "kiroku-ai-"): the prefix and random digits, directly in a temporary folder), or
// Claude Code's folder name for it when a session has no working folder ("-tmp-kiroku-ai-123"). An agent
// that keeps history of that run records it there, and that history stays after the update; kiroku leaves it out so the run doesn't show up as a
// session or feed later prompts. A project of yours with that name elsewhere is kept.
func IsAIRunDir(dir string) bool {
	if dir == "" {
		return false
	}
	norm := strings.ReplaceAll(dir, `\`, "/")
	parent, base := "", norm
	if i := strings.LastIndex(norm, "/"); i >= 0 {
		parent, base = norm[:i], norm[i+1:]
	}
	if d, ok := strings.CutPrefix(base, "kiroku-ai-"); ok && allDigits(d) {
		return isTempDir(parent)
	}
	// Claude Code's encoded folder name: "/" and "." become "-"
	if i := strings.LastIndex(base, "-kiroku-ai-"); i > 0 && strings.HasPrefix(base, "-") && allDigits(base[i+len("-kiroku-ai-"):]) {
		enc := strings.ToLower(base[:i]) + "-"
		for _, t := range []string{"-tmp-", "-t-", "-temp-"} {
			if strings.HasSuffix(enc, t) {
				return true
			}
		}
	}
	return false
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// isTempDir: this computer's temporary folder, or one that looks like a temporary folder on the computer the
// history was recorded on (/tmp, macOS's …/T, Windows's …/Temp).
func isTempDir(parent string) bool {
	if parent == "" {
		return false
	}
	clean := func(p string) string { return strings.TrimRight(strings.ReplaceAll(p, `\`, "/"), "/") }
	if strings.EqualFold(clean(parent), clean(os.TempDir())) {
		return true
	}
	last := parent[strings.LastIndex(parent, "/")+1:]
	return parent == "/tmp" || parent == "/private/tmp" || last == "T" || strings.EqualFold(last, "Temp") || strings.EqualFold(last, "tmp")
}

func NewBuilder(source, id string) *Builder {
	return &Builder{Source: source, ID: id, Usage: NewUsage(), tools: map[string]int{}, files: map[string]bool{}, fileEdits: map[string]*FileEdit{}, models: map[string]int{}}
}

func (s *Builder) Tick(ts *float64) {
	if ts != nil {
		s.Times = append(s.Times, *ts)
	}
}

// Agent は AI が動いていた時刻（待たせ時間の計算用）。
func (s *Builder) Agent(ts *float64) {
	s.Tick(ts)
	if ts != nil {
		s.AgentTimes = append(s.AgentTimes, *ts)
	}
}

func (s *Builder) Prompt(ts *float64, text string) {
	if text != "" && strings.HasPrefix(strings.TrimLeft(text, " \t\r\n"), "[Request interrupted") {
		s.Interrupt(ts)
	}
	pt, notes := splitUser(text)
	for _, n := range notes {
		s.Inject(ts, n.kind, n.text)
	}
	if pt != nil {
		first := len(s.Prompts) == 0
		s.addPrompt(ts, pt.kind, pt.text)
		if pt.kind == "" && IsCorrection(text, first) && ts != nil {
			s.FixTS = append(s.FixTS, *ts)
		}
	}
}

// PromptRaw は、人が打った文をそのままプロンプトとして残す（splitUser を通さない）。
// 打った文だけを残すエージェント（Kiro CLI の SQLite）が使う。先頭のタグ（<template> など）や「Caveat:」でも
// Claude Code の仕組みの文とみなさない。空白だけの文は Prompt と同じく数えない。
func (s *Builder) PromptRaw(ts *float64, text string) {
	t := strings.TrimSpace(text)
	if t == "" {
		return
	}
	first := len(s.Prompts) == 0
	s.addPrompt(ts, "", t)
	if IsCorrection(text, first) && ts != nil {
		s.FixTS = append(s.FixTS, *ts)
	}
}

// Command は、スラッシュコマンドを人が打ったプロンプト（KindCommand）として残す。
// コマンドをタグ（<command-name>）の形で残さないエージェント（Codex の /review）が使う。text は「/名前 引数」。
func (s *Builder) Command(ts *float64, text string) {
	if text = strings.TrimSpace(text); text != "" {
		s.addPrompt(ts, KindCommand, text)
	}
}

func (s *Builder) addPrompt(ts *float64, kind, t string) {
	s.turn++
	p := Prompt{T: ts, Kind: kind}
	if p.Text, p.Len = clipText(t, PromptRunes); p.Len > 0 {
		p.full = Runes(t, fullRunes)
	}
	s.Prompts = append(s.Prompts, p)
}

// Interrupt は、人が AI を途中で止めたことを記録する（プロンプトには数えない）。
// 中断の文を Prompt に渡さないアダプター（Kiro CLI の SQLite の CancelledToolUses など）が直接呼ぶ。
func (s *Builder) Interrupt(ts *float64) {
	s.Interrupts++
	if ts != nil {
		s.FixTS = append(s.FixTS, *ts)
		s.InterruptTS = append(s.InterruptTS, *ts)
	}
}

// Turn は、人の発言をここで読んだという合図。依頼を Prompt であとからまとめて足すアダプター（Codex）が、
// 応答を 1 ターンにつき 1 つに絞れるように呼ぶ。Prompt を呼ぶアダプターは呼ばなくてよい。
func (s *Builder) Turn() { s.turn++ }

// Reply は、エージェントが人に返した文を残す（ツール呼び出しや思考ではなく、会話に出た文）。
// 1 つの依頼につき最後の文だけを見せるので、同じターンの文は後から来たもので置き換える。
// key は 1 つの応答を何行かに分けて書き出すエージェント（Claude Code のメッセージ ID）のためのもので、
// 同じ key が続いたときはつなぐ。key が空なら置き換える。
func (s *Builder) Reply(ts *float64, key, text string) {
	if ts == nil || *ts == 0 {
		return
	}
	if text = strings.TrimSpace(text); text == "" {
		return
	}
	if n := len(s.replies); n > 0 && s.replies[n-1].turn == s.turn {
		if key != "" && s.replies[n-1].key == key {
			s.replies[n-1].text = Runes(s.replies[n-1].text+"\n"+text, fullRunes)
			return
		}
		s.replies[n-1] = pendingReply{t: ts, turn: s.turn, key: key, text: Runes(text, fullRunes)}
		return
	}
	s.replies = append(s.replies, pendingReply{t: ts, turn: s.turn, key: key, text: Runes(text, fullRunes)})
}

// withReplies は、依頼ごとに最後の応答を割り当てる（その依頼より後、次の依頼より前のもの）。
// 読んだ順ではなく時刻で決めるので、依頼をあとからまとめて足すアダプター（Codex）でも合う。
// 最初の依頼より前の応答（続きのセッションの頭など）は、どの依頼のものかわからないので捨てる。
func (s *Builder) withReplies(ps []Prompt) []Prompt {
	if len(s.replies) == 0 || len(ps) == 0 {
		return ps
	}
	type slot struct {
		t float64
		i int
	}
	var slots []slot
	for i := range ps {
		if ps[i].T != nil && *ps[i].T != 0 {
			slots = append(slots, slot{*ps[i].T, i})
		}
	}
	if len(slots) == 0 {
		return ps
	}
	sort.SliceStable(slots, func(i, j int) bool { return slots[i].t < slots[j].t })
	rs := append([]pendingReply(nil), s.replies...)
	sort.SliceStable(rs, func(i, j int) bool { return *rs[i].t < *rs[j].t })
	out := make([]Prompt, len(ps))
	copy(out, ps)
	for _, r := range rs {
		j := sort.Search(len(slots), func(k int) bool { return slots[k].t > *r.t }) - 1
		if j < 0 {
			continue
		}
		rep := Reply{T: r.t}
		if rep.Text, rep.Len = clipText(r.text, ReplyRunes); rep.Len > 0 {
			rep.full = r.text
		}
		out[slots[j].i].Reply = &rep // 時刻の順に見るので、同じ依頼では後の応答が残る
	}
	return out
}

// Limit は利用上限のエラーを記録する。同じ上限で続けて出たもの（1 分以内）は 1 回と数える。
// reset はエラー文にあった解除の時刻の文（LimitReset。なければ空）。
func (s *Builder) Limit(ts *float64, reset string) { s.limit(ts, reset, 0, false) }

// LimitError は、利用上限のエラー文 text を記録する（Limit と同じ。解除の時刻の文は text から読む）。
// 前払いのクレジットが尽きたもの（IsCreditLimit）は、その時刻を CreditLimits にも残す（画面が、解除を待つ上限と分けて言えるように）。
// クレジットのものとほかの上限は、1 分以内に続いても別の 1 回にする（まとめると、ほかの上限までクレジットのものと出る）。
func (s *Builder) LimitError(ts *float64, text string) {
	credit := IsCreditLimit(text)
	if credit {
		s.limit(ts, "", 0, true) // 待っても解除されないので、解除の時刻の文は持たない
		return
	}
	s.limit(ts, LimitReset(text), 0, false)
}

// LimitUntil は、解除の時刻が UNIX 秒でわかっている利用上限（Codex の rate_limits の resets_at）を記録する。
// 時刻は履歴の値なので、当たった時刻より前のものや、1 年より先のものは使わない（0 にする）。
func (s *Builder) LimitUntil(ts *float64, at float64) {
	if ts == nil || at <= *ts || at > *ts+366*24*3600 {
		at = 0
	}
	s.limit(ts, "", at, false)
}

// limit は利用上限に当たったことを記録する。credit は前払いのクレジットが尽きたもの（CreditLimits にも時刻を残す）。
// 同じ種類の上限が 1 分以内に続いたら 1 回にまとめる。
func (s *Builder) limit(ts *float64, reset string, at float64, credit bool) {
	if ts == nil {
		return
	}
	if n := len(s.Limits); n > 0 && *ts-s.Limits[n-1] < 60 && s.lastCredit() == credit {
		if s.LimitResets[n-1] == "" {
			s.LimitResets[n-1] = reset
		}
		if s.LimitResetAt[n-1] == 0 {
			s.LimitResetAt[n-1] = at
		}
		return
	}
	s.Limits = append(s.Limits, *ts)
	s.LimitResets = append(s.LimitResets, reset)
	s.LimitResetAt = append(s.LimitResetAt, at)
	if credit {
		s.CreditLimits = append(s.CreditLimits, *ts)
	}
}

// lastCredit は、最後に記録した上限が前払いのクレジットが尽きたものか（そのときは CreditLimits の最後に同じ時刻がある）。
func (s *Builder) lastCredit() bool {
	n, m := len(s.CreditLimits), len(s.Limits)
	return n > 0 && m > 0 && s.CreditLimits[n-1] == s.Limits[m-1]
}

// Compact は会話のコンパクション（要約して文脈を空けたこと）を記録する。
// 1 回のコンパクションを何行かで書くエージェント（Claude Code の compact_boundary と要約の行）のために、
// 続けて出たもの（1 分以内）は 1 回と数える。kind は "auto" か "manual"（ほかの値やわからないときは空）。
func (s *Builder) Compact(ts *float64, kind string) {
	if ts == nil || *ts == 0 {
		return
	}
	if kind != "auto" && kind != "manual" {
		kind = ""
	}
	if n := len(s.Compactions); n > 0 && math.Abs(*ts-s.Compactions[n-1]) < 60 {
		if s.CompactKinds[n-1] == "" {
			s.CompactKinds[n-1] = kind
		}
		return
	}
	s.Compactions = append(s.Compactions, *ts)
	s.CompactKinds = append(s.CompactKinds, kind)
}

func (s *Builder) Tool(name string, args any) {
	if name == "" {
		name = "?"
	}
	if _, ok := s.tools[name]; !ok {
		s.toolOrder = append(s.toolOrder, name)
	}
	s.tools[name]++
	m := Map(args)
	fp := Str(m["file_path"])
	if fp == "" {
		fp = Str(m["path"])
	}
	if fp == "" {
		fp = Str(m["targetFile"])
	}
	if fp != "" && editTools[name] {
		s.files[fp] = true
		a, d := EditLines(name, args)
		s.editStat(fp, a, d)
	}
}

// editStat は、ファイル path の編集を 1 回と、変えた行（追加 a・削除 d の目安）を数える。
func (s *Builder) editStat(path string, a, d float64) {
	e := s.fileEdits[path]
	if e == nil {
		e = &FileEdit{}
		s.fileEdits[path] = e
	}
	e.Edits++
	e.Added += a
	e.Removed += d
}

// EditedLines は、Edited と同じく file_path の形で書かれない編集で変えたファイルを、変えた行の目安とともに足す（Codex の apply_patch）。
func (s *Builder) EditedLines(path string, added, removed float64) {
	if path != "" {
		s.files[path] = true
		s.editStat(path, added, removed)
	}
}

// FileEdits は、編集したファイルごとの数（サブエージェントの分を親に足すため）。
func (s *Builder) FileEdits() map[string]FileEdit {
	out := make(map[string]FileEdit, len(s.fileEdits))
	for f, e := range s.fileEdits {
		out[f] = *e
	}
	return out
}

// AddFileEdits は、ほかの Builder（サブエージェント）の編集の数を足す。
func (s *Builder) AddFileEdits(path string, e FileEdit) {
	if path == "" {
		return
	}
	s.files[path] = true
	x := s.fileEdits[path]
	if x == nil {
		x = &FileEdit{}
		s.fileEdits[path] = x
	}
	x.Edits += e.Edits
	x.Added += e.Added
	x.Removed += e.Removed
}

// Edited は、ツールの引数に file_path の形で書かれない編集（Codex の apply_patch など）で変えたファイルを足す。
func (s *Builder) Edited(path string) {
	if path != "" {
		s.files[path] = true
	}
}

// HideText は、会話の中身から読んだものを消す（中身を残してはいけない会話のため。Kiro Crew の incognito・temporary の会話）。
// 依頼は時刻だけを残して文を text にする（依頼の数・作業時間・待ち時間は残る）。応答・仕組みが入れたもの・編集したファイル・
// 言い直しと中断（依頼の文から決めたもの）・利用上限の解除の時刻の文とクレジットが尽きたものかの区別（エラー文から決めたもの）・PR の URL・サブエージェントへの依頼・履歴のファイル
// （kiroku serve が中身をそのまま見せるので）は消す。時刻・ツールの回数・モデル・使用量・クレジット・参考指標は残す。
// タイトルは呼ぶ側が決める。何度呼んでも同じ。
func (s *Builder) HideText(text string) {
	for i, p := range s.Prompts {
		s.Prompts[i] = Prompt{T: p.T, Text: text}
	}
	s.Notes, s.replies = nil, nil
	s.files = map[string]bool{}
	s.fileEdits = map[string]*FileEdit{}
	s.FixTS = nil
	s.Interrupts, s.InterruptTS = 0, nil
	for i := range s.LimitResets {
		s.LimitResets[i] = ""
	}
	s.CreditLimits = nil // クレジットが尽きたものかも、エラー文から決めたもの（上限に当たった回数と時刻は残す）
	for i := range s.Outputs {
		s.Outputs[i].URL, s.Outputs[i].Ref = "", ""
	}
	for i := range s.Subagents {
		s.Subagents[i].Desc = ""
	}
	if s.File != "" {
		s.PrivateFiles = append(s.PrivateFiles, s.File)
	}
	s.File = ""
}

// Hidden は、組み立て終えたセッションから会話の中身から読んだものを消した写し（Builder.HideText と同じものを消し、タイトルを title にする）。
// 別のエージェントの履歴に残る同じ会話（Kiro CLI の SQLite の写しなど）を、あとから隠すため。s は変えない
// （kiroku serve は読み直さないセッションを使い回し、前の画面のデータとして同時に読んでいるので）。変える項目は、どれも新しいスライスにする。
func (s *Session) Hidden(text, title string) *Session {
	c := *s
	c.Prompts = make([]Prompt, len(s.Prompts))
	for i, p := range s.Prompts {
		c.Prompts[i] = Prompt{T: p.T, Text: text, Work: p.Work, Wait: p.Wait}
	}
	if s.File != "" {
		c.PrivateFiles = append(append([]string(nil), s.PrivateFiles...), s.File)
	}
	c.Title, c.Notes, c.File, c.Synthetic = title, nil, "", true
	c.Files, c.NFiles, c.FileEdits, c.EditAdded, c.EditRemoved = []string{}, 0, nil, 0, 0
	c.Fix, c.Corrections = nil, 0
	c.Interrupts, c.InterruptsAt = 0, []float64{}
	c.LimitResets, c.LimitCredit = nil, nil // 解除の時刻の文も、クレジットが尽きたものかも、エラー文から決めたもの
	c.PRs = []string{}
	c.PRAt = make([]PRAt, len(s.PRAt))
	for i, p := range s.PRAt {
		c.PRAt[i] = PRAt{T: p.T}
	}
	c.OEv = make([]Output, len(s.OEv))
	for i, o := range s.OEv {
		o.URL, o.Ref = "", ""
		c.OEv[i] = o
	}
	if s.PRActs != nil {
		c.PRActs = make([]PRAct, len(s.PRActs))
		for i, a := range s.PRActs {
			c.PRActs[i] = PRAct{T: a.T, K: a.K} // どの PR か（リポジトリの名前）は出さない
		}
	}
	c.Subagents = make([]Subagent, len(s.Subagents))
	for i, a := range s.Subagents {
		a.Desc = ""
		c.Subagents[i] = a
	}
	return &c
}

// Measure はそのエージェントだけが記録している数字を 1 つ足す。
func (s *Builder) Measure(key string, t *float64, v float64) {
	s.Measures = append(s.Measures, Measure{Key: key, T: t, V: v})
}

// ToolCounts はツールごとの回数。
func (s *Builder) ToolCounts() map[string]int { return s.tools }

// EditedFiles は編集したファイル（名前の順）。
func (s *Builder) EditedFiles() []string {
	out := make([]string, 0, len(s.files))
	for f := range s.files {
		out = append(out, f)
	}
	sort.Strings(out)
	return out
}

// TopModel はいちばん多く使ったモデル（同じ回数なら先に出てきたもの。なければ空）。
func (s *Builder) TopModel() string {
	top := ""
	for _, m := range s.modelOrder {
		if top == "" || s.models[m] > s.models[top] {
			top = m
		}
	}
	return top
}

// AddEvent は、メッセージ ID で重ねる必要のない使用量（Codex など）をそのまま足す。モデルも数える。
// e.Cost を入れておくと、そのコストを使う（nil なら料金表で見積もる。Usage.Events）。
func (s *Builder) AddEvent(e Event) {
	s.Usage.order = append(s.Usage.order, "_e"+itoa(len(s.Usage.order)))
	ev := e
	s.Usage.byMsg[s.Usage.order[len(s.Usage.order)-1]] = &ev
	s.Model(e.Model)
}

// Model は使ったモデルを 1 回数える。
func (s *Builder) Model(m string) {
	if m == "" || m == "<synthetic>" {
		return
	}
	if _, ok := s.models[m]; !ok {
		s.modelOrder = append(s.modelOrder, m)
	}
	s.models[m]++
}

// Waits は AI が最後に動いてから、人が次の依頼を出すまでの秒数（30 分以内のものだけ）。
func (s *Builder) Waits() [][2]float64 {
	agent := append([]float64(nil), s.AgentTimes...)
	sort.Float64s(agent)
	var ps []float64
	for _, p := range s.Prompts {
		if p.T != nil && *p.T != 0 {
			ps = append(ps, *p.T)
		}
	}
	sort.Float64s(ps)
	out := [][2]float64{}
	var prev *float64
	for i := range ps {
		p := ps[i]
		// prev より後で p より前の、いちばん遅い AI の時刻（agent は並べてあるので二分探索。依頼ごとに全部を見ると、
		// 依頼の多いセッションで依頼の数 × AI の時刻の数かかる）
		j := sort.SearchFloat64s(agent, p) - 1
		last, found := 0.0, j >= 0 && (prev == nil || agent[j] > *prev)
		if found {
			last = agent[j]
		}
		if found && p-last > 0 && p-last <= 1800 {
			out = append(out, [2]float64{p, Round(p-last, 0)})
		}
		prev = &ps[i]
	}
	return out
}

// promptTimes は、依頼ごとに AI が動いていた秒数（Work）と、そのあと人が次の依頼を出すまでの秒数（Wait）を入れる。
// 依頼から次の依頼（最後の依頼なら終わり）までの間で、AI が最後に動いた時刻を区切りにする。時刻のない依頼と、その間に AI が動いていない依頼には入れない。
// サブエージェントが終わった時刻も、AI が動いていた時刻に入れる（親の会話に結果が残らなくても、待たせに数えないように）。
func (s *Builder) promptTimes(ps []Prompt) []Prompt {
	agent := append([]float64(nil), s.AgentTimes...)
	for _, a := range s.Subagents {
		if a.End != nil && *a.End != 0 {
			agent = append(agent, *a.End)
		}
	}
	sort.Float64s(agent)
	out := make([]Prompt, len(ps))
	copy(out, ps)
	// nexts[i] は、i より後で最初に p より遅い依頼の時刻（なければ +Inf）。後ろから、遅いものだけを残した積み上げで求める。
	// 前から 1 つずつ探すと、同じ時刻の依頼が続くセッション（壊れた・わざと作った履歴）で依頼の数の 2 乗かかる
	nexts := make([]float64, len(out))
	var stack []float64
	for i := len(out) - 1; i >= 0; i-- {
		nexts[i] = math.Inf(1)
		if out[i].T == nil || *out[i].T == 0 {
			continue
		}
		p := *out[i].T
		for len(stack) > 0 && stack[len(stack)-1] <= p {
			stack = stack[:len(stack)-1]
		}
		if len(stack) > 0 {
			nexts[i] = stack[len(stack)-1]
		}
		stack = append(stack, p)
	}
	for i := range out {
		if out[i].T == nil || *out[i].T == 0 {
			continue
		}
		p, next := *out[i].T, nexts[i]
		// p より後で next より前の、いちばん遅い AI の時刻
		j := sort.Search(len(agent), func(k int) bool { return agent[k] >= next }) - 1
		if j < 0 || agent[j] <= p {
			continue
		}
		out[i].Work = Round(agent[j]-p, 0)
		if !math.IsInf(next, 1) {
			out[i].Wait = Round(next-agent[j], 0)
		}
	}
	return out
}

func (s *Builder) Corrections() int {
	n := 0
	for i, p := range s.Prompts {
		if IsCorrection(p.Text, i == 0) {
			n++
		}
	}
	return n
}

// Session は画面と JSON に出すセッション。
type Session struct {
	ID          string  `json:"id"`
	Source      string  `json:"source"`
	Project     string  `json:"project"`
	ProjectPath string  `json:"projectPath"`
	Branch      *string `json:"branch"`
	Title       string  `json:"title"`
	// Synthetic は、Title が履歴から読んだものではなく kiroku が決めた英語の文で、依頼の "(private)" も kiroku が入れたもの。
	// 画面はこのときだけ、それらを画面の言語にする（履歴に同じ文があっても訳さない）
	Synthetic    bool         `json:"synthetic,omitempty"`
	Start        float64      `json:"start"`
	End          float64      `json:"end"`
	Events       int          `json:"events"`
	Segs         [][3]float64 `json:"segs"`
	Prompts      []Prompt     `json:"prompts"`
	Notes        []Note       `json:"notes,omitempty"` // エージェントや仕組みが会話に入れたもの（プロンプトには数えない）
	NPrompts     int          `json:"nPrompts"`
	Tools        [][2]any     `json:"tools"`
	Files        []string     `json:"files"`
	FileEdits    [][3]float64 `json:"fileEdits,omitempty"` // files と同じ並びで [編集の回数, 追加した行, 削除した行]（行は編集の前後を比べた目安。数えられない編集は 0）
	NFiles       int          `json:"nFiles"`
	EditAdded    float64      `json:"editAdded,omitempty"`   // 編集したすべてのファイル（files に載らない分も）の、追加した行の目安
	EditRemoved  float64      `json:"editRemoved,omitempty"` // 同じく削除した行
	Resume       *string      `json:"resume"`
	Waits        [][2]float64 `json:"waits"`
	Interrupts   int          `json:"interrupts"`
	InterruptsAt []float64    `json:"interruptsAt"`           // 中断した時刻
	Limits       []float64    `json:"limits"`                 // 利用上限に当たった時刻
	LimitResetAt []float64    `json:"limitResetAt,omitempty"` // limits と同じ並びで、解除の時刻（UNIX 秒。履歴に時刻で残っていたものだけ。なければ 0、どれもなければ出さない）
	LimitResets  []string     `json:"limitResets,omitempty"`  // limits と同じ並びで、解除の時刻の文（"3:45pm" など。日付や時間帯のないこともある。なければ空）
	LimitCredit  []float64    `json:"limitCredit,omitempty"`  // limits のうち、前払いのクレジットが尽きたもの（"Credit balance is too low"）の時刻。なければ出さない
	Compactions  []float64    `json:"compactions,omitempty"`  // 会話を要約して文脈を空けた（コンパクション）時刻
	CompactKinds []string     `json:"compactKinds,omitempty"` // compactions と同じ並びで "auto"・"manual"（わからなければ空。どれもわからなければ出さない）
	Ctx          []float64    `json:"ctx"`                    // 1 回の応答で読んだ入力（文脈）の大きさ [前半, 後半, 最大]（context.go）
	CtxWindow    float64      `json:"ctxWindow,omitempty"`    // ctx の最大の応答のモデルのコンテキストウィンドウ（わからなければ 0）
	Corrections  int          `json:"corrections"`
	Models       [][2]any     `json:"models"`
	Tiers        [][2]any     `json:"tiers,omitempty"` // OpenAI のサービスティアごとの応答の数 [名前, 数]（Standard 以外のティアの応答があるときだけ）
	Usage        UsageTotal   `json:"usage"`
	Subagents    []Subagent   `json:"subagents"`
	Credits      float64      `json:"credits"`
	Cost         float64      `json:"cost"`
	Outputs      OutputTotal  `json:"outputs"`                // コミット・PR・変更した行（output.go）
	CostReported bool         `json:"costReported,omitempty"` // 目安コストにエージェント自身の記録を使った
	File         string       `json:"file,omitempty"`         // 履歴のファイル
	// PrivateFiles は、中身を出さない会話（Kiro Crew の incognito・temporary と、その写し）の履歴のファイル。
	// HTML・JSON には入れない（json:"-"）。中身を出さない会話を見分けて調べるために持つ
	PrivateFiles []string  `json:"-"`
	PRs          []string  `json:"prs"`              // AI が作った PR の URL（わかったもの）
	PRAt         []PRAt    `json:"prAt"`             // AI が PR を作った時刻（依頼の流れに出す）
	PRActs       []PRAct   `json:"prActs,omitempty"` // AI が PR をマージ・レビュー・アプルーブした時刻（依頼の流れに出す）
	UEv          []Event   `json:"-"`                // 週ごとの集計用（HTML には入れない）
	CEv          []Credit  `json:"-"`
	OEv          []Output  `json:"-"`
	Fix          []float64 `json:"-"`
	Meas         []Measure `json:"-"`
	OutTracked   bool      `json:"-"` // アウトプットを記録できるエージェントのセッション（Records の outputs）
	// TextHash は、依頼文と応答の文の印（kiroku serve の /data.json だけ。文は /texts.json で別に配るので、
	// 画面は自動更新のときにこれを比べて、文が変わった会話だけを読み直す）
	TextHash string `json:"th,omitempty"`
}

// PRAct は AI が PR にした操作（K: merge・review・approve）と時刻、わかれば相手の PR（Ref: 「#11」か「repo#11」）。
// 承認は approve だけ（review と重ねない）。
type PRAct struct {
	T   float64 `json:"t"`
	K   string  `json:"k"`
	Ref string  `json:"ref,omitempty"`
}

// PRAt は AI が PR を作った時刻と、わかれば URL。
type PRAt struct {
	T   float64 `json:"t"`
	URL string  `json:"url,omitempty"`
}

func strOrNil(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// Segments はイベント時刻の列を、gap 以上あいたところで帯に切る。
func Segments(times []float64, gap float64) [][3]float64 {
	segs := [][3]float64{}
	start, prev, n := times[0], times[0], 1.0
	for _, t := range times[1:] {
		if t-prev > gap {
			segs = append(segs, [3]float64{start, math.Max(prev, start+60), n})
			start, n = t, 0
		}
		prev, n = t, n+1
	}
	return append(segs, [3]float64{start, math.Max(prev, start+60), n})
}

func basename(p string) string {
	p = strings.TrimRight(p, `/\`)
	if i := strings.LastIndexAny(p, `/\`); i >= 0 {
		return p[i+1:]
	}
	return p
}

// Finish はセッションを画面用の形にする。時刻がなければ nil。
func (s *Builder) Finish(gapMin int) *Session {
	var times []float64
	for _, t := range s.Times {
		if t != 0 {
			times = append(times, t)
		}
	}
	if len(times) == 0 {
		return nil
	}
	sort.Float64s(times)
	if IsAIRunDir(s.Project) {
		return nil // kiroku's own "Analyze with AI" run: not a session of yours, and it holds a copy of the prompt
	}
	project := s.Project
	if project == "" {
		project = "(unknown)"
	}
	title := s.Title
	if title == "" {
		if len(s.Prompts) > 0 {
			title = Runes(strings.SplitN(s.Prompts[0].Text, "\n", 2)[0], 80)
		} else {
			title = "(untitled)"
		}
	}
	name := basename(project)
	if name == "" {
		name = project
	}
	tools := sortedCounts(s.toolOrder, s.tools, 8)
	models := sortedCounts(s.modelOrder, s.models, 0)
	var files []string
	var editAdded, editRemoved float64
	for f := range s.files {
		files = append(files, f)
		if e := s.fileEdits[f]; e != nil {
			editAdded += e.Added
			editRemoved += e.Removed
		}
	}
	nFiles := len(files)
	if len(files) > 30 { // 多ければ、多く変えたファイルを残す（期間の「いちばん変えたファイル」に使うので）
		sort.Slice(files, func(i, j int) bool {
			a, b := s.fileEdits[files[i]], s.fileEdits[files[j]]
			wa, wb := editWeight(a), editWeight(b)
			if wa != wb {
				return wa > wb
			}
			return files[i] < files[j]
		})
		files = files[:30]
	}
	sort.Strings(files)
	var fileEdits [][3]float64
	for i, f := range files {
		if e := s.fileEdits[f]; e != nil {
			if fileEdits == nil {
				fileEdits = make([][3]float64, len(files))
			}
			fileEdits[i] = [3]float64{float64(e.Edits), e.Added, e.Removed}
		}
	}
	prompts := s.withReplies(s.promptTimes(s.Prompts))
	main := s.Usage.Events()
	ctx := ContextGrowth(main)
	reported := false // エージェント自身の記録した使用料を目安コストに使ったか
	if len(s.Reported) > 0 {
		groups := [][]Event{main}
		for _, a := range s.Subagents {
			groups = append(groups, a.Events)
		}
		ex, used := applyReported(s.Reported, groups...)
		main, reported = append(main, ex...), used
		for i := range s.Subagents {
			if len(s.Subagents[i].Events) > 0 {
				rt := s.Subagents[i].Usage.ReportedTokens
				s.Subagents[i].Usage = SumUsage(s.Subagents[i].Events)
				s.Subagents[i].Usage.ReportedTokens = rt
			}
		}
	}
	mainSum := SumUsage(main)
	cost := mainSum.Cost
	uev := append([]Event(nil), main...)
	for _, a := range s.Subagents {
		cost += a.Usage.Cost
		uev = append(uev, a.Events...)
	}
	tiers := eventTiers(uev)
	credits := 0.0
	for _, c := range s.Credits {
		credits += c.V
	}
	var outs OutputTotal
	prs, prAt := []string{}, []PRAt{}
	var prActs []PRAct
	for _, o := range s.Outputs {
		if t := o.T; t != nil && *t != 0 {
			switch o.Kind {
			case "merge", "review":
				prActs = append(prActs, PRAct{T: *t, K: o.Kind, Ref: o.Ref})
			case "approve": // 同じ呼び出しの review を、承認に置き換える
				if n := len(prActs); n > 0 && prActs[n-1].K == "review" && prActs[n-1].T == *t && prActs[n-1].Ref == o.Ref {
					prActs[n-1].K = "approve"
				} else {
					prActs = append(prActs, PRAct{T: *t, K: "approve", Ref: o.Ref})
				}
			}
		}
		outs.Add(o)
		if o.Kind == "pr" && o.URL != "" {
			prs = append(prs, o.URL)
		}
		if o.Kind == "pr" && o.T != nil && *o.T != 0 {
			prAt = append(prAt, PRAt{T: *o.T, URL: o.URL})
		}
	}
	compactions, compactKinds := s.compactions()
	interrupts := append([]float64{}, s.InterruptTS...)
	sort.Float64s(interrupts)
	if files == nil {
		files = []string{}
	}
	if prompts == nil {
		prompts = []Prompt{}
	}
	subs := s.Subagents
	if subs == nil {
		subs = []Subagent{}
	}
	return &Session{
		ID: s.ID, Source: s.Source, Project: name, ProjectPath: project, Branch: strOrNil(s.Branch), Title: title, Synthetic: s.TitleByKiroku,
		Start: times[0], End: times[len(times)-1], Events: len(times), Segs: Segments(times, float64(gapMin*60)),
		Prompts: prompts, Notes: s.Notes, NPrompts: len(s.Prompts), Tools: tools, Files: files, FileEdits: fileEdits, NFiles: nFiles, EditAdded: editAdded, EditRemoved: editRemoved, Resume: strOrNil(s.Resume),
		Waits: s.Waits(), Interrupts: s.Interrupts, InterruptsAt: interrupts, Limits: limits(s.Limits), LimitResets: limitResets(s.LimitResets), LimitResetAt: limitResetAt(s.LimitResetAt), LimitCredit: s.CreditLimits, Compactions: compactions, CompactKinds: compactKinds, Ctx: ctx, CtxWindow: s.CtxWindow, Corrections: s.Corrections(), Models: models, Tiers: tiers,
		Usage: mainSum, Subagents: subs, Credits: Round(credits, 3), Cost: Round(cost, 4),
		UEv: uev, CEv: s.Credits, OEv: s.Outputs, Outputs: outs, Fix: s.FixTS, CostReported: reported, File: s.File, PrivateFiles: s.PrivateFiles, PRs: prs, PRAt: prAt, PRActs: prActs,
		Meas: s.Measures, OutTracked: RecordsOf(s.Source, "outputs"),
	}
}

// eventTiers は、サービスティアごとの応答の数（多い順）。Standard 以外のティアがなければ nil（画面に出さない）。
func eventTiers(evs []Event) [][2]any {
	var order []string
	counts := map[string]int{}
	other := false
	for _, e := range evs {
		if e.Advisor {
			continue
		}
		n := TierName(e.Tier)
		if _, ok := counts[n]; !ok {
			order = append(order, n)
		}
		counts[n]++
		other = other || e.Tier != ""
	}
	if !other {
		return nil
	}
	return sortedCounts(order, counts, 0)
}

// sortedCounts は多い順（同数なら出てきた順）に並べる。limit 0 は全部。
func sortedCounts(order []string, counts map[string]int, limit int) [][2]any {
	keys := append([]string(nil), order...)
	sort.SliceStable(keys, func(i, j int) bool { return counts[keys[i]] > counts[keys[j]] })
	if limit > 0 && len(keys) > limit {
		keys = keys[:limit]
	}
	out := [][2]any{}
	for _, k := range keys {
		out = append(out, [2]any{k, counts[k]})
	}
	return out
}

func limits(xs []float64) []float64 {
	if xs == nil {
		return []float64{}
	}
	return xs
}

// compactions は、コンパクションの時刻を古い順に並べ、種類（auto・manual）も同じ順にそろえる。
// 種類がどれもわからなければ、種類は返さない（JSON に出さない）。
func (s *Builder) compactions() ([]float64, []string) {
	if len(s.Compactions) == 0 {
		return nil, nil
	}
	idx := make([]int, len(s.Compactions))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool { return s.Compactions[idx[a]] < s.Compactions[idx[b]] })
	ts, kinds := make([]float64, len(idx)), make([]string, len(idx))
	for i, j := range idx {
		ts[i] = s.Compactions[j]
		if j < len(s.CompactKinds) {
			kinds[i] = s.CompactKinds[j]
		}
	}
	return ts, limitResets(kinds)
}

// limitResetAt は、解除の時刻（UNIX 秒）がどれか 1 つでもわかっていれば返す（なければ JSON に出さない）。
func limitResetAt(xs []float64) []float64 {
	for _, x := range xs {
		if x > 0 {
			return xs
		}
	}
	return nil
}

// limitResets は、解除の時刻がどれか 1 つでもわかっていれば返す（なければ JSON に出さない）。
func limitResets(xs []string) []string {
	for _, x := range xs {
		if x != "" {
			return xs
		}
	}
	return nil
}

// Fulls は、s の依頼と応答の切る前の全文（切っていないものは空）。Prompts と同じ並びで、どれも切っていなければ nil。
// kiroku serve がディスクに残す読み込みの結果（cli の diskcache.go）に入れるため。
func (s *Session) Fulls() (prompts, replies []string) {
	any := false
	prompts, replies = make([]string, len(s.Prompts)), make([]string, len(s.Prompts))
	for i, p := range s.Prompts {
		prompts[i] = p.full
		if p.Reply != nil {
			replies[i] = p.Reply.full
		}
		any = any || prompts[i] != "" || replies[i] != ""
	}
	if !any {
		return nil, nil
	}
	return prompts, replies
}

// SetFulls は Fulls で取り出した全文を s に戻す。並びが Prompts と合わなければ false。
func (s *Session) SetFulls(prompts, replies []string) bool {
	if prompts == nil && replies == nil {
		return true
	}
	if len(prompts) != len(s.Prompts) || len(replies) != len(s.Prompts) {
		return false
	}
	for i := range s.Prompts {
		s.Prompts[i].full = prompts[i]
		if s.Prompts[i].Reply != nil {
			s.Prompts[i].Reply.full = replies[i]
		} else if replies[i] != "" {
			return false
		}
	}
	return true
}
