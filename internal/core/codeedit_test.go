package core

import (
	"fmt"
	"strings"
	"testing"
)

// 編集のツールごとに、差分の行（先頭の 1 文字が種類）と、足した・消した行の数を読む。
func TestEditDiff(t *testing.T) {
	for _, c := range []struct {
		name     string
		args     map[string]any
		file     string
		lines    string // | でつないだ Lines（nil を返すときは ""）
		add, del int
	}{
		{"Edit", map[string]any{"file_path": "/w/a.go", "old_string": "a\nb\nc", "new_string": "a\nB\nc"}, "/w/a.go", " a|-b|+B| c", 1, 1},
		{"Edit", map[string]any{"file_path": "/w/a.go", "old_string": "x := 1\ny", "new_string": "x := 1\ny"}, "", "", 0, 0}, // 変えていない
		{"Edit", map[string]any{"file_path": "/w/a.go", "old_string": "", "new_string": ""}, "", "", 0, 0},
		{"MultiEdit", map[string]any{"file_path": "/w/m.go", "edits": []any{
			map[string]any{"old_string": "x", "new_string": "y"},
			map[string]any{"old_string": "p", "new_string": "q\nr"},
		}}, "/w/m.go", "-x|+y|@|-p|+q|+r", 3, 2},
		{"MultiEdit", map[string]any{"file_path": "/w/m.go", "edits": []any{map[string]any{"old_string": "x", "new_string": "x"}}}, "", "", 0, 0},
		{"Write", map[string]any{"file_path": "/w/w.go", "content": "1\n2\n"}, "/w/w.go", "+1|+2", 2, 0},
		{"NotebookEdit", map[string]any{"file_path": "/w/n.ipynb", "new_source": "print(1)"}, "/w/n.ipynb", "+print(1)", 1, 0},
		{"fs_write", map[string]any{"path": "c.go", "command": "create", "file_text": "package c\n"}, "c.go", "+package c", 1, 0},
		{"fs_write", map[string]any{"path": "c.go", "command": "str_replace", "old_str": "1", "new_str": "2"}, "c.go", "-1|+2", 1, 1},
		{"fs_write", map[string]any{"path": "c.go", "command": "insert", "insert_line": 3.0, "new_str": "x\ny"}, "c.go", "+x|+y", 2, 0},
		{"fs_write", map[string]any{"path": "c.go", "command": "append", "new_str": "z"}, "c.go", "+z", 1, 0},
		{"fs_write", map[string]any{"path": "c.go", "command": "rm"}, "", "", 0, 0},
		{"fsWrite", map[string]any{"path": "k.ts", "text": "a"}, "k.ts", "+a", 1, 0},
		{"fsAppend", map[string]any{"path": "k.ts", "text": "b"}, "k.ts", "+b", 1, 0},
		{"strReplace", map[string]any{"path": "k.ts", "oldStr": "a\nb", "newStr": "a"}, "k.ts", " a|-b", 0, 1},
		{"strReplace", map[string]any{"targetFile": "k.ts", "oldStr": "a", "newStr": "b"}, "k.ts", "-a|+b", 1, 1},
		{"Edit", map[string]any{"old_string": "a", "new_string": "b"}, "", "", 0, 0}, // ファイルがわからない
		{"Read", map[string]any{"file_path": "x"}, "", "", 0, 0},
	} {
		e := EditDiff(c.name, c.args)
		if c.lines == "" {
			if e != nil {
				t.Errorf("EditDiff(%s, %v) = %+v, want nil", c.name, c.args, e)
			}
			continue
		}
		if e == nil {
			t.Errorf("EditDiff(%s, %v) = nil", c.name, c.args)
			continue
		}
		if e.File != c.file || e.Tool != c.name || strings.Join(e.Lines, "|") != c.lines || e.Added != c.add || e.Removed != c.del {
			t.Errorf("EditDiff(%s, %v) = %+v, want file %s lines %q +%d -%d", c.name, c.args, e, c.file, c.lines, c.add, c.del)
		}
	}
}

// 長い編集は diffMaxLines 行までを返し、残りは More に数える（足した行の数には入れる）。長い 1 行は切る。
func TestEditDiffLimits(t *testing.T) {
	n := diffMaxLines + 25
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	e := EditDiff("Write", map[string]any{"file_path": "big.txt", "content": b.String()})
	if e == nil || len(e.Lines) != diffMaxLines || e.More != 25 || e.Added != n {
		t.Fatalf("Write of %d lines = lines %d, more %d, added %d", n, len(e.Lines), e.More, e.Added)
	}
	e = EditDiff("Write", map[string]any{"file_path": "min.js", "content": strings.Repeat("x", diffMaxRunes*3)})
	if e == nil || len([]rune(e.Lines[0])) > diffMaxRunes+2 {
		t.Errorf("long line not cut: %d runes", len([]rune(e.Lines[0])))
	}
}

// apply_patch のパッチを、ファイルごとの差分に分ける。移したファイルは移した先の名前、消したファイルは印だけ。
// Update File の中の「 」で始まる行は、*** で始まっていても中身の行（見出しにしない）。
func TestPatchDiff(t *testing.T) {
	render := func(es []*CodeEdit) string {
		var out []string
		for _, e := range es {
			out = append(out, fmt.Sprintf("%s +%d -%d [%s]", e.File, e.Added, e.Removed, strings.Join(e.Lines, "|")))
		}
		return strings.Join(out, "\n")
	}
	for _, c := range []struct{ name, patch, want string }{
		{"add and update", "*** Begin Patch\n*** Add File: new.go\n+package x\n*** Update File: a.go\n@@ func f\n ctx\n-old\n+new\n*** End Patch",
			"new.go +1 -0 [+package x]\na.go +1 -1 [@func f| ctx|-old|+new]"},
		{"move", "*** Begin Patch\n*** Update File: old/b.go\n*** Move to: new/b.go\n@@\n-x\n+y\n*** End Patch",
			"new/b.go +1 -1 [@|-x|+y]"},
		{"delete", "*** Begin Patch\n*** Delete File: gone.go\n*** End Patch",
			"gone.go +0 -0 [@deleted]"},
		{"context line that looks like a header", "*** Begin Patch\n*** Update File: doc.md\n@@\n ***\n *** Update File: x\n-a\n+b\n*** End of File\n*** End Patch",
			"doc.md +1 -1 [@| ***| *** Update File: x|-a|+b]"},
		{"added line that looks like a header", "*** Begin Patch\n*** Add File: notes.md\n+*** Update File: y\n*** End Patch",
			"notes.md +1 -0 [+*** Update File: y]"},
		{"indented headers outside an update", "*** Begin Patch\n  *** Add File: z.go\n+z\n*** End Patch",
			"z.go +1 -0 [+z]"},
		{"no patch", "just text", ""},
	} {
		if got := render(PatchDiff(c.patch)); got != c.want {
			t.Errorf("%s: PatchDiff =\n%s\nwant\n%s", c.name, got, c.want)
		}
	}
}
