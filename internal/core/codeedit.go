package core

import (
	"strings"
	"unicode/utf8"
)

// CodeEdit は、AI が編集のツールでファイルを変えた 1 回分の差分（kiroku serve の /edits が、押したときに履歴から読んで返す）。
// Lines の行は先頭の 1 文字が種類: "+" 足した行、"-" 消した行、" " 前後で変わらない行、"@" 区切り（MultiEdit の 1 つずつ、パッチの @@）。
// 中身は履歴に残ったツールの引数そのもので、他人の書いたコードや文も入る。画面はテキストとしてだけ出す。
type CodeEdit struct {
	T       float64  `json:"t"`
	File    string   `json:"file"`
	Tool    string   `json:"tool"`
	Lines   []string `json:"lines"`
	Added   int      `json:"added"`
	Removed int      `json:"removed"`
	More    int      `json:"more,omitempty"`   // 長すぎて Lines に入れなかった行の数
	Failed  bool     `json:"failed,omitempty"` // ツールが失敗を返した（ファイルは変わっていないかもしれない）
}

const (
	diffMaxLines = 400 // 1 回の編集で返す行の上限（ファイルをまるごと書いたときなど）
	diffMaxRunes = 400 // 1 行の上限（長い 1 行の minified なファイルなど）
	diffContext  = 2   // 前後で変わらない行を、変わったところの前後に何行添えるか
	// EditFileMax はファイル名の上限（文字数）。履歴のツールの引数そのものなので、長い名前で応答をふくらませない。
	EditFileMax = 1024
)

// JSONSize は、e を JSON にしたときの大きさの目安（バイト）。エスケープで増える分（< > & と制御文字は \u00XX）も数えるので、
// 実際の大きさより小さくはならない。/edits が、作りながら応答全体の大きさを抑えるのに使う。
func (e *CodeEdit) JSONSize() int {
	n := 160 + jsonStringSize(e.File) + jsonStringSize(e.Tool) // 欄の名前と数
	for _, l := range e.Lines {
		n += jsonStringSize(l) + 1
	}
	return n
}

// jsonStringSize は、s を encoding/json が書く文字列（引用符を含む）の大きさ。
func jsonStringSize(s string) int {
	n := 2
	for i := 0; i < len(s); {
		r, w := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == utf8.RuneError && w == 1:
			n += 6 // \ufffd
		case r == '"' || r == '\\' || r == '\n' || r == '\r' || r == '\t':
			n += 2
		case r < 0x20 || r == '<' || r == '>' || r == '&' || r == '\u2028' || r == '\u2029':
			n += 6
		default:
			n += w
		}
		i += w
	}
	return n
}

// add は、上限までの行を足し、超えた分は More に数える。
func (e *CodeEdit) add(op byte, s string) {
	switch op {
	case '+':
		e.Added++
	case '-':
		e.Removed++
	}
	if len(e.Lines) >= diffMaxLines {
		e.More++
		return
	}
	e.Lines = append(e.Lines, string(op)+Runes(strings.TrimSuffix(s, "\r"), diffMaxRunes))
}

// hunk は、before を after に変えた差分を足す。前後で共通する先頭・末尾の行は、diffContext 行だけ添える（lineDiff と同じ目安）。
func (e *CodeEdit) hunk(before, after string) {
	a, b := lines(before), lines(after)
	p := 0
	for p < len(a) && p < len(b) && a[p] == b[p] {
		p++
	}
	q := 0
	for q < len(a)-p && q < len(b)-p && a[len(a)-1-q] == b[len(b)-1-q] {
		q++
	}
	for _, l := range a[max(0, p-diffContext):p] {
		e.add(' ', l)
	}
	for _, l := range a[p : len(a)-q] {
		e.add('-', l)
	}
	for _, l := range b[p : len(b)-q] {
		e.add('+', l)
	}
	for _, l := range a[len(a)-q : min(len(a), len(a)-q+diffContext)] {
		e.add(' ', l)
	}
}

// whole は、書いた中身をすべて足した行にする（ファイルをまるごと書いた・足した）。
func (e *CodeEdit) whole(s string) {
	for _, l := range lines(s) {
		e.add('+', l)
	}
}

// EditDiff は、編集のツール呼び出し 1 回の差分（EditLines と同じツール）。中身が引数にない・編集のツールでなければ nil。
func EditDiff(name string, args any) *CodeEdit {
	if !editTools[name] {
		return nil
	}
	in := Map(args)
	fp := Str(in["file_path"])
	if fp == "" {
		fp = Str(in["path"])
	}
	if fp == "" {
		fp = Str(in["targetFile"])
	}
	if fp == "" {
		return nil
	}
	e := &CodeEdit{File: Runes(fp, EditFileMax), Tool: name}
	switch name {
	case "Edit":
		e.hunk(Str(in["old_string"]), Str(in["new_string"]))
	case "MultiEdit":
		for i, x := range List(in["edits"]) {
			if i > 0 {
				e.add('@', "")
			}
			xm := Map(x)
			e.hunk(Str(xm["old_string"]), Str(xm["new_string"]))
		}
	case "Write":
		e.whole(Str(in["content"]))
	case "NotebookEdit":
		e.whole(Str(in["new_source"]))
	case "fs_write":
		switch Str(in["command"]) {
		case "create":
			e.whole(Str(in["file_text"]))
		case "str_replace":
			e.hunk(Str(in["old_str"]), Str(in["new_str"]))
		case "insert", "append":
			e.whole(Str(in["new_str"]))
		}
	case "fsWrite", "fsAppend":
		e.whole(Str(in["text"]))
	case "strReplace":
		e.hunk(Str(in["oldStr"]), Str(in["newStr"]))
	}
	if e.Added == 0 && e.Removed == 0 { // 何も変えていない（old_string と new_string が同じ・中身が空）
		return nil
	}
	return e
}

// PatchHeader は、apply_patch のパッチの行 l が見出し（*** で始まる行）でありうるかを返す。update は、今の
// ファイルが Update File のものか。「+」「-」で始まる行と、Update File の中の「 」で始まる行は中身の行
// （Codex の apply-patch の streaming_parser.rs も、Update File の中では行の頭を削らずに見出しを探す）。
// それ以外は、字下げされていても見出しとして読む（シェルのヒアドキュメントの中など）。
// PatchDiff・PatchLines と Codex の読み取り（変えたファイルの名前）が、同じ決まりで見出しを読むためのもの。
func PatchHeader(l string, update bool) bool {
	return l == "" || l[0] != '+' && l[0] != '-' && (l[0] != ' ' || !update)
}

// PatchDiff は、apply_patch のパッチ（*** Begin Patch 形式）を、ファイルごとの差分に分ける（Codex）。
// 見出しは、字下げされていても読む（シェルのヒアドキュメントの中など）。ただし「+」「-」で始まる行と、
// Update File の中の「 」で始まる行は、中身の行（Codex の apply-patch の streaming_parser.rs も、Update File の中では
// 行の頭を削らずに見出しを探す）。移したファイルは、移した先の名前にする。
func PatchDiff(patch string) []*CodeEdit {
	if !strings.Contains(patch, "*** Begin Patch") {
		return nil
	}
	var out []*CodeEdit
	var cur *CodeEdit
	update := false // cur が Update File のもの
	for _, l := range strings.Split(patch, "\n") {
		l = strings.TrimSuffix(l, "\r")
		h := strings.TrimSpace(l)
		header := PatchHeader(l, update)
		switch {
		case header && (strings.HasPrefix(h, "*** Add File: ") || strings.HasPrefix(h, "*** Update File: ") || strings.HasPrefix(h, "*** Delete File: ")):
			cur = &CodeEdit{File: Runes(strings.TrimSpace(h[strings.Index(h, ": ")+2:]), EditFileMax), Tool: "apply_patch"}
			update = strings.HasPrefix(h, "*** Update File: ")
			if strings.HasPrefix(h, "*** Delete File: ") {
				cur.add('@', "deleted")
			}
			out = append(out, cur)
		case header && strings.HasPrefix(h, "*** Move to: "):
			if to := strings.TrimSpace(strings.TrimPrefix(h, "*** Move to: ")); cur != nil && to != "" {
				cur.File = Runes(to, EditFileMax)
			}
		case header && strings.HasPrefix(h, "***"):
		case cur == nil:
		case strings.HasPrefix(l, "@@"):
			cur.add('@', strings.TrimSpace(strings.TrimPrefix(l, "@@")))
		case strings.HasPrefix(l, "+"), strings.HasPrefix(l, "-"), strings.HasPrefix(l, " "):
			cur.add(l[0], l[1:])
		}
	}
	return out
}
