package source

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MichinaoShimizu/kiroku/internal/core"
)

func writeJSONL(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "s.jsonl")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// 履歴の形ごとに、編集の差分・時刻・失敗の印を読む。
func TestCodeEditsFormats(t *testing.T) {
	cases := []struct {
		name, body string
		file       string
		lines      []string
		failed     bool
	}{
		{"Claude Code", `{"type":"assistant","timestamp":"2026-11-30T01:00:00Z","message":{"content":[{"type":"tool_use","id":"a","name":"Edit","input":{"file_path":"/w/a.go","old_string":"x := 1","new_string":"x := 2"}}]}}
{"type":"user","timestamp":"2026-11-30T01:00:01Z","message":{"content":[{"type":"tool_result","tool_use_id":"a","is_error":true}]}}
`, "/w/a.go", []string{"-x := 1", "+x := 2"}, true},
		{"Codex", `{"type":"response_item","timestamp":"2026-11-30T01:00:00Z","payload":{"type":"custom_tool_call","name":"apply_patch","call_id":"c","input":"*** Begin Patch\n*** Update File: b.go\n@@ func f\n-old\n+new\n*** End Patch"}}
`, "b.go", []string{"@func f", "-old", "+new"}, false},
		{"Kiro V3", `{"timestamp":"2026-11-30T01:00:00Z","payload":{"type":"tool_call","toolCallId":"k","toolName":"strReplace","args":{"path":"src/c.ts","oldStr":"a","newStr":"b"}}}
{"timestamp":"2026-11-30T01:00:01Z","payload":{"type":"tool_result","toolCallId":"k","success":false}}
`, "src/c.ts", []string{"-a", "+b"}, true},
		{"Kiro V2", `{"kind":"Prompt","timestamp":"2026-11-30T01:00:00Z","data":{"content":[{"kind":"text","data":"作って"}]}}
{"kind":"AssistantMessage","data":{"content":[{"kind":"toolUse","data":{"id":"v","name":"fs_write","input":{"command":"create","path":"d.go","file_text":"package d\n"}}}]}}
`, "d.go", []string{"+package d"}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			es, cut, err := CodeEdits(writeJSONL(t, c.body))
			if err != nil || cut || len(es) != 1 {
				t.Fatalf("CodeEdits = %+v, %v, %v", es, cut, err)
			}
			e := es[0]
			if e.File != c.file || strings.Join(e.Lines, "|") != strings.Join(c.lines, "|") || e.Failed != c.failed {
				t.Errorf("edit = %+v, want file %s lines %q failed %v", e, c.file, c.lines, c.failed)
			}
			if e.T != 1796000400 { // 時刻のない行（Kiro V2 の応答）は、直前の依頼の時刻
				t.Errorf("T = %v", e.T)
			}
		})
	}
}

// サブエージェントの行（isSidechain）は親の流れに置けないので入れない。
func TestCodeEditsSkipsSidechain(t *testing.T) {
	es, _, _ := CodeEdits(writeJSONL(t, `{"type":"assistant","isSidechain":true,"message":{"content":[{"type":"tool_use","id":"a","name":"Write","input":{"file_path":"/w/a","content":"x"}}]}}`+"\n"))
	if len(es) != 0 {
		t.Errorf("sidechain edits = %+v", es)
	}
}

// Kiro CLI（SQLite）は、その会話の行だけを読む。会話 ID は SQL に埋め込まない。
func TestCodeEditsSQLite(t *testing.T) {
	db := qHistoryDB(t, []any{
		map[string]any{"user": map[string]any{"timestamp": "2026-11-30T01:00:00Z", "content": map[string]any{"Prompt": map[string]any{"prompt": "作って"}}},
			"assistant": map[string]any{"ToolUse": map[string]any{"tool_uses": []any{map[string]any{"id": "u", "name": "fs_write", "args": map[string]any{"command": "str_replace", "path": "e.go", "old_str": "1", "new_str": "2"}}}}}},
		map[string]any{"user": map[string]any{"content": map[string]any{"ToolUseResults": map[string]any{"tool_use_results": []any{map[string]any{"tool_use_id": "u", "status": "Error"}}}}},
			"assistant": map[string]any{"Response": map[string]any{"content": "だめでした"}}},
	})
	es, _, err := CodeEditsSQLite(db, "conv-x")
	if err != nil || len(es) != 1 || es[0].File != "e.go" || !es[0].Failed || es[0].T != 1796000400 {
		t.Fatalf("CodeEditsSQLite = %+v, %v", es, err)
	}
	for _, id := range []string{"", "other", "conv-x' OR '1'='1"} {
		if es, _, _ := CodeEditsSQLite(db, id); len(es) != 0 {
			t.Errorf("id %q read %+v", id, es)
		}
	}
}

// データベースを読めない・表の形が違うときは、その誤りを返す（会話が「ない」ことにしない）。行がないときだけ ErrNotExist。
func TestCodeEditsSQLiteErrors(t *testing.T) {
	garbage := filepath.Join(t.TempDir(), "data.sqlite3")
	if err := os.WriteFile(garbage, []byte(strings.Repeat("not a database ", 512)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := CodeEditsSQLite(garbage, "conv-x"); err == nil || errors.Is(err, os.ErrNotExist) {
		t.Errorf("corrupt database: err = %v, want a read error", err)
	}
	if err := (&QStore{Label: "Kiro CLI (SQLite)", DB: garbage}).Load(func(*core.Builder) {}); err == nil {
		t.Error("QStore.Load on a corrupt database: err = nil, want a read error")
	}

	odd := filepath.Join(t.TempDir(), "data.sqlite3")
	db, err := sql.Open("sqlite", odd)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE conversations_v2 (key TEXT, conversation_id TEXT, value TEXT)`); err != nil { // updated_at がない
		t.Fatal(err)
	}
	db.Close()
	if _, _, err := CodeEditsSQLite(odd, "conv-x"); err == nil || errors.Is(err, os.ErrNotExist) {
		t.Errorf("unexpected schema: err = %v, want a query error", err)
	}

	if _, _, err := CodeEditsSQLite(qHistoryDB(t, nil), "other"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing conversation: err = %v, want ErrNotExist", err)
	}
}

// Claude Code のフォーク（/branch・--fork-session）は、元の会話の行（同じ uuid）を写す。写した行の編集は元の会話のもので、
// セッションを読むとき（LoadUnit）と同じく除く。元の会話のファイルがないときは、この会話の編集として残す。
func TestCodeEditsClaudeFork(t *testing.T) {
	dir := t.TempDir()
	edit := func(session, uuid, id, file string) string {
		return `{"type":"assistant","sessionId":"` + session + `","uuid":"` + uuid + `","timestamp":"2026-11-30T01:00:00Z","message":{"content":[{"type":"tool_use","id":"` + id + `","name":"Write","input":{"file_path":"` + file + `","content":"x"}}]}}`
	}
	parent := filepath.Join(dir, "PARENT.jsonl")
	writeLines(t, parent, []string{edit("PARENT", "u1", "a", "/w/parent.go")})
	fork := filepath.Join(dir, "FORK.jsonl")
	writeLines(t, fork, []string{edit("PARENT", "u1", "a", "/w/parent.go"), edit("FORK", "u2", "b", "/w/fork.go")})
	es, _, err := CodeEdits(fork)
	if err != nil || len(es) != 1 || es[0].File != "/w/fork.go" {
		t.Errorf("fork edits = %+v, %v, want only /w/fork.go", es, err)
	}
	if es, _, _ := CodeEdits(parent); len(es) != 1 || es[0].File != "/w/parent.go" {
		t.Errorf("parent edits = %+v", es)
	}
	// 元の会話がもうなければ、写した行もこの会話で数える（LoadUnit と同じ）
	if err := os.Remove(parent); err != nil {
		t.Fatal(err)
	}
	if es, _, _ := CodeEdits(fork); len(es) != 2 {
		t.Errorf("fork edits without parent = %+v, want 2", es)
	}
}

// Codex のフォーク・サブエージェントは、親の履歴を写してから自分のスレッド ID の thread_settings_applied を書く。
// 印より前（写した親の行）の編集は入れない。subagent_history_start_ordinal のあるものは ordinal で分ける。
func TestCodeEditsCodexFork(t *testing.T) {
	patch := func(ts, id, file string, extra string) string {
		return `{"timestamp":"` + ts + `",` + extra + `"type":"response_item","payload":{"type":"custom_tool_call","name":"apply_patch","call_id":"` + id + `","input":"*** Begin Patch\n*** Add File: ` + file + `\n+x\n*** End Patch"}}`
	}
	t.Run("marker", func(t *testing.T) {
		p := writeJSONL(t, strings.Join([]string{
			`{"timestamp":"2026-11-30T01:00:00.000Z","type":"session_meta","payload":{"id":"thr-fork","timestamp":"2026-11-30T01:00:00.000Z","forked_from_id":"thr-parent","cwd":"/w"}}`,
			`{"timestamp":"2026-11-30T01:00:00.000Z","type":"session_meta","payload":{"id":"thr-parent","timestamp":"2026-11-30T00:00:00.000Z","cwd":"/w"}}`,
			patch("2026-11-30T01:00:00.010Z", "a", "parent.go", ""),
			`{"timestamp":"2026-11-30T01:00:00.020Z","type":"event_msg","payload":{"type":"thread_settings_applied","thread_id":"thr-fork","thread_settings":{"model":"gpt-6-sol"}}}`,
			patch("2026-11-30T01:01:00.000Z", "b", "fork.go", ""),
		}, "\n")+"\n")
		es, _, err := CodeEdits(p)
		if err != nil || len(es) != 1 || es[0].File != "fork.go" {
			t.Errorf("edits = %+v, %v, want only fork.go", es, err)
		}
	})
	t.Run("ordinal", func(t *testing.T) {
		p := writeJSONL(t, strings.Join([]string{
			`{"timestamp":"2026-11-30T01:00:00.000Z","ordinal":0,"type":"session_meta","payload":{"id":"thr-sub","timestamp":"2026-11-30T01:00:00.000Z","subagent_history_start_ordinal":2,"source":{"subagent":{"thread_spawn":{"parent_thread_id":"thr-parent"}}},"cwd":"/w"}}`,
			patch("2026-11-30T01:00:00.010Z", "a", "parent.go", `"ordinal":1,`),
			patch("2026-11-30T01:01:00.000Z", "b", "sub.go", `"ordinal":2,`),
		}, "\n")+"\n")
		es, _, err := CodeEdits(p)
		if err != nil || len(es) != 1 || es[0].File != "sub.go" {
			t.Errorf("edits = %+v, %v, want only sub.go", es, err)
		}
	})
}
