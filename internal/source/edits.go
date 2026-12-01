package source

import (
	"encoding/json"
	"strings"

	"github.com/MichinaoShimizu/kiroku/internal/core"
)

// MaxCodeEdits は、1 つのセッションから返す編集の数の上限（大きな会話で応答がふくらまないように）。
const MaxCodeEdits = 2000

// CodeEdits は、1 つのセッションの履歴ファイル（Claude Code・Codex の JSONL。.zst も）から、AI が編集のツールで
// ファイルを変えた差分を、書いた順に読む（kiroku serve の /edits。押したときだけ読み、覚えておかない）。
// サブエージェントの会話（Claude Code の isSidechain）は親の流れに置けないので入れない。
// 上限を超えた分は捨て、捨てたかを返す。
func CodeEdits(path string) (edits []core.CodeEdit, cut bool, err error) {
	byID := map[string][]int{} // ツール呼び出しの ID → edits の番号（結果が失敗なら印を付ける）
	push := func(id string, t float64, es ...*core.CodeEdit) {
		for _, e := range es {
			if e == nil {
				continue
			}
			if len(edits) >= MaxCodeEdits {
				cut = true
				return
			}
			e.T = t
			if id != "" {
				byID[id] = append(byID[id], len(edits))
			}
			edits = append(edits, *e)
		}
	}
	failed := func(id string) {
		for _, i := range byID[id] {
			edits[i].Failed = true
		}
	}
	err = core.ReadJSONL(path, func(e core.Obj) {
		t, _ := core.ParseTS(e["timestamp"])
		if side, _ := e["isSidechain"].(bool); side {
			return
		}
		switch core.Str(e["type"]) {
		case "assistant": // Claude Code
			for _, b := range core.List(core.Map(e["message"])["content"]) {
				bm := core.Map(b)
				if core.Str(bm["type"]) == "tool_use" {
					push(core.Str(bm["id"]), t, core.EditDiff(core.Str(bm["name"]), bm["input"]))
				}
			}
		case "user": // Claude Code のツールの結果
			for _, b := range core.List(core.Map(e["message"])["content"]) {
				bm := core.Map(b)
				if bad, _ := bm["is_error"].(bool); bad && core.Str(bm["type"]) == "tool_result" {
					failed(core.Str(bm["tool_use_id"]))
				}
			}
		case "response_item": // Codex
			p := core.Map(e["payload"])
			id := core.Str(p["call_id"])
			switch core.Str(p["type"]) {
			case "function_call":
				var args any
				json.Unmarshal([]byte(core.Str(p["arguments"])), &args)
				push(id, t, core.PatchDiff(codexPatchText(core.Str(p["name"]), args))...)
			case "custom_tool_call":
				push(id, t, core.PatchDiff(codexPatchText(core.Str(p["name"]), core.Str(p["input"])))...)
			case "local_shell_call":
				push(id, t, core.PatchDiff(codexPatchText("local_shell", core.Map(p["action"])))...)
			case "function_call_output", "custom_tool_call_output":
				if _, ok := codexCallOutput(p["output"]); !ok {
					failed(id)
				}
			}
		}
	})
	return edits, cut, err
}

// codeEditFile は、CodeEdits が読める履歴ファイルか（JSONL。SQLite や Kiro の .json は読まない）。
func CodeEditFile(path string) bool {
	return strings.HasSuffix(path, ".jsonl") || strings.HasSuffix(path, ".jsonl.zst")
}
