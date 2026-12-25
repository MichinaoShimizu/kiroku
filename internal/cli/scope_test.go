package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MichinaoShimizu/kiroku/internal/core"
	"github.com/MichinaoShimizu/kiroku/internal/gitlog"
	"github.com/MichinaoShimizu/kiroku/internal/report"
	"github.com/MichinaoShimizu/kiroku/internal/source"
)

// --week / --month は this・last・日付で選べ、週はその日を含む月曜からの 7 日になる。
func TestParsePeriod(t *testing.T) {
	setup(t)
	now := time.Date(2026, 10, 7, 12, 0, 0, 0, time.Local) // 水曜
	for _, c := range []struct{ week, month, key, file string }{
		{"this", "", "2026-10-05", "kiroku-2026-10-05.html"},
		{"last", "", "2026-09-28", "kiroku-2026-09-28.html"},
		{"2026-09-03", "", "2026-08-31", "kiroku-2026-08-31.html"},
		{"", "this", "2026-10", "kiroku-2026-10.html"},
		{"", "last", "2026-09", "kiroku-2026-09.html"},
		{"", "2026-01", "2026-01", "kiroku-2026-01.html"},
	} {
		p, err := parsePeriod(c.week, c.month, now)
		if err != nil {
			t.Fatal(err)
		}
		if p.key != c.key || p.file() != c.file {
			t.Errorf("%q %q → %s %s", c.week, c.month, p.key, p.file())
		}
	}
	if p, _ := parsePeriod("", "", now); p != nil {
		t.Error("何も選ばなければ nil")
	}
	for _, c := range [][2]string{{"10/5", ""}, {"", "2026-13"}, {"this", "this"}} {
		if _, err := parsePeriod(c[0], c[1], now); err == nil {
			t.Errorf("%v がエラーにならない", c)
		}
	}
	// 0 時に夏時間が始まる日から始まる月でも、日付どおりの月になる（America/Asuncion は 2023-10-01 の 0 時が 1 時になる）
	if loc, err := time.LoadLocation("America/Asuncion"); err == nil {
		saved := time.Local
		time.Local = loc
		defer func() { time.Local = saved }()
		if p, _ := parsePeriod("", "2023-10", now); p.key != "2023-10" || p.from.Day() != 1 || !p.to.Equal(time.Date(2023, 11, 1, 0, 0, 0, 0, loc)) {
			t.Errorf("0 時のない日から始まる月 = %s %v〜%v", p.key, p.from, p.to)
		}
	}
}

// 期間だけの集計には、期間に重なるセッションと、期間のうちのコミット・push しか入らない。件数も期間の分になる。
func TestScoped(t *testing.T) {
	setup(t)
	at := func(m time.Month, d, h int) float64 {
		return float64(time.Date(2026, m, d, h, 0, 0, 0, time.Local).Unix())
	}
	sess := func(id string, a, b float64) *core.Session {
		return &core.Session{ID: id, Project: "app", Start: a, End: b, Segs: [][3]float64{{a, b, 10}}}
	}
	data := []*core.Session{
		sess("before", at(9, 21, 10), at(9, 21, 11)),
		sess("cross", at(10, 4, 23), at(10, 5, 1)), // 日曜の夜から月曜にまたがる
		sess("in", at(10, 7, 10), at(10, 7, 12)),
		sess("after", at(10, 13, 10), at(10, 13, 11)),
	}
	// 期間をまたぐセッションにも、期間の外の応答がある
	use := func(i int, model string, t float64) {
		data[i].UEv = append(data[i].UEv, core.Event{T: &t, Model: model, U: core.Tokens{In: 1}})
	}
	use(0, "before-model", at(9, 21, 10))
	use(1, "cross-out", at(10, 4, 23))
	use(1, "cross-in", at(10, 5, 0))
	use(2, "in-model", at(10, 7, 11))
	use(3, "after-model", at(10, 13, 10))
	commits := []gitlog.Commit{{Hash: "a", T: at(9, 21, 10), Project: "app"}, {Hash: "b", T: at(10, 7, 11), Project: "app"}}
	pushes := []gitlog.Push{{T: at(10, 7, 11), Project: "app"}, {T: at(10, 13, 11), Project: "app"}}
	rep := []source.Report{{Name: "Claude Code", N: 4, Oldest: at(9, 21, 10), IDs: []string{"before", "cross", "in", "after"},
		Keep: &source.Retention{Days: 30, Setting: "cleanupPeriodDays"}}, {Name: "Codex", Where: "/x/.codex"}}
	snap := snapshot{data: data, rep: rep, meta: map[string]any{"git": commits, "push": pushes, "report": rep, "archive": map[string]any{"dir": "/Users/me/kept"}, "models": modelsMeta(data)}}
	p, _ := parsePeriod("2026-10-07", "", time.Now())
	got := scoped(snap, p)
	var ids []string
	for _, d := range got.data {
		ids = append(ids, d.ID)
	}
	if strings.Join(ids, ",") != "cross,in" {
		t.Errorf("セッション: %v", ids)
	}
	if cs := got.meta["git"].([]gitlog.Commit); len(cs) != 1 || cs[0].Hash != "b" {
		t.Errorf("コミット: %+v", cs)
	}
	if ps := got.meta["push"].([]gitlog.Push); len(ps) != 1 {
		t.Errorf("push: %+v", ps)
	}
	for k := range got.weeks {
		if k != "2026-10-05" && k != "2026-09-28" {
			t.Errorf("期間の外の週: %s", k)
		}
	}
	if got.weeks["2026-10-05"] == nil {
		t.Error("期間の週の集計がない")
	}
	if rs := got.meta["report"].([]source.Report); len(rs) != 1 || rs[0].N != 2 || rs[0].Oldest != 0 || rs[0].Keep != nil {
		t.Errorf("Data sources（使っていないエージェントは出さない）: %+v", rs)
	}
	var used []string
	for _, u := range got.meta["models"].(map[string]any)["use"].([]report.ModelUse) {
		used = append(used, u.Model)
	}
	if strings.Join(used, ",") != "cross-in,in-model" {
		t.Errorf("期間の外のモデルの使い方が入っている（または足りない）: %v", used)
	}
	if _, ok := got.meta["archive"]; ok {
		t.Error("kiroku archive の保存場所が残っている")
	}
	if snap.rep[0].N != 4 || len(snap.data) != 4 {
		t.Error("元の集計を書きかえている")
	}
	sc := got.meta["scope"].(map[string]any)
	if sc["mode"] != "week" || sc["key"] != "2026-10-05" || sc["offset"] != 9*3600 || sc["zone"] != "JST" {
		t.Errorf("scope: %v", sc)
	}
}

// 期間に履歴がなければ、履歴のある範囲を添えてエラーにする（ファイルは書かない）。
func TestHTMLEmptyPeriod(t *testing.T) {
	setup(t)
	h := filepath.Join("testdata", "home")
	out := filepath.Join(t.TempDir(), "w.html")
	err := cmdHTML([]string{"--no-open", "--claude-root", filepath.Join(h, ".claude", "projects"), "--kiro-home", filepath.Join(h, ".kiro"), "--sources", "claude,kiro", "--week", "2026-08-03", "-o", out})
	if err == nil || !strings.Contains(err.Error(), "no history in the week of 2026-08-03 (your history covers ") {
		t.Errorf("エラー: %v", err)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Error("履歴がないのにファイルを書いた")
	}
}
