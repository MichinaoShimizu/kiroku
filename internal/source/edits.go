package source

import (
	"database/sql"
	"encoding/json"
	"os"
	"strings"

	"github.com/MichinaoShimizu/kiroku/internal/core"
)

// MaxCodeEdits は、1 つのセッションから返す編集の数の上限（大きな会話で応答がふくらまないように）。
const MaxCodeEdits = 2000

// MaxCodeEditBytes は、1 つのセッションから返す差分の大きさ（JSON にしたときの目安、core.CodeEdit.JSONSize の合計）の上限。
// 1 回の編集は 400 行 × 400 文字までだが、それが MaxCodeEdits 回あると数百 MB になるので、作りながら数えて止める。
const MaxCodeEditBytes = 8 << 20

// CodeEdits は、1 つのセッションの履歴ファイル（Claude Code・Codex の JSONL。.zst も）から、AI が編集のツールで
// ファイルを変えた差分を、書いた順に読む（kiroku serve の /edits。押したときだけ読み、覚えておかない）。
// サブエージェントの会話（Claude Code の isSidechain）は親の流れに置けないので入れない。
// 上限を超えた分は捨て、捨てたかを返す。
func CodeEdits(path string) (edits []core.CodeEdit, cut bool, err error) {
	byID := map[string][]int{} // ツール呼び出しの ID → edits の番号（結果が失敗なら印を付ける）
	size := 0
	push := func(id string, t float64, es ...*core.CodeEdit) {
		for _, e := range es {
			if e == nil {
				continue
			}
			n := e.JSONSize()
			if cut || len(edits) >= MaxCodeEdits || size+n > MaxCodeEditBytes {
				cut = true
				return
			}
			size += n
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
	last := 0.0 // 時刻のない行（Kiro CLI V2 の応答）は、直前の時刻（その回の依頼）に置く
	err = core.ReadJSONL(path, func(e core.Obj) {
		t, ok := core.ParseTS(e["timestamp"])
		if !ok {
			t, ok = core.ParseTS(core.Get(e, "data", "meta", "timestamp"))
		}
		if ok && t > 0 {
			last = t
		} else {
			t = last
		}
		if side, _ := e["isSidechain"].(bool); side {
			return
		}
		switch core.Str(e["kind"]) { // Kiro CLI (V2): {kind, data}
		case "AssistantMessage":
			for _, c := range core.List(core.Get(e, "data", "content")) {
				if cm := core.Map(c); core.Str(cm["kind"]) == "toolUse" {
					d := core.Map(cm["data"])
					push(core.Str(d["id"]), t, core.EditDiff(core.Str(d["name"]), d["input"]))
				}
			}
			return
		case "ToolResults":
			rs := core.Get(e, "data", "results") // 並びか、呼び出しの ID → 結果
			for k, r := range core.Map(rs) {
				if st := core.Str(core.Map(r)["status"]); st == "Error" || st == "error" {
					failed(k)
				}
			}
			for _, r := range core.List(rs) {
				rm := core.Map(r)
				if st := core.Str(rm["status"]); st == "Error" || st == "error" {
					failed(firstNonEmpty(core.Str(rm["tool_use_id"]), core.Str(rm["toolUseId"])))
				}
			}
			return
		}
		if p := core.Map(e["payload"]); p != nil && e["type"] == nil { // Kiro IDE / CLI (V3): {timestamp, payload: {type, …}}
			switch core.Str(p["type"]) {
			case "tool_call":
				push(core.Str(p["toolCallId"]), t, core.EditDiff(core.Str(p["toolName"]), p["args"]))
			case "tool_result":
				if core.Falsy(p["success"]) {
					failed(core.Str(p["toolCallId"]))
				}
			}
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

// CodeEditFile は、CodeEdits が読める履歴ファイルか（JSONL。SQLite は CodeEditsSQLite）。
func CodeEditFile(path string) bool {
	return strings.HasSuffix(path, ".jsonl") || strings.HasSuffix(path, ".jsonl.zst")
}

// CodeEditsSQLite は、Kiro CLI（SQLite）の data.sqlite3 から、会話 id の 1 つだけを読み、編集の差分を返す（CodeEdits と同じ）。
// 会話 ID は SQL の引数として渡し、文に埋め込まない。読み取り専用で開く（QStore.Load と同じ）。
// 時刻は QStore.Load と同じく、依頼の時刻か、なければ送った時刻、それもなければ直前の時刻。
func CodeEditsSQLite(dbPath, id string) (edits []core.CodeEdit, cut bool, err error) {
	if id == "" {
		return nil, false, nil
	}
	st, err := os.Stat(dbPath)
	if err != nil {
		return nil, false, err
	}
	if !st.Mode().IsRegular() {
		return nil, false, core.ErrNotRegular
	}
	db, err := sql.Open("sqlite", sqliteDSN(dbPath))
	if err != nil {
		return nil, false, err
	}
	defer db.Close()
	value := ""
	if has(db, "conversations_v2") {
		_ = db.QueryRow(`SELECT value FROM conversations_v2 WHERE conversation_id = ? ORDER BY updated_at DESC LIMIT 1`, id).Scan(&value)
	}
	if value == "" && has(db, "conversations") { // 古い表はフォルダごとの行で、会話 ID は中身にある。Load と同じく新しく保存した行から
		r, err := db.Query(`SELECT key, value FROM conversations ORDER BY rowid DESC`)
		if err != nil {
			return nil, false, err
		}
		for r.Next() {
			var key, v string
			if r.Scan(&key, &v) != nil {
				continue
			}
			var conv any
			if json.Unmarshal([]byte(v), &conv) == nil && firstNonEmpty(core.Str(core.Map(conv)["conversation_id"]), key) == id {
				value = v
				break
			}
		}
		r.Close()
	}
	if value == "" {
		return nil, false, os.ErrNotExist
	}
	var v any
	if err := json.Unmarshal([]byte(value), &v); err != nil {
		return nil, false, err
	}
	byID := map[string][]int{}
	last := 0.0
	size := 0
	for _, h := range core.List(core.Map(v)["history"]) {
		user, asst, meta := historyEntry(h)
		t := ts(user["timestamp"])
		if t == nil {
			t = ts(meta["request_start_timestamp_ms"])
		}
		if t != nil {
			last = *t
		}
		for _, r := range core.List(core.Get(core.Map(user["content"]), "ToolUseResults", "tool_use_results")) {
			rm := core.Map(r)
			if core.Str(rm["status"]) == "Error" {
				for _, i := range byID[core.Str(rm["tool_use_id"])] {
					edits[i].Failed = true
				}
			}
		}
		for _, u := range core.List(core.Get(asst, "ToolUse", "tool_uses")) {
			um := core.Map(u)
			e := core.EditDiff(firstNonEmpty(core.Str(um["name"]), core.Str(um["orig_name"])), um["args"])
			if e == nil {
				continue
			}
			n := e.JSONSize()
			if len(edits) >= MaxCodeEdits || size+n > MaxCodeEditBytes {
				return edits, true, nil
			}
			size += n
			e.T = last
			byID[core.Str(um["id"])] = append(byID[core.Str(um["id"])], len(edits))
			edits = append(edits, *e)
		}
	}
	return edits, false, nil
}

// SQLiteHistory は、history が Kiro CLI（SQLite）のデータベースか（CodeEditsSQLite で読む）。
func SQLiteHistory(path string) bool {
	return strings.HasSuffix(path, ".sqlite3") || strings.HasSuffix(path, ".sqlite") || strings.HasSuffix(path, ".db")
}
