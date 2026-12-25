package source

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/MichinaoShimizu/kiroku/internal/core"
)

// Claude は Claude Code の履歴: <root>/<project>/<sessionId>.jsonl と <sessionId>/subagents/agent-<id>.jsonl
// （ワークフローのエージェントは <sessionId>/subagents/workflows/<runId>/agent-<id>.jsonl）。
// Archive は kiroku archive のコピーの場所（<保存場所>/claude。同じ並びで .jsonl.zst）。元の会話が消えていれば、コピーを読む。
type Claude struct {
	Root, Archive string

	orig claudeOrigins // 写した行の元の会話を確かめるための一覧と、読んだ行の印（claude_origin.go）
}

func (c *Claude) Name() string   { return "Claude Code" }
func (c *Claude) Family() string { return "claude" }
func (c *Claude) Where() string  { return c.Root }

// ChecksFormat は、知らない行の type を数えること（claudeKinds）。
func (c *Claude) ChecksFormat() bool { return true }

// Retention は Claude Code の cleanupPeriodDays（既定 30 日。起動後に、それより古い会話の記録を黙って消す）。
// 組織の設定（managed settings）のファイルにあればそれを、なければ利用者の設定（projects の隣の settings.json）を見る。
// 組織の設定は利用者の設定より強い。claude.ai から届く組織の設定や MDM（macOS の構成プロファイル・Windows のレジストリ）、
// プロジェクトの設定にある場合は読まない。
// Claude Code は保存期間を決められないとき、片付けを止めて何も消さない。そのときは nil:
//   - 利用者の設定に受け付けない値（0・文字列・小数・null など）がある。desktopSessionCleanupPeriodDays（0 以上の整数）も同じ
//   - 設定のファイルがあるのに読めない・JSON の object として読めない（skip_reason の settings_unknowable）。
//     managed-settings.json が読めなくても、managed-settings.d/ に正しい値があれば止めない
//
// どちらも、組織の設定に正しい値があれば、その値で消す。ないファイルは読めないファイルではない。
// ほかの設定の検証エラー（settings_invalid_key_set）は、Claude Code の設定の定義がないと見分けられないので見ない。
// 出典: https://code.claude.com/docs/en/settings-reference#cleanupperioddays 、https://code.claude.com/docs/en/managed-settings 、
// https://code.claude.com/docs/en/claude-directory （Paused sweep）、https://code.claude.com/docs/en/monitoring-usage （Retention sweep event）
func (c *Claude) Retention() *Retention {
	if c.Root == "" {
		return nil // 場所がわからない（HOME が空など）。今のフォルダの settings.json を読まない
	}
	file := filepath.Join(filepath.Dir(c.Root), "settings.json")
	r := &Retention{Days: 30, Setting: "cleanupPeriodDays", Snippet: `"cleanupPeriodDays": 3650`, Docs: "https://code.claude.com/docs/en/settings-reference#cleanupperioddays", File: file}
	days, from, broken := managedCleanupDays(claudeManagedDir)
	if days > 0 {
		r.Days, r.Set, r.File = days, true, from
		return r
	}
	settings, bad := settingsFile(file)
	if broken || bad {
		return nil // 読めない設定のファイルがある。Claude Code は片付けを止める
	}
	if hasKey(settings, "desktopSessionCleanupPeriodDays") && !desktopDaysOK(settings["desktopSessionCleanupPeriodDays"]) {
		return nil // 受け付けない値。設定の検証エラーとなり、Claude Code は片付けを止める（settings_invalid_key_set）
	}
	if hasKey(settings, "cleanupPeriodDays") {
		days, ok := cleanupDays(settings)
		if !ok {
			return nil // 受け付けない値。Claude Code は片付けを止める
		}
		r.Days, r.Set = days, true
	}
	return r
}

// settingsFile は Claude Code の設定のファイルを読む。broken は、ファイルがあるのに読めない・JSON の object でないとき
// （ないファイルと、ふつうのファイルでないもの（ディレクトリなど）は false）。
func settingsFile(path string) (settings map[string]any, broken bool) {
	st, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) || err == nil && !st.Mode().IsRegular() {
		return nil, false
	}
	settings = configObject(path)
	return settings, settings == nil
}

// claudeManagedDir は、この OS で Claude Code の組織の設定のファイル（managed-settings.json と managed-settings.d/）を置く場所。
// テストで差しかえる。
var claudeManagedDir = managedDir(runtime.GOOS)

// managedDir は OS ごとの claudeManagedDir（ほかの OS は ""。組織の設定を読まない）。
// 出典: https://code.claude.com/docs/en/managed-settings （File-based）
func managedDir(goos string) string {
	switch goos {
	case "darwin":
		return "/Library/Application Support/ClaudeCode"
	case "linux":
		return "/etc/claude-code"
	case "windows":
		return `C:\Program Files\ClaudeCode`
	}
	return ""
}

// managedCleanupDays は、組織の設定のファイルにある cleanupPeriodDays と、それを書いたファイル。なければ 0。
// Claude Code と同じく managed-settings.json を先に、managed-settings.d/ の *.json（隠しファイルを除く）を名前の順に重ね、
// 後のファイルの値が勝つ。broken は、読めない（壊れた）ファイルがあったか。
func managedCleanupDays(dir string) (days int, file string, broken bool) {
	if dir == "" {
		return 0, "", false
	}
	files := []string{filepath.Join(dir, "managed-settings.json")}
	for _, f := range glob(filepath.Join(dir, "managed-settings.d", "*.json")) { // glob は名前の順に並べて返す
		if !strings.HasPrefix(filepath.Base(f), ".") {
			files = append(files, f)
		}
	}
	for _, f := range files {
		settings, bad := settingsFile(f)
		broken = broken || bad
		if d, ok := cleanupDays(settings); ok {
			days, file = d, f
		}
	}
	return days, file, broken
}

// hasKey は、設定に key が書いてあるか（値が null でも）。
func hasKey(settings map[string]any, key string) bool {
	_, ok := settings[key]
	return ok
}

// cleanupDays は設定の cleanupPeriodDays。Claude Code が受け付ける形（1 以上の整数の数値）のときだけ ok。
// desktopDaysOK は desktopSessionCleanupPeriodDays（v2.1.248 から。0 以上の整数、0 は期限なし）として受け付ける値か。
// 受け付けない値があると設定の検証エラーになり、cleanupPeriodDays と同じく片付けが止まる。
// 出典: https://code.claude.com/docs/en/settings-reference 、https://code.claude.com/docs/en/monitoring-usage （settings_invalid_key_set）
func desktopDaysOK(v any) bool {
	f, ok := v.(float64)
	return ok && f >= 0 && f == math.Trunc(f) && f <= 1e9
}

func cleanupDays(settings map[string]any) (int, bool) {
	v, ok := settings["cleanupPeriodDays"].(float64)
	if !ok || v < 1 || v != math.Trunc(v) || v > 1e9 {
		return 0, false
	}
	return int(v), true
}

// サブエージェントのツール名。v2.1.63 で Task から Agent に変わった。
var subagentTools = map[string]bool{"Task": true, "Agent": true}

type subFile struct {
	agentID    string
	workflow   bool // ワークフローのエージェント（workflowAgent）
	start, end *float64
	events     []core.Event
	modelOrder []string
	models     map[string]int
	tools      int
	outputs    []core.Output // サブエージェントが成功させたコミット・PR・編集した行
	active     []float64     // サブエージェントが動いていた時刻（コンパクションの行は除く。親のセッションで AI が動いた時刻にする）
}

func loadSubagentFile(path string) (subFile, error) {
	u := core.NewUsage()
	f := subFile{models: map[string]int{}}
	pending := outputs{}
	var times []float64
	err := core.ReadJSONL(path, func(e core.Obj) {
		t := ts(e["timestamp"])
		if t != nil {
			times = append(times, *t)
			// 親の会話と同じく、コンパクションの行（compact_boundary と要約の行）は作業の時刻に入れない
			compactLine, _ := e["isCompactSummary"].(bool)
			compactLine = compactLine && core.Str(e["type"]) == "user" || core.Str(e["type"]) == "system" && core.Str(e["subtype"]) == "compact_boundary"
			if !compactLine {
				f.active = append(f.active, *t)
			}
		}
		msg := core.Map(e["message"])
		if core.Str(e["type"]) == "assistant" {
			m := core.ModelName(core.Str(msg["model"]))
			if m != "" && m != "<synthetic>" {
				if _, ok := f.models[m]; !ok {
					f.modelOrder = append(f.modelOrder, m)
				}
				f.models[m]++
			}
			u.AddAdvised(firstNonEmpty(core.Str(msg["id"]), core.Str(e["requestId"])), t, core.Str(msg["model"]), core.Str(e["advisorModel"]), msg["usage"])
			for _, b := range core.List(msg["content"]) {
				if bm := core.Map(b); core.Str(bm["type"]) == "tool_use" {
					f.tools++
					pending.use(core.Str(bm["id"]), core.Str(bm["name"]), bm["input"], t)
				}
			}
		}
		if core.Str(e["type"]) == "user" {
			for _, b := range core.List(msg["content"]) {
				f.outputs = append(f.outputs, pending.result(core.Map(b), e, t)...)
			}
		}
	})
	stem := stemOf(path)
	f.agentID, f.workflow = strings.TrimPrefix(stem, "agent-"), workflowAgent(path)
	if len(times) > 0 {
		sort.Float64s(times)
		f.start, f.end = &times[0], &times[len(times)-1]
	}
	f.events = u.Events()
	return f, err
}

// outputs は、ツールの呼び出しからアウトプット（コミット・PR・編集した行）を拾い、結果が成功だったときだけ返す。
type outputs map[string][]core.Output

func (p outputs) use(id, name string, input any, t *float64) {
	if o := core.Outputs(name, input, t); len(o) > 0 {
		p[id] = o
	}
}

// result は tool_result の行（block）から、成功した呼び出しのアウトプットを返す。時刻は結果の時刻にする
// （許可の確認待ちや長い pre-commit で、実際のコミットは呼び出しより後になるため。git のコミットとの突き合わせに使う）。
func (p outputs) result(block core.Obj, e core.Obj, t *float64) []core.Output {
	id := core.Str(block["tool_use_id"])
	if core.Str(block["type"]) != "tool_result" || p[id] == nil {
		return nil
	}
	defer delete(p, id)
	if failed, _ := block["is_error"].(bool); failed {
		return nil
	}
	url := core.PRURL(core.TextOf(block["content"]) + " " + resultText(e["toolUseResult"]))
	var out []core.Output
	for _, o := range p[id] {
		if o.Kind == "pr" {
			o.URL = url
		}
		if t != nil {
			o.T = t
		}
		out = append(out, o)
	}
	return out
}

type call struct {
	typ, desc, agentID string
	bg                 bool
	start, end         *float64
	reported           map[string]float64
	reportedUsage      *core.Tokens
	file               *subFile
	side               []core.Event
	resumed            bool // 同じ agentId の前の呼び出しのファイルに、この分も入っている
}

func firstNonEmpty(s ...string) string {
	for _, x := range s {
		if x != "" {
			return x
		}
	}
	return ""
}

// Load は全部の会話を読む。読めないファイルがあっても残りは読み、最初のエラー（と残りの数）を返す（「読めなかったファイル」として出す）。
func (c *Claude) Load(emit func(*core.Builder)) error {
	var errs fileErrs
	for _, u := range c.Units() {
		errs.add(c.LoadUnit(u, emit))
	}
	return errs.err()
}

// Keep は、kiroku archive で残す場所（Claude Code は古い会話を消すため）。
func (c *Claude) Keep() []Kept {
	if c.Archive == "" || c.Root == "" {
		return nil
	}
	return []Kept{{Src: c.Root, Dst: c.Archive}}
}

// Units は会話ごとのファイルと、そのサブエージェントのファイル。元の会話が消えていて kiroku archive のコピーがあれば、コピーを読む。
func (c *Claude) Units() []Unit {
	var out []Unit
	var live []string
	if c.Root != "" { // 場所がわからない（HOME が空など）なら、今のフォルダからの相対パスを読まない
		live = glob(filepath.Join(c.Root, "*", "*.jsonl"))
	}
	for _, path := range live {
		if setAside(path) {
			continue
		}
		u := claudeUnit(path, ".jsonl")
		if c.Archive != "" { // 再開した会話では、古いサブエージェントのファイルだけが消えていることがある。消えたものはコピーから読む
			stem, proj := stemOf(path), filepath.Base(filepath.Dir(path))
			kept := filepath.Join(c.Archive, proj)
			for _, cp := range claudeSubagents(filepath.Join(kept, stem), ".jsonl.zst") {
				rel, err := filepath.Rel(kept, cp)
				if err == nil && !isFile(filepath.Join(filepath.Dir(path), strings.TrimSuffix(rel, ".zst"))) {
					u.Files = append(u.Files, cp)
				}
			}
		}
		out = append(out, u)
	}
	if c.Archive != "" {
		for _, path := range glob(filepath.Join(c.Archive, "*", "*.jsonl.zst")) {
			if setAside(path) {
				continue
			}
			if c.Root != "" && isFile(filepath.Join(c.Root, filepath.Base(filepath.Dir(path)), stemOf(path)+".jsonl")) {
				continue // 元の会話があれば、そちらを読む
			}
			out = append(out, claudeUnit(path, ".jsonl.zst"))
		}
	}
	c.orig.setIndex(out)
	befores := make([][]string, len(out))
	first := map[string]int{} // 会話の ID ごとの、最初に数えるファイル（before のないもの）
	for i := range out {
		before := c.orig.before(out[i].Key)
		befores[i] = before
		out[i].Files = dropSeenSubagents(out[i].Files, before)
		out[i].Tag = c.orig.tag(out[i].Key)
		if len(before) > 0 { // 先に数えるファイルが増えたり減ったりしたら読み直す
			out[i].Tag += " before:" + strings.Join(before, "\x00")
		} else {
			first[stemOf(out[i].Key)] = i
		}
	}
	// あとのファイルに残ったサブエージェントは、そのファイルに自身の行がなければ（セッションが出ない）、最初に数えるファイルが
	// 引き取る（ownLines。LoadUnit で決める）。どちらが数えるかは両方のファイルの中身で変わるので、両方の Tag に印を入れる
	adopt := map[string]map[string]string{}
	for i := range out {
		f, ok := first[stemOf(out[i].Key)]
		if len(befores[i]) == 0 || !ok {
			continue
		}
		// 自身の行がコンパクションの行だけのあとのファイルは、最初に数えるファイルがそのコンパクションを引き取る
		// （adoptCompactions）。あとのファイルか先に数えるファイルが変わったら、最初に数えるファイルを読み直す
		out[f].Tag += " later:" + Stamp(append([]string{out[i].Key}, befores[i]...))
		if len(out[i].Files) < 2 {
			continue
		}
		key := out[f].Key
		have := map[string]bool{}
		for _, p := range out[f].Files[1:] {
			have[stemOf(p)] = true
		}
		for p := range adopt[key] {
			have[stemOf(p)] = true
		}
		var subs []string
		for _, p := range out[i].Files[1:] {
			if have[stemOf(p)] { // 最初に数えるファイルに同じ名前のものがあれば、引き取らない（2 度数えない）
				continue
			}
			if adopt[key] == nil {
				adopt[key] = map[string]string{}
			}
			adopt[key][p] = out[i].Key
			subs = append(subs, p)
		}
		if len(subs) == 0 {
			continue
		}
		watch := Stamp(append(append([]string{out[i].Key}, befores[i]...), subs...))
		out[f].Tag += " adopt:" + watch
		out[i].Tag += " own:" + watch
	}
	c.orig.setAdopt(adopt)
	return out
}

// subagentFiles は、会話 u で読むサブエージェントのファイル。同じ会話のあとのファイルに自身の行がなければ、そのフォルダに
// 残ったものは最初に数えるファイルで読み、あとのファイルでは読まない（Units・ownLines）。
func (c *Claude) subagentFiles(u Unit) []string {
	files := u.Files[1:]
	if len(files) > 0 && len(c.orig.before(u.Key)) > 0 && !c.orig.ownLines(u.Key) {
		return nil // 自身の行がない（セッションが出ない）。最初に数えるファイルが引き取る
	}
	adopt := c.orig.adopted(u.Key)
	if len(adopt) == 0 {
		return files
	}
	paths := make([]string, 0, len(adopt))
	for p := range adopt {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	out := slices.Clone(files)
	own := map[string]bool{}
	for _, p := range paths {
		later := adopt[p]
		v, ok := own[later]
		if !ok {
			v = c.orig.ownLines(later)
			own[later] = v
		}
		if !v { // あとのファイルに自身の行があれば、そちらで数える
			out = append(out, p)
		}
	}
	return out
}

// adoptCompactions は、会話の最初に数えるファイル path のセッション s に、同じ会話のあとのファイルのうち自身の行が
// コンパクションの行だけのもの（そのファイルからはセッションが出ない。ownCompactions）のコンパクションを足す。
// あとのファイルに自身の行がほかにもあれば、そちらのセッションで数える。
func (c *Claude) adoptCompactions(path string, s *core.Builder) {
	stem := stemOf(path)
	if len(c.orig.before(path)) > 0 {
		return
	}
	for _, later := range c.orig.files(stem) {
		if later == path {
			continue
		}
		own, compact := c.orig.ownCompactions(later)
		if own || len(compact) == 0 {
			continue
		}
		core.ReadJSONL(later, func(e core.Obj) {
			key := lineKey(e)
			if key == "" || !compactLine(e) || copiedFrom(e, stem) != "" {
				return
			}
			if _, ok := compact[c.orig.hash(key)]; !ok {
				return
			}
			t := ts(e["timestamp"])
			if sidechain, _ := e["isSidechain"].(bool); t == nil || sidechain {
				return
			}
			if core.Str(e["type"]) == "system" {
				s.Compact(t, core.Str(core.Map(e["compactMetadata"])["trigger"]))
				return
			}
			s.Compact(t, "")
			s.Inject(t, "compact", core.TextOf(core.Map(e["message"])["content"]))
		})
	}
}

// dropSeenSubagents は、同じ会話の先に数えるファイル（before）に同じ名前のサブエージェントのファイルがあれば、それを除く
// （/cd などで会話が別のプロジェクトのフォルダへ移ったあとに残った kiroku archive のコピーで、2 度数えないため）。
func dropSeenSubagents(files, before []string) []string {
	if len(before) == 0 || len(files) < 2 {
		return files
	}
	seen := map[string]bool{}
	for _, b := range before {
		ext := ".jsonl"
		if strings.HasSuffix(b, ".zst") {
			ext = ".jsonl.zst"
		}
		for _, f := range claudeSubagents(filepath.Join(filepath.Dir(b), stemOf(b)), ext) {
			seen[stemOf(f)] = true
		}
	}
	out := files[:1:1]
	for _, f := range files[1:] {
		if !seen[stemOf(f)] {
			out = append(out, f)
		}
	}
	return out
}

func claudeUnit(path, ext string) Unit {
	files := append([]string{path}, claudeSubagents(filepath.Join(filepath.Dir(path), stemOf(path)), ext)...)
	return Unit{Key: path, Files: files}
}

// claudeSubagents は、会話のフォルダ dir（<project>/<sessionId>）にあるサブエージェントのファイル。
// ワークフロー（Workflow ツール）のエージェントは subagents/workflows/<runId>/ に、ほかのサブエージェントと同じ形・同じ名前
// （agent-<id>.jsonl）で残る。同じフォルダの journal.jsonl は実行の控えで、会話ではないので読まない。
func claudeSubagents(dir, ext string) []string {
	sub := filepath.Join(dir, "subagents")
	if !isDir(sub) { // ほとんどの会話にはない
		return nil
	}
	return append(glob(filepath.Join(sub, "*"+ext)), glob(filepath.Join(sub, "workflows", "*", "agent-*"+ext))...)
}

// workflowAgent は、サブエージェントのファイル path がワークフローのエージェントのものか（claudeSubagents）。
func workflowAgent(path string) bool {
	dir := filepath.Dir(filepath.Dir(path))
	return filepath.Base(dir) == "workflows" && filepath.Base(filepath.Dir(dir)) == "subagents" // 会話の名前が workflows のものと分ける
}

// setAside は、Claude Code が上書きや削除の代わりに脇へ置いた古い会話ファイル
// （<session>.orphaned-<timestamp>-<suffix>.jsonl）かどうか。セッションの一覧には出ず、
// 同じ会話を二重に数えないよう読まない。<session>.jsonl.superseded-<timestamp> は *.jsonl に当たらない。
// 出典: https://code.claude.com/docs/en/claude-directory （Application data）
func setAside(path string) bool {
	return strings.Contains(stemOf(path), ".orphaned-")
}

// stemOf は履歴ファイルの名前から .jsonl（kiroku archive のコピーなら .jsonl.zst）を除いたもの。
func stemOf(path string) string {
	return strings.TrimSuffix(strings.TrimSuffix(filepath.Base(path), ".zst"), ".jsonl")
}

// claudeClaim は Claude Code の会話の Claim の鍵（core.Builder.Claim。会話のファイルの名前 = セッション ID）。
// Kiro Crew の Claude Code の backend（claude-agent-acp）では ACP の会話 ID が Claude Code のセッション ID で、
// 会話は ~/.claude/projects/<p>/<ID>.jsonl に残る（Crew の providers/acp.py の cleanup_session は消さない）。
// 中身を残さない Crew の会話なら、読み込む側がこの鍵で隠す（KiroCLI.WithheldClaims）。Yield には使わない
// （どの会話もこの鍵を譲らないので、数え方は変わらない）。
func claudeClaim(id string) string { return "claude:" + id }

func isFile(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

// LoadUnit は 1 つの会話（Units の 1 つ）を読む。
func (c *Claude) LoadUnit(u Unit, emit func(*core.Builder)) error {
	path := u.Key
	stem := stemOf(path)
	s := core.NewBuilder("Claude Code", stem)
	s.File = path
	var summaries []string
	var customTitle, aiTitle string
	calls := map[string]*call{}
	var callOrder []*call
	side := core.NewUsage()
	pending := outputs{} // アウトプットは、ツールの結果が成功だったときだけ数える
	var lastT *float64
	procs := map[float64]*core.ReportedCost{} // Claude Code 自身の使用料（cost-state）。プロセスの起動時刻ごとに最新の累計
	var procOrder []float64
	branches := map[string]int{}
	// 別の会話から写した行（/branch など）は、元の会話のファイルで数えるので、ここでは数えない（2 度数えないため）。
	// 同じ行（uuid）が元の会話のファイルにあるときだけ写した行とみなす。元の会話のファイルがもうない（Claude Code が消し、
	// kiroku archive にもない）・読めない・その行がないときは、この会話で数える。見るのは会話のファイルだけで、
	// サブエージェントのファイルは突き合わせない
	if !c.orig.hasIndex() {
		c.Units() // 元の会話のファイルの一覧を作る（ふつうは Load や kiroku serve が先に Units を呼んでいる）
	}
	origins := &originCheck{o: &c.orig, sets: map[string][]map[uint64]struct{}{}, found: map[string]bool{}, stamps: map[string]string{}}
	var branchAt *float64         // 数えなかった（元の会話にあった）写した行のいちばん遅い時刻（会話を分けた時刻）
	var version string            // いちばん新しい行を書いた Claude Code の版（行の version）
	var versionT float64          // その行の時刻
	var fm core.Format            // 形の手がかり（kiroku serve --check の「Format check」）
	userSeen := map[string]bool{} // 依頼に数えた user の行の uuid
	var tails [2]compactTail      // コンパクションの行と、そのすぐあとの添付（この会話の行と、ほかの会話から写した行）
	readErr := fileErr(path, core.ReadJSONLBad(path, func(e core.Obj) {
		typ := core.Str(e["type"])
		if !claudeKinds[typ] {
			fm.Kind(typ)
		}
		fm.SawVersion(core.Str(e["version"]))
		// 数えない行（下で return する行）でも途切れないよう、先に見る。この会話の行は readKeys と同じ並びで見て、
		// 「自身の行がコンパクションだけか」（ownCompactions）の判断とそろえる
		t, inCompaction := ts(e["timestamp"]), false
		if t != nil {
			tail := &tails[0]
			if copiedFrom(e, stem) != "" {
				tail = &tails[1]
			}
			inCompaction = tail.line(e)
		}
		if origins.seenBefore(e, stem, path) {
			return // 同じ会話の、先に数えるファイルにある行（/cd などで会話が別のプロジェクトのフォルダへ移った）
		}
		if origins.copied(e, stem) {
			if t != nil && (branchAt == nil || *t > *branchAt) {
				branchAt = t
			}
			if s.Project == "" {
				s.Project = core.Str(e["cwd"])
			}
			return
		}
		if typ == "summary" && core.Str(e["summary"]) != "" {
			summaries = append(summaries, core.Str(e["summary"]))
			return
		}
		// 利用者が付けた名前（custom-title の customTitle）は、Claude Code が付けた名前（ai-title の aiTitle）より強い。
		// あとから ai-title の行が来ても上書きしない（どちらも新しい行が勝つ）
		if typ == "custom-title" || typ == "ai-title" {
			if name := firstNonEmpty(core.Str(e["customTitle"]), core.Str(e["aiTitle"]), core.Str(e["title"])); name != "" {
				if typ == "custom-title" {
					customTitle = name
				} else {
					aiTitle = name
				}
			}
			return
		}
		if typ == "cost-state" {
			v := core.Str(e["version"])
			if start, ok := core.Num(e["startTime"]); v == "" && ok && versionT >= start/1000 {
				v = version // 同じプロセス（起動より後の行）が書いた版
			}
			if r := readCostState(e, lastT, v); r != nil {
				// 会話を分けた（/branch）プロセスの累計には、分ける前の分も入っていて、それは元の会話の cost-state にもある。
				// 2 度数えないよう、分けた時刻より前に起動したプロセスの累計は使わず、料金表で見積もる
				if branchAt != nil && r.From < *branchAt {
					return
				}
				if procs[r.From] == nil {
					procOrder = append(procOrder, r.From)
				}
				procs[r.From] = r
			}
			return
		}
		if t == nil {
			return
		}
		lastT = t
		if v := core.Str(e["version"]); v != "" {
			version, versionT = v, *t
		}
		// コンパクションの行（compact_boundary と要約の行）は、作業の時刻に入れない。Claude Code（2.1.290 以降）は、
		// 人が離れて 54 分ほどたつと会話を要約し（idleCompaction）、その行が終わりの時刻を延ばして、
		// 誰も作業していない活動の区切りを作ってしまうため。コンパクションそのものは下の Compact で数え、
		// 手動の /compact は、打ったコマンドの行の時刻で作業に入る
		// 要約のすぐあとに Claude Code が書き直す添付（ツールやスキルの一覧など）も同じ（compactTail）
		if typ == "assistant" {
			s.Agent(t)
		} else if !inCompaction {
			s.Tick(t)
		}
		if s.Project == "" {
			s.Project = core.Str(e["cwd"])
		}
		if b := core.Str(e["gitBranch"]); b != "" { // 途中でブランチを切り替えても、いちばん多くの行が記録されたブランチにする（Load の最後で決める）
			branches[b]++
		}
		msg := core.Map(e["message"])
		sidechain, _ := e["isSidechain"].(bool)
		meta, _ := e["isMeta"].(bool)
		if typ == "assistant" {
			m := core.ModelName(core.Str(msg["model"]))
			// 古い版はサブエージェントの発言も同じファイルに isSidechain つきで混ざる
			target := s.Usage
			if sidechain {
				target = side
			}
			// advisor ツールの呼び出し（usage.iterations）は、advisor のモデル（なければ行の advisorModel）の応答として足す
			target.AddAdvised(firstNonEmpty(core.Str(msg["id"]), core.Str(e["requestId"])), t, core.Str(msg["model"]), core.Str(e["advisorModel"]), msg["usage"])
			if !sidechain {
				s.Model(m)
			}
			// 利用上限のエラーは、Claude Code が作った発言（isApiErrorMessage・モデル <synthetic>）として残る
			apiErr, _ := e["isApiErrorMessage"].(bool)
			made := apiErr || core.Str(msg["model"]) == "<synthetic>"
			if text := core.TextOf(msg["content"]); made && core.IsLimitError(text) {
				s.LimitError(t, text) // 解除の時刻（"resets 3:45pm"）があれば、書いてあるとおりに残す。クレジットが尽きたものは、そうと分かるように
			}
			// 人に返した文（思考やツール呼び出しは入らない）。1 つの応答が何行かに分かれるので、メッセージ ID でつなぐ。
			// Claude Code が作ったエラーの発言は、エージェントの応答ではないので入れない
			if !sidechain && !made {
				s.Reply(t, firstNonEmpty(core.Str(msg["id"]), core.Str(e["requestId"])), core.TextOf(msg["content"]))
			}
		}
		// 作業中に送った依頼は、user の行ではなく queued_command の添付だけに残る（absorbed_mid_turn）。
		// 人が送ったもの（origin.kind が human）だけを依頼に数え、ほかのエージェントや通知からのものは除く
		if a := core.Map(e["attachment"]); typ == "attachment" && core.Str(a["type"]) == "queued_command" && !sidechain {
			human, _ := a["humanTurn"].(bool)
			if k := core.Str(core.Map(a["origin"])["kind"]); (k == "human" || k == "" && human) && core.Str(a["commandMode"]) != "task-notification" {
				s.Prompt(t, core.TextOf(a["prompt"]))
			} else if core.Str(a["commandMode"]) == "task-notification" {
				s.InjectAll(t, "notice", core.TextOf(a["prompt"]))
			} else {
				s.InjectAll(t, "agent", core.TextOf(a["prompt"])) // ほかのエージェントや予定から送られたもの
			}
			return
		}
		// コンパクション（会話を要約して文脈を空けた）は、system の compact_boundary の行（compactMetadata.trigger が
		// auto か manual、preTokens）と、そのすぐあとの要約の行（isCompactSummary）に残る。同じ 1 回を両方から数えないよう、
		// Builder.Compact が 1 分以内のものをまとめる（compact_boundary のない古い版は要約の行だけで数える）
		if typ == "system" && !sidechain && core.Str(e["subtype"]) == "compact_boundary" {
			s.Compact(t, core.Str(core.Map(e["compactMetadata"])["trigger"]))
		}
		// 会話が長くなって自動で要約したときの「This session is being continued…」は、依頼ではない
		compact, _ := e["isCompactSummary"].(bool)
		if typ == "user" && !sidechain && compact {
			s.Compact(t, "")
			s.Inject(t, "compact", core.TextOf(msg["content"]))
		} else if typ == "user" && !sidechain && meta {
			s.InjectAll(t, "meta", core.TextOf(msg["content"])) // スラッシュコマンドが展開した中身や、Claude Code が足した説明
		}
		if typ == "user" && !meta && !sidechain && !compact {
			// Claude Code 2.1.339 は、間をおいたあとの最初の依頼を 2 度送ることがあり、同じ行（同じ uuid）が 2 度書かれる。
			// 同じファイルで前に見た uuid の行は依頼に数えない（ツールの結果は下でそのまま読む。同じ結果は 1 度しか数えない）
			if id := core.Str(e["uuid"]); id == "" || !userSeen[id] {
				if id != "" {
					userSeen[id] = true
				}
				s.Prompt(t, core.TextOf(msg["content"]))
			}
			for _, b := range core.List(msg["content"]) {
				bm := core.Map(b)
				s.Outputs = append(s.Outputs, pending.result(bm, e, t)...)
				c := calls[core.Str(bm["tool_use_id"])]
				if core.Str(bm["type"]) != "tool_result" || c == nil {
					continue
				}
				c.end = t
				if r := core.Map(e["toolUseResult"]); r != nil {
					c.agentID = firstNonEmpty(core.Str(r["agentId"]), c.agentID)
					c.reported = map[string]float64{}
					for _, k := range []string{"totalTokens", "totalDurationMs", "totalToolUseCount"} {
						if v, ok := core.Num(r[k]); ok {
							c.reported[k] = v
						}
					}
					if core.Map(r["usage"]) != nil {
						u := core.ReadUsage(r["usage"])
						c.reportedUsage = &u
					}
				}
			}
		} else if typ == "assistant" && !sidechain {
			for _, b := range core.List(msg["content"]) {
				bm := core.Map(b)
				if core.Str(bm["type"]) != "tool_use" {
					continue
				}
				name := core.Str(bm["name"])
				s.Tool(name, bm["input"])
				s.Measure("tool_calls", t, 1)
				pending.use(core.Str(bm["id"]), name, bm["input"], t)
				if subagentTools[name] {
					inp := core.Map(bm["input"])
					bg, _ := inp["run_in_background"].(bool)
					c := &call{typ: firstNonEmpty(core.Str(inp["subagent_type"]), "general-purpose"),
						desc: core.Runes(core.Str(inp["description"]), 120), bg: bg, start: t}
					if id := core.Str(bm["id"]); calls[id] == nil { // 同じ呼び出しの行が 2 度あっても 1 つ
						calls[id] = c
						callOrder = append(callOrder, c)
					}
				}
			}
		}
	}, &fm.Bad))
	if !fm.Empty() {
		s.Format = &fm
	}
	c.adoptCompactions(path, s)
	// サブエージェントの別ファイル（新しい版）を、agentId か時刻でつなぐ
	var files []subFile
	// 親の会話の最初の時刻。サブエージェントは親より前には動かないので、それより前の時刻（別の会話から流用されたファイル、
	// 壊れた・わざと作った時刻）は親の活動に入れない。親に時刻がなければ、サブエージェントだけでセッションを作らない
	parentFirst := math.Inf(1)
	for _, t := range s.Times {
		if t != 0 && t < parentFirst {
			parentFirst = t
		}
	}
	for _, f := range c.subagentFiles(u) {
		sf, err := loadSubagentFile(f)
		if err := fileErr(f, err); err != nil && readErr == nil {
			readErr = err
		}
		files = append(files, sf)
		s.Outputs = append(s.Outputs, sf.outputs...) // サブエージェントに任せた編集・コミット・PR も、そのセッションのアウトプット
		// サブエージェントが動いた時刻は、親のセッションで AI が動いていた時刻にする（Kiro Crew と同じ）。バックグラウンドの
		// サブエージェントが親の最後の行のあとまで動いても、カレンダーのバーと活動時間から外れないように
		// 会話の要約（コンパクション）を受け持つサブエージェント（agent-acompact-*）は入れない。人が離れたあとの要約は、
		// 親の会話のコンパクションの行と同じく、誰も作業していない活動を作るため
		if strings.HasPrefix(filepath.Base(f), "agent-acompact") {
			continue
		}
		for i := range sf.active {
			if sf.active[i] >= parentFirst {
				s.Agent(&sf.active[i])
			}
		}
	}
	order := append([]*call(nil), callOrder...)
	sort.SliceStable(order, func(i, j int) bool { return val(order[i].start) < val(order[j].start) })
	// 先に agentId の合うファイルをすべてつなぎ、残りを時刻でつなぐ。1 回でやると、時刻でつないだファイルが、
	// あとで同じ呼び出しに agentId の合うファイルに置きかわって数えられなくなる
	byAgent := map[string][]*call{} // agentId ごとの呼び出し（始まりの順）
	for _, x := range order {
		if x.agentID != "" {
			byAgent[x.agentID] = append(byAgent[x.agentID], x)
		}
	}
	linked := make([]bool, len(files))
	for i := range files {
		cs := byAgent[files[i].agentID]
		for j, x := range cs {
			if x.file != nil {
				continue
			}
			x.file, linked[i] = &files[i], true
			// 同じ agentId の、あとの呼び出しは再開（resume）。その分も同じファイルに書き足されるので、
			// 結果の usage で数えるともう 1 度数えてしまう
			for _, y := range cs[j+1:] {
				if y.file == nil {
					y.resumed = true
				}
			}
			break
		}
	}
	// 時刻でつなぐ: ファイルの始まりが、呼び出しの始まりの 5 秒前から終わりの 5 秒後までに入る、始まりのいちばん早い呼び出し。
	// 呼び出しもファイルも多いセッションで、ファイルごとに呼び出しを全部見ないよう、始まりの順に並べて木で探す
	var free []*call // まだファイルのない呼び出し（始まりの順）
	for _, x := range order {
		if x.file == nil && !x.resumed && x.start != nil {
			free = append(free, x)
		}
	}
	tree := newEndTree(free)
	var alone []*call // どの呼び出しにもつながらないファイル
	// ファイルも始まりの順に見る。名前の順に見ると、重なった 2 つの呼び出しで、あとに始まったファイルが先の呼び出しを取ってしまう
	byStart := make([]int, len(files))
	for i := range byStart {
		byStart[i] = i
	}
	sort.SliceStable(byStart, func(i, j int) bool {
		a, b := files[byStart[i]].start, files[byStart[j]].start
		return a != nil && (b == nil || *a < *b)
	})
	for _, i := range byStart {
		if linked[i] {
			continue
		}
		f := &files[i]
		var c *call
		typ := "subagent"
		if f.workflow { // Workflow ツールが動かしたもの。たまたま重なった Task / Agent の呼び出しにはつながない
			typ = "workflow"
		} else if f.start != nil {
			k := sort.Search(len(free), func(j int) bool { return *free[j].start-5 > *f.start })
			if j := tree.first(k, *f.start-5); j >= 0 {
				c = free[j]
				tree.take(j)
			}
		}
		if c == nil {
			c = &call{typ: typ, start: f.start, end: f.end}
			alone = append(alone, c)
		}
		c.file = f
	}
	order = append(order, alone...)
	var sideEvs []core.Event
	if len(files) == 0 {
		// 古い形式: isSidechain の行を、呼び出しの時間帯で振り分ける
		for _, ev := range side.Events() {
			var c *call
			for _, x := range order {
				if ev.T == nil || x.start == nil {
					continue
				}
				end := *x.start
				if x.end != nil {
					end = *x.end
				}
				if *x.start-5 <= *ev.T && *ev.T <= end+5 {
					c = x
					break
				}
			}
			if c != nil {
				c.side = append(c.side, ev)
			} else {
				sideEvs = append(sideEvs, ev)
			}
		}
	}
	for _, c := range order {
		var evs []core.Event
		if c.file != nil {
			evs = c.file.events
		} else {
			evs = c.side
		}
		if c.resumed { // 使った分は、最初の呼び出しのファイルに入っている
			evs = nil
		} else if len(evs) == 0 && c.reportedUsage != nil {
			evs = []core.Event{{T: c.start, U: *c.reportedUsage}}
		}
		tot := core.SumUsage(evs)
		if c.file == nil && !c.resumed && c.reportedUsage == nil && c.reported["totalTokens"] != 0 {
			tot.ReportedTokens = c.reported["totalTokens"]
		}
		end := c.end
		if c.file != nil && c.file.end != nil {
			end = c.file.end
		}
		if end == nil && c.reported["totalDurationMs"] != 0 && c.start != nil {
			v := *c.start + c.reported["totalDurationMs"]/1000
			end = &v
		}
		var model *string
		tools := c.reported["totalToolUseCount"]
		if c.file != nil {
			if len(c.file.modelOrder) > 0 {
				best := c.file.modelOrder[0]
				for _, m := range c.file.modelOrder {
					if c.file.models[m] > c.file.models[best] {
						best = m
					}
				}
				model = &best
			}
			if c.file.tools > 0 {
				tools = float64(c.file.tools)
			}
		} else if len(c.side) > 0 && c.side[0].Model != "" {
			m := c.side[0].Model
			model = &m
		}
		s.Subagents = append(s.Subagents, core.Subagent{Type: c.typ, Desc: c.desc, BG: c.bg, Start: c.start, End: end,
			Model: model, Tools: tools, Usage: tot, Events: evs})
	}
	if len(sideEvs) > 0 { // 古い形式: どの呼び出しにも入らなかった分は 1 つにまとめる
		var lo, hi *float64
		for _, ev := range sideEvs {
			if ev.T == nil {
				continue
			}
			if lo == nil || *ev.T < *lo {
				lo = ev.T
			}
			if hi == nil || *ev.T > *hi {
				hi = ev.T
			}
		}
		s.Subagents = append(s.Subagents, core.Subagent{Type: "sidechain", Start: lo, End: hi, Usage: core.SumUsage(sideEvs), Events: sideEvs})
	}
	mainEvs := s.Usage.Events()
	for _, ev := range mainEvs { // 1 つの応答は 1 回だけ（メッセージ ID でまとめたあと）。advisor の呼び出しは応答に数えない
		if ev.Advisor {
			continue
		}
		s.Measure("responses", ev.T, 1)
		s.Measure("out_per_response", ev.T, ev.U.Out)
	}
	// コンテキストの使用率は、親の会話の応答だけで見る（サブエージェントは別の文脈で動く）
	s.Measures = append(s.Measures, core.ContextUsed(mainEvs)...)
	s.CtxWindow = core.PeakContextWindow(mainEvs)
	for _, k := range procOrder {
		s.Reported = append(s.Reported, *procs[k])
	}
	for b, n := range branches { // 同じ数なら名前の順で決め、読むたびに変わらないようにする
		if m := branches[s.Branch]; n > m || n == m && b < s.Branch {
			s.Branch = b
		}
	}
	c.orig.remember(path, origins)
	s.Title = firstNonEmpty(customTitle, aiTitle)
	if s.Title == "" && len(summaries) > 0 {
		s.Title = summaries[len(summaries)-1]
	}
	if s.Project == "" {
		s.Project = filepath.Base(filepath.Dir(path))
	}
	if !strings.HasSuffix(path, ".zst") { // 消えた会話（kiroku archive のコピー）は Claude Code で再開できない
		s.Resume = core.ResumeCmd(s.Project, "claude --resume", s.ID)
	}
	if stem != "" {
		s.Claim = claudeClaim(stem) // Kiro Crew の中身を残さない会話（Claude Code の backend）なら、読み込む側が隠す（KiroCLI.WithheldClaims）
	}
	emit(s) // 途中までしか読めなくても、読めた分は出す
	return readErr
}

// claudeKinds は、kiroku が知っている Claude Code の行の type（kiroku serve --check の「Format check」で、知らない種類に数えない）。
// 読むもの: user・assistant・system・attachment・summary・custom-title・ai-title・cost-state。
// 残りは、あることを知っていて、わざと読まないもの（ファイルの編集の控え・送る前の依頼の列・途中経過・最後の依頼の写し・
// 会話の名前や色・モード・PR へのリンク・ワークツリー・置きかえた中身・要約の控え・モデルへ送った中身の控えなど）。
// 形は公開されていないので、実際の履歴に見えたものを並べる（api-request からあとは 2.1.358 で確かめた）
var claudeKinds = map[string]bool{
	"user": true, "assistant": true, "system": true, "attachment": true, "summary": true,
	"custom-title": true, "ai-title": true, "cost-state": true,
	"file-history-snapshot": true, "queue-operation": true, "progress": true, "last-prompt": true,
	"tag": true, "agent-name": true, "agent-color": true, "agent-setting": true, "pr-link": true,
	"mode": true, "permission-mode": true, "worktree-state": true, "content-replacement": true,
	"marble-origami-commit": true, "marble-origami-snapshot": true, "speculation-accept": true, "attribution-snapshot": true,
	"api-request": true, "api-request-shape": true, "api-request-blob": true, "api-request-route": true, "api-request-resumed": true,
	"atis-latch": true, "tools-used": true, "call-started": true, "file-history-delta": true,
}

// fileErr は、読めなかった履歴ファイルのエラーにファイル名をつける。
// 一覧を作ってから読むまでの間に消えたファイル（Claude Code が古い会話を消した）は、エラーにしない。
func fileErr(path string, err error) error {
	if err == nil || errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if pe := (*fs.PathError)(nil); errors.As(err, &pe) {
		return err // 開けなかったときなどは、もうファイル名が入っている
	}
	return fmt.Errorf("%s: %w", path, err)
}

// fileErrs は、読めなかったファイルのエラーを集める（同じエラーは 1 回だけ数える）。
// 読めないファイルがあっても残りは読み、最後に最初のエラー（と残りの数）を返す。nil なら何もしない。
type fileErrs struct {
	first error
	seen  map[string]bool
}

// file は path を読んだときのエラーを足す（消えていたファイルは数えない）。
func (e *fileErrs) file(path string, err error) { e.add(fileErr(path, err)) }

// add は、もうファイル名のついたエラー（LoadUnit が返したものなど）を足す。
func (e *fileErrs) add(err error) {
	if e == nil || err == nil {
		return
	}
	msg := err.Error()
	if e.seen[msg] {
		return
	}
	if e.seen == nil {
		e.seen = map[string]bool{}
	}
	e.seen[msg] = true
	if e.first == nil {
		e.first = err
	}
}

// UnitErrs は、Unit ごとに LoadUnit したときのエラーを、Load が返すのと同じ形にまとめる（並べて読むとき用）。
func UnitErrs(errs []error) error {
	var e fileErrs
	for _, err := range errs {
		e.add(err)
	}
	return e.err()
}

func (e *fileErrs) err() error {
	if e == nil || e.first == nil {
		return nil
	}
	if n := len(e.seen); n > 1 {
		return fmt.Errorf("%w (and %d more)", e.first, n-1)
	}
	return e.first
}

func val(p *float64) float64 {
	if p == nil {
		return 0
	}
	return *p
}

// readCostState は Claude Code の cost-state（プロセスの起動からの累計）を読む。
// 行に時刻がないので、直前の行の時刻までを対象の期間とする。version は書いた Claude Code の版（わからなければ空）。
func readCostState(e core.Obj, lastT *float64, version string) *core.ReportedCost {
	start, ok := core.Num(e["startTime"])
	if !ok || lastT == nil {
		return nil
	}
	r := &core.ReportedCost{From: start / 1000, To: *lastT, Models: map[string]core.ReportedModel{}}
	for name, v := range core.Map(e["modelUsage"]) {
		m := core.Map(v)
		cost, ok := core.Num(m["costUSD"])
		if !ok {
			continue
		}
		u := core.Tokens{In: core.Count(m["inputTokens"]), Out: core.Count(m["outputTokens"]),
			CW: core.Count(m["cacheCreationInputTokens"]), CR: core.Count(m["cacheReadInputTokens"])}
		if overpricedCacheReads(name, version) {
			cost = 0 // 記録の額は使わず、料金表で見積もる（applyReported は記録が 0 のモデルを見積もりのままにする）
		}
		model := core.ModelName(name)
		prev := r.Models[model] // 日付の版違いは 1 つにまとめる
		prev.Cost += cost
		prev.U = core.Tokens{In: prev.U.In + u.In, Out: prev.U.Out + u.Out, CW: prev.U.CW + u.CW, CR: prev.U.CR + u.CR}
		r.Models[model] = prev
	}
	if len(r.Models) == 0 || r.To < r.From {
		return nil
	}
	return r
}

// overpricedCacheReads は、cost-state のモデルの額が、キャッシュの読み込みを高く数えた版のものか。
// Claude Code は v2.1.284 で Sonnet 5.5 を足したとき、キャッシュの読み込みを $0.20/Mtok で数え、
// v2.1.296 で公式の料金（$0.10/Mtok）に直した。それより前の版の Sonnet 5.5 の額は高すぎる。
// 版がわからなければ、記録の額をそのまま使う。
// 出典: Claude Code の CHANGELOG（2.1.284・2.1.296）、https://platform.claude.com/docs/en/about-claude/pricing
func overpricedCacheReads(model, version string) bool {
	if p, ok := core.PriceOf(model); !ok || p.Key != "claude-sonnet-5-5" {
		return false
	}
	v, ok := parseVersion(version)
	return ok && (v[0] < 2 || v[0] == 2 && (v[1] < 1 || v[1] == 1 && v[2] < 296))
}

// parseVersion は "2.1.296" の形の版（後ろの -beta などは見ない）。
func parseVersion(s string) (v [3]int, ok bool) {
	s, _, _ = strings.Cut(s, "-")
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return v, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return v, false
		}
		v[i] = n
	}
	return v, true
}

// resultText はツールの結果（toolUseResult）を文字列にする。PR の URL を探すため。
func resultText(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case nil:
		return ""
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// endTree は、始まりの順に並べた呼び出しの終わりの時刻の最大を持つ木（終わりのない呼び出しは +Inf、つないだものは -Inf）。
// first(k, min) は、k より前で終わりが min 以上のうち、いちばん前の位置（なければ -1）。
type endTree struct {
	n   int
	max []float64
}

func newEndTree(cs []*call) endTree {
	n := 1
	for n < len(cs) {
		n *= 2
	}
	t := endTree{n: n, max: make([]float64, 2*n)}
	for i := range t.max {
		t.max[i] = math.Inf(-1)
	}
	for i, c := range cs {
		t.max[n+i] = math.Inf(1)
		if c.end != nil {
			t.max[n+i] = *c.end
		}
	}
	for i := n - 1; i >= 1; i-- {
		t.max[i] = max(t.max[2*i], t.max[2*i+1])
	}
	return t
}

func (t endTree) take(i int) {
	i += t.n
	t.max[i] = math.Inf(-1)
	for i /= 2; i >= 1; i /= 2 {
		t.max[i] = max(t.max[2*i], t.max[2*i+1])
	}
}

func (t endTree) first(k int, min float64) int {
	var walk func(node, lo, hi int) int
	walk = func(node, lo, hi int) int {
		if lo >= k || t.max[node] < min {
			return -1
		}
		if hi-lo == 1 {
			return lo
		}
		mid := (lo + hi) / 2
		if j := walk(2*node, lo, mid); j >= 0 {
			return j
		}
		return walk(2*node+1, mid, hi)
	}
	if len(t.max) < 2 {
		return -1
	}
	return walk(1, 0, t.n)
}
