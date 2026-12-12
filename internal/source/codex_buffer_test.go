package source

import (
	"fmt"
	"testing"
	"time"

	"github.com/MichinaoShimizu/kiroku/internal/core"
)

// 印（自分のスレッド ID の thread_settings_applied）を待つあいだに置いておく行は、ファイルの大きさによらず限られること。
// 印のない大きなフォークでも、ファイル全体をメモリに置かない。数える行は、これまでと同じ（session_meta の時刻より前でない行を順に）。
func TestCodexMarkerWaitIsBounded(t *testing.T) {
	start := time.Date(2026, 10, 6, 1, 0, 0, 0, time.UTC)
	at := func(sec int) string { return start.Add(time.Duration(sec) * time.Second).Format(time.RFC3339Nano) }
	line := func(sec, n int) core.Obj {
		return core.Obj{"timestamp": at(sec), "type": "event_msg", "payload": map[string]any{"type": "agent_message", "message": fmt.Sprint(n)}}
	}
	marker := func(sec int) core.Obj {
		return core.Obj{"timestamp": at(sec), "type": "event_msg", "payload": map[string]any{"type": "thread_settings_applied", "thread_id": "thr-f"}}
	}
	run := func(t *testing.T, lines []core.Obj) (got []core.Obj, most int) {
		t.Helper()
		cf := &codexFile{}
		cf.meta(core.Obj{"type": "session_meta", "payload": map[string]any{"id": "thr-f", "forked_from_id": "thr-p", "timestamp": at(0)}})
		if cf.skip != codexSkipMarker {
			t.Fatal("フォークなのに印を待たない")
		}
		handle := func(e core.Obj) { got = append(got, e) }
		for _, e := range lines {
			cf.own(e, handle)
			most = max(most, len(cf.copied))
		}
		cf.flush(handle)
		return got, most
	}
	same := func(t *testing.T, got, want []core.Obj) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("数えた行 = %d, want %d", len(got), len(want))
		}
		for i := range got {
			if fmt.Sprint(got[i]) != fmt.Sprint(want[i]) {
				t.Fatalf("%d 行め = %v, want %v", i, got[i], want[i])
			}
		}
	}

	t.Run("印のない長いフォーク", func(t *testing.T) {
		// 古い版の写し（session_meta より前の時刻）のあと、自分の行が 1 秒おきに 2 万行
		var lines, want []core.Obj
		for i := range 50 {
			lines = append(lines, line(-3600+i, i))
		}
		for i := range 20000 {
			e := line(1+i, i)
			lines, want = append(lines, e), append(want, e)
		}
		got, most := run(t, lines)
		same(t, got, want)
		if most > codexCopyWindow+1 {
			t.Errorf("印を待つあいだに置いた行が最大 %d（写しを書く幅 %d 秒の分までのはず）", most, codexCopyWindow)
		}
	})

	t.Run("同じ時刻に大量の行と印", func(t *testing.T) {
		// 写しと印を 1 回で書いたフォーク: 写しは数えず、印から数える。置いておく行には上限がある
		var lines []core.Obj
		for i := range codexCopyMax * 3 {
			lines = append(lines, line(1, i))
		}
		m, own := marker(2), line(3, -1)
		got, most := run(t, append(lines, m, own))
		same(t, got, []core.Obj{m, own})
		if most > codexCopyMax {
			t.Errorf("印を待つあいだに置いた行が最大 %d（上限 %d）", most, codexCopyMax)
		}
	})

	t.Run("小さなフォーク", func(t *testing.T) {
		// 写しと印を一緒に書いたもの: 写しは数えない
		c1, c2, m, own := line(1, 1), line(1, 2), marker(1), line(60, 3)
		got, _ := run(t, []core.Obj{c1, c2, m, own})
		same(t, got, []core.Obj{m, own})
		// 印のない古い版で作り、翌日新しい版で再開した: 印より前の自分の行も数え、写し（session_meta より前）は数えない
		old, mine, m2 := line(-60, 0), line(10, 1), marker(86400)
		got, _ = run(t, []core.Obj{old, mine, line(20, 2), m2, line(86410, 3)})
		same(t, got, []core.Obj{mine, line(20, 2), m2, line(86410, 3)})
		// 印のない短いフォーク: session_meta より前でない行を順に
		got, _ = run(t, []core.Obj{old, mine, line(20, 2)})
		same(t, got, []core.Obj{mine, line(20, 2)})
	})
}
