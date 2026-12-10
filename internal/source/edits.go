package source

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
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
// 別の会話から写した行（Claude Code の /branch・--fork-session、Codex のフォーク・サブエージェントが写した親の履歴）は、
// セッションを読むとき（LoadUnit）と同じ分け方で除き、そのセッション自身の編集だけを返す。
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
	stem := stemOf(path)
	claudeCopies := newEditOrigins(path)
	cf := newEditCodexFile(path) // Codex: 親から写した行を見分ける（LoadUnit と同じ）
	codex := func(e core.Obj) {
		if core.Str(e["type"]) != "response_item" {
			return
		}
		t, _ := core.ParseTS(e["timestamp"])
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
	err = core.ReadJSONL(path, func(e core.Obj) {
		if typ := core.Str(e["type"]); codexKinds[typ] { // Codex
			if typ == "session_meta" {
				cf.meta(e)
			} else {
				cf.own(e, codex)
			}
			return
		}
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
		if claudeCopies.copied(e, stem) { // Claude Code: 元の会話にある行の写し（元の会話の編集）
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
		}
	})
	cf.flush(codex)
	return edits, cut, err
}

// editOrigins は、CodeEdits が Claude Code の写した行を見分けるための originCheck（Claude.LoadUnit と同じ突き合わせ）。
// 元の会話のファイルは、同じフォルダの <ID>.jsonl と <ID>.jsonl.zst（kiroku archive のコピー）だけを探す
// （CodeEdits はファイル 1 つから読むので、Units の一覧はない）。元の会話がない・読めない・その行がないときは数える。
// 押すたびに読み、読んだものを覚えておかないので、元の会話のファイルは合わせて maxEditOriginBytes までしか読まない
// （使い切ったら、残りの元の会話はないものとして数える）。シンボリックリンクはたどらない（ふつうのファイルだけ。
// 履歴の場所の外を指すリンクの先を、写した行があるかどうかで確かめられないように）。
type editOrigins struct {
	dir   string
	o     claudeOrigins
	check *originCheck
}

// maxEditOriginBytes は、/edits を 1 回押したときに読む元の会話のファイルの合計（.zst はほどいたあと。テストで小さくする）。
var maxEditOriginBytes = int64(64 << 20)

func newEditOrigins(path string) *editOrigins {
	eo := &editOrigins{dir: filepath.Dir(path)}
	eo.o.noLinks, eo.o.limited, eo.o.budget = true, true, maxEditOriginBytes
	eo.o.index = map[string][]string{}
	eo.check = &originCheck{o: &eo.o, sets: map[string][]map[uint64]struct{}{}, found: map[string]bool{}, stamps: map[string]string{}}
	return eo
}

// copied は、行 e（このファイルの会話は stem）が、元の会話にある行の写しか。
func (eo *editOrigins) copied(e core.Obj, stem string) bool {
	from := copiedFrom(e, stem) // sessionIDPattern に合う ID だけ（パスの記号を含まない）
	if from == "" {
		return false
	}
	eo.o.mu.Lock()
	if _, ok := eo.o.index[from]; !ok {
		var files []string
		for _, ext := range []string{".jsonl", ".jsonl.zst"} {
			// リンクでない、ふつうのファイルだけ。読む分を使い切ったら、ないものとする
			if f := filepath.Join(eo.dir, from+ext); eo.o.budget > 0 && isRegularNoLink(f) {
				files = append(files, f)
			}
		}
		eo.o.index[from] = files
	}
	eo.o.mu.Unlock()
	return eo.check.copied(e, stem)
}

// newEditCodexFile は、CodeEdits が Codex の写した行を見分ける codexFile。印（thread_settings_applied）を待つ間は、
// 使う行（codexEditLine）だけを置く（印のない大きなフォークで、ファイル全体をメモリに置かない）。
func newEditCodexFile(path string) *codexFile {
	return &codexFile{path: path, keep: codexEditLine}
}

// codexEditLine は、CodeEdits が Codex の行のうち使うもの（編集のツールの呼び出しと、その結果）か。
func codexEditLine(e core.Obj) bool {
	if core.Str(e["type"]) != "response_item" {
		return false
	}
	switch core.Str(core.Map(e["payload"])["type"]) {
	case "function_call", "custom_tool_call", "local_shell_call", "function_call_output", "custom_tool_call_output":
		return true
	}
	return false
}

// isRegularNoLink は、p がシンボリックリンクでない、ふつうのファイルか。
func isRegularNoLink(p string) bool {
	st, err := os.Lstat(p)
	return err == nil && st.Mode().IsRegular()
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
	// 読めないデータベース・表の形が違うなどの誤りは、そのまま返す（「会話がない」にしない）。行がないときだけ見つからない
	value := ""
	v2, err := has(db, "conversations_v2")
	if err != nil {
		return nil, false, err
	}
	if v2 {
		err := db.QueryRow(`SELECT value FROM conversations_v2 WHERE conversation_id = ? ORDER BY updated_at DESC LIMIT 1`, id).Scan(&value)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, false, err
		}
	}
	v1 := false
	if value == "" {
		if v1, err = has(db, "conversations"); err != nil {
			return nil, false, err
		}
	}
	if v1 { // 古い表はフォルダごとの行で、会話 ID は中身にある。Load と同じく新しく保存した行から
		r, err := db.Query(`SELECT key, value FROM conversations ORDER BY rowid DESC`)
		if err != nil {
			return nil, false, err
		}
		for r.Next() {
			var key, v string
			if r.Scan(&key, &v) != nil {
				continue // 読めない行は飛ばす（Load と同じ）
			}
			var conv any
			if json.Unmarshal([]byte(v), &conv) == nil && firstNonEmpty(core.Str(core.Map(conv)["conversation_id"]), key) == id {
				value = v
				break
			}
		}
		err = r.Err()
		r.Close()
		if err != nil {
			return nil, false, err
		}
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
