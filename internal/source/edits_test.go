package source

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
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

// Codex の編集の呼び出しの形（function_call の apply_patch・shell、local_shell_call）と、結果が失敗のときの印。
func TestCodeEditsCodexCalls(t *testing.T) {
	const patch = `*** Begin Patch\n*** Update File: g.go\n@@\n-old\n+new\n*** End Patch`
	args := func(v any) string {
		b, _ := json.Marshal(v)
		s, _ := json.Marshal(string(b))
		return string(s)
	}
	call := func(typ, id, extra string) string {
		return `{"type":"response_item","timestamp":"2026-11-30T01:00:00Z","payload":{"type":"` + typ + `","call_id":"` + id + `",` + extra + `}}` + "\n"
	}
	output := func(typ, id, out string) string {
		return `{"type":"response_item","timestamp":"2026-11-30T01:00:01Z","payload":{"type":"` + typ + `","call_id":"` + id + `","output":` + out + `}}` + "\n"
	}
	cases := []struct {
		name, body string
		failed     bool
	}{
		{"function_call apply_patch", call("function_call", "f1", `"name":"apply_patch","arguments":`+args(map[string]any{"input": "*** Begin Patch\n*** Update File: g.go\n@@\n-old\n+new\n*** End Patch"})), false},
		{"function_call shell", call("function_call", "f2", `"name":"shell","arguments":`+args(map[string]any{"command": []string{"apply_patch", "*** Begin Patch\n*** Update File: g.go\n@@\n-old\n+new\n*** End Patch"}})), false},
		{"local_shell_call", call("local_shell_call", "l1", `"action":{"type":"exec","command":["bash","-lc","apply_patch <<'EOF'\n`+patch+`\nEOF"]}`), false},
		{"failed exit code", call("function_call", "f3", `"name":"apply_patch","arguments":`+args(map[string]any{"input": "*** Begin Patch\n*** Update File: g.go\n@@\n-old\n+new\n*** End Patch"})) +
			output("function_call_output", "f3", `"Exit code: 1\nWall time: 0.1 seconds\nOutput:\nerror: patch does not apply"`), true},
		{"failed success false", call("local_shell_call", "l2", `"action":{"type":"exec","command":["bash","-lc","apply_patch <<'EOF'\n`+patch+`\nEOF"]}`) +
			output("function_call_output", "l2", `{"content":"failed","success":false}`), true},
		{"declined custom tool", call("custom_tool_call", "c1", `"name":"apply_patch","input":"`+patch+`"`) +
			output("custom_tool_call_output", "c1", `"patch rejected by user"`), true},
		{"succeeded", call("custom_tool_call", "c2", `"name":"apply_patch","input":"`+patch+`"`) +
			output("custom_tool_call_output", "c2", `"Exit code: 0\nOutput:\nSuccess. Updated the following files:\nM g.go"`), false},
		{"output of another call", call("custom_tool_call", "c3", `"name":"apply_patch","input":"`+patch+`"`) +
			output("custom_tool_call_output", "other", `"patch rejected by user"`), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			es, cut, err := CodeEdits(writeJSONL(t, c.body))
			if err != nil || cut || len(es) != 1 {
				t.Fatalf("CodeEdits = %+v, %v, %v", es, cut, err)
			}
			if e := es[0]; e.File != "g.go" || strings.Join(e.Lines, "|") != "@|-old|+new" || e.Failed != c.failed || e.T != 1796000400 {
				t.Errorf("edit = %+v, want g.go @|-old|+new failed %v", e, c.failed)
			}
		})
	}
	// 編集でない呼び出し（ふつうのシェル）は入れない
	if es, _, _ := CodeEdits(writeJSONL(t, call("function_call", "x", `"name":"shell","arguments":`+args(map[string]any{"command": []string{"ls"}})))); len(es) != 0 {
		t.Errorf("non-edit call = %+v", es)
	}
}

// v1 の conversations の表（フォルダごとの行、会話 ID は中身）。中身の conversation_id（なければ key）で探し、
// 同じ会話の行が 2 つあれば新しく保存した行（rowid の大きいもの）を使う。読めない行は飛ばす。
func TestCodeEditsSQLiteV1(t *testing.T) {
	conv := func(id, path string) string {
		v := map[string]any{"history": []any{map[string]any{
			"user":      map[string]any{"timestamp": "2026-11-30T01:00:00Z", "content": map[string]any{"Prompt": map[string]any{"prompt": "作って"}}},
			"assistant": map[string]any{"ToolUse": map[string]any{"tool_uses": []any{map[string]any{"id": "u", "name": "fs_write", "args": map[string]any{"command": "create", "path": path, "file_text": "x\n"}}}}}}}}
		if id != "" {
			v["conversation_id"] = id
		}
		b, _ := json.Marshal(v)
		return string(b)
	}
	path := filepath.Join(t.TempDir(), "data.sqlite3")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`CREATE TABLE conversations (key TEXT, value TEXT)`} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for _, r := range [][2]any{
		{"/w/a", conv("conv-a", "old.go")},
		{"/w/b", conv("conv-b", "b.go")},
		{"/w/a", conv("conv-a", "new.go")}, // 同じ会話を後で保存した行
		{"conv-k", conv("", "k.go")},       // 中身に会話 ID のない古い行は key
		{nil, conv("conv-n", "n.go")},      // key が NULL の行は読めないので飛ばす
		{"/w/bad", "not json"},
	} {
		if _, err := db.Exec(`INSERT INTO conversations VALUES (?, ?)`, r[0], r[1]); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	for id, want := range map[string]string{"conv-a": "new.go", "conv-b": "b.go", "conv-k": "k.go"} {
		es, cut, err := CodeEditsSQLite(path, id)
		if err != nil || cut || len(es) != 1 || es[0].File != want {
			t.Errorf("%s: CodeEditsSQLite = %+v, %v, %v, want %s", id, es, cut, err, want)
		}
	}
	for _, id := range []string{"conv-n", "conv-x", "/w/bad"} {
		if _, _, err := CodeEditsSQLite(path, id); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s: err = %v, want ErrNotExist", id, err)
		}
	}
}

// v1 の表を読む途中でデータベースが壊れていたら（rows.Err）、その誤りを返す（会話が「ない」ことにしない）。
func TestCodeEditsSQLiteV1ReadError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.sqlite3")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA page_size = 4096`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE conversations (key TEXT, value TEXT)`); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 400; i++ {
		if _, err := db.Exec(`INSERT INTO conversations VALUES (?, ?)`, fmt.Sprintf("/w/%d", i), `{"conversation_id":"c`+strings.Repeat("x", 900)+`"}`); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	// 表の葉のページのうち、前のほう（rowid の小さい、最後に読むところ）を壊す
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt([]byte(strings.Repeat("\xff", 4096)), 4*4096); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if _, _, err := CodeEditsSQLite(path, "conv-x"); err == nil || errors.Is(err, os.ErrNotExist) {
		t.Errorf("err = %v, want a read error", err)
	}
}
