package source

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/MichinaoShimizu/kiroku/internal/core"
)

// 1 回ごとは上限内でも、大きな編集がたくさんある履歴（400 行 × 400 文字の < を 300 回書く）で、
// /edits の応答（JSON）が MaxCodeEditBytes を超えない。超える分は捨てて cut を返す。ファイル名も長さを切る。
func TestCodeEditsTotalCap(t *testing.T) {
	line := strings.Repeat("<", 400)
	content := strings.Repeat(line+"\n", 400)
	longName := "/w/" + strings.Repeat("n", 100000)
	var b strings.Builder
	for i := range 300 {
		name := fmt.Sprintf("/w/f%d.go", i)
		if i == 0 {
			name = longName
		}
		in, _ := json.Marshal(map[string]any{"file_path": name, "content": content})
		fmt.Fprintf(&b, `{"type":"assistant","timestamp":"2026-11-30T01:00:00Z","message":{"content":[{"type":"tool_use","id":"t%d","name":"Write","input":%s}]}}`+"\n", i, in)
	}
	check := func(t *testing.T, es []core.CodeEdit, cut bool, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		if !cut {
			t.Error("cut = false for edits over the size cap")
		}
		if len(es) == 0 {
			t.Fatal("no edits")
		}
		out, _ := json.Marshal(struct {
			Edits []core.CodeEdit `json:"edits"`
			Cut   bool            `json:"cut,omitempty"`
		}{es, cut})
		if len(out) > MaxCodeEditBytes+1024 {
			t.Errorf("response of %d bytes for %d edits, over the cap of %d", len(out), len(es), MaxCodeEditBytes)
		}
		if n := utf8.RuneCountInString(es[0].File); n > core.EditFileMax {
			t.Errorf("file name of %d characters", n)
		}
	}
	t.Run("JSONL", func(t *testing.T) {
		es, cut, err := CodeEdits(writeJSONL(t, b.String()))
		check(t, es, cut, err)
	})
	t.Run("SQLite", func(t *testing.T) {
		var hist []any
		for i := range 300 {
			name := fmt.Sprintf("f%d.go", i)
			if i == 0 {
				name = longName
			}
			hist = append(hist, map[string]any{
				"user":      map[string]any{"timestamp": "2026-11-30T01:00:00Z", "content": map[string]any{"Prompt": map[string]any{"prompt": "p"}}},
				"assistant": map[string]any{"ToolUse": map[string]any{"tool_uses": []any{map[string]any{"id": fmt.Sprint("u", i), "name": "fs_write", "args": map[string]any{"command": "create", "path": name, "file_text": content}}}}},
			})
		}
		es, cut, err := CodeEditsSQLite(qHistoryDB(t, hist), "conv-x")
		check(t, es, cut, err)
	})
}

// JSONSize は、encoding/json が書く大きさより小さくならない（エスケープで増える文字も数える）。
func TestCodeEditJSONSize(t *testing.T) {
	e := core.CodeEdit{File: "a<b>&\"\\\x01 é", Tool: "Write", Lines: []string{"+<<>>&&", "-\x1b[31m\t\"x\"", "+\xff\xfe", " 日本語"}, Added: 2, Removed: 1, More: 3, Failed: true, T: 1796000400.123}
	b, _ := json.Marshal(e)
	if got := e.JSONSize(); got < len(b) {
		t.Errorf("JSONSize = %d, encoded %d bytes", got, len(b))
	}
}
