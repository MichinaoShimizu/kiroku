package source

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/MichinaoShimizu/kiroku/internal/core"
)

// claudeEditLine は、会話 session の行 uuid に、file を書く Write の呼び出しを入れた assistant の行（ダミー）。
func claudeEditLine(session, uuid, id, file string) string {
	return `{"type":"assistant","sessionId":"` + session + `","uuid":"` + uuid + `","timestamp":"2026-11-30T01:00:00Z","message":{"content":[{"type":"tool_use","id":"` + id + `","name":"Write","input":{"file_path":"` + file + `","content":"x"}}]}}`
}

func editFiles(es []core.CodeEdit) []string {
	var out []string
	for _, e := range es {
		out = append(out, e.File)
	}
	return out
}

// /edits は押すたびに元の会話のファイルを読むので、1 回で読むのは合わせて maxEditOriginBytes まで。
// 使い切ったら、残りの元の会話はないものとして、写した行もこの会話の編集に数える。
func TestCodeEditsOriginBudget(t *testing.T) {
	old := maxEditOriginBytes
	maxEditOriginBytes = 4 << 10
	t.Cleanup(func() { maxEditOriginBytes = old })
	dir := t.TempDir()
	pad := `{"type":"user","sessionId":"PARENT1","uuid":"pad","timestamp":"2026-11-30T00:00:00Z","message":{"content":"` + strings.Repeat("x", 8<<10) + `"}}`
	// 1 つめの元の会話は予算より大きい（印の行は先頭にあるので、予算の中で読める）
	writeLines(t, filepath.Join(dir, "PARENT1.jsonl"), []string{claudeEditLine("PARENT1", "u1", "a", "/w/p1.go"), pad})
	writeLines(t, filepath.Join(dir, "PARENT2.jsonl"), []string{claudeEditLine("PARENT2", "u2", "b", "/w/p2.go")})
	fork := filepath.Join(dir, "FORK.jsonl")
	writeLines(t, fork, []string{
		claudeEditLine("PARENT1", "u1", "a", "/w/p1.go"),
		claudeEditLine("PARENT2", "u2", "b", "/w/p2.go"),
		claudeEditLine("FORK", "u3", "c", "/w/fork.go"),
	})
	es, _, err := CodeEdits(fork)
	if got := strings.Join(editFiles(es), ","); err != nil || got != "/w/p2.go,/w/fork.go" {
		t.Errorf("edits = %s, %v; want /w/p2.go,/w/fork.go (PARENT2 not read once the budget is spent)", got, err)
	}
}

// /edits は、元の会話のファイル（同じフォルダの <ID>.jsonl）がシンボリックリンクならたどらない（履歴の場所の外のファイルに
// 写した行があるかを確かめられないように）。リンクの元の会話はないものとして、写した行もこの会話の編集に数える。
func TestCodeEditsOriginNoLink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symbolic links need privileges on Windows")
	}
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "elsewhere.jsonl")
	writeLines(t, outside, []string{claudeEditLine("PARENT", "u1", "a", "/w/parent.go")})
	if err := os.Symlink(outside, filepath.Join(dir, "PARENT.jsonl")); err != nil {
		t.Fatal(err)
	}
	fork := filepath.Join(dir, "FORK.jsonl")
	writeLines(t, fork, []string{claudeEditLine("PARENT", "u1", "a", "/w/parent.go"), claudeEditLine("FORK", "u2", "b", "/w/fork.go")})
	es, _, err := CodeEdits(fork)
	if got := strings.Join(editFiles(es), ","); err != nil || got != "/w/parent.go,/w/fork.go" {
		t.Errorf("edits = %s, %v; want both (a linked origin is not read)", got, err)
	}
}

// 印（thread_settings_applied）のない Codex のフォークでは、CodeEdits は印を待つ間、使う行（ツールの呼び出しと結果）だけを置く
// （session_meta の時刻より前の行は、印が来ても来なくても数えないので置かない）。
// 読み終えたら、これまでどおり session_meta の時刻より前の行を除いて数える。
func TestCodeEditsCodexForkBuffersOnlyEdits(t *testing.T) {
	lines := []string{
		`{"timestamp":"2026-11-30T01:00:00.000Z","type":"session_meta","payload":{"id":"thr-fork","timestamp":"2026-11-30T01:00:00.000Z","forked_from_id":"thr-parent","cwd":"/w"}}`,
	}
	patch := func(ts, id, file string) string {
		return `{"timestamp":"` + ts + `","type":"response_item","payload":{"type":"custom_tool_call","name":"apply_patch","call_id":"` + id + `","input":"*** Begin Patch\n*** Add File: ` + file + `\n+x\n*** End Patch"}}`
	}
	lines = append(lines, patch("2026-11-30T00:59:00.000Z", "a", "parent.go"))
	for i := range 5000 {
		lines = append(lines, fmt.Sprintf(`{"timestamp":"2026-11-30T01:00:01.000Z","type":"event_msg","payload":{"type":"agent_message","message":"m%d"}}`, i))
		lines = append(lines, fmt.Sprintf(`{"timestamp":"2026-11-30T01:00:01.000Z","type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"r%d"}]}}`, i))
	}
	lines = append(lines, patch("2026-11-30T01:01:00.000Z", "b", "fork.go"))
	p := writeJSONL(t, strings.Join(lines, "\n")+"\n")

	cf := newEditCodexFile(p)
	if err := core.ReadJSONL(p, func(e core.Obj) {
		if core.Str(e["type"]) == "session_meta" {
			cf.meta(e)
		} else {
			cf.own(e, func(core.Obj) {})
		}
	}); err != nil {
		t.Fatal(err)
	}
	if len(cf.copied) != 1 {
		t.Errorf("buffered %d lines while waiting for the marker, want 1 (only the tool call not before session_meta)", len(cf.copied))
	}
	es, _, err := CodeEdits(p)
	if got := strings.Join(editFiles(es), ","); err != nil || got != "fork.go" {
		t.Errorf("edits = %s, %v; want fork.go", got, err)
	}
}
