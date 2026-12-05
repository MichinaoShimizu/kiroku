package source

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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
