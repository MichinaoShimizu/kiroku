package cli

import (
	"bytes"
	"encoding/gob"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/MichinaoShimizu/kiroku/internal/source"
)

// logLines は logf の代わりに、書いたものを集める（裏で書くときにも呼ばれるので、ロックする）。
type logLines struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *logLines) logf(f string, a ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	fmt.Fprintf(&l.b, f, a...)
}

func (l *logLines) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// saveOnce は、srcs を読んで dir に残す。
func saveOnce(t *testing.T, dir string, srcs []source.Source, want map[string]bool) {
	t.Helper()
	c := newLoadCache()
	c.disk = openDiskCache(dir, 15, "", nil, t.Logf)
	if c.disk == nil {
		t.Fatal("no disk cache")
	}
	collectCached(srcs, want, 15, c)
	c.saveToDisk()
	c.disk.wait()
	if _, err := os.Stat(filepath.Join(dir, diskCacheFile)); err != nil {
		t.Fatal(err)
	}
}

// gob がエラー文に引用するファイルの中の型の名前（ESC・BEL）は、端末にそのまま出さない。
// 書けない・消せないときのエラーにある場所（KIROKU_CACHE_DIR から来る）も同じ。
func TestDiskCacheLogIsTerminalSafe(t *testing.T) {
	quietLog(t)
	evil := "\x1b]0;owned\x07"
	clean := func(t *testing.T, out string) {
		t.Helper()
		if out == "" {
			t.Fatal("nothing logged (the test checks nothing)")
		}
		if strings.ContainsAny(out, "\x1b\x07") {
			t.Errorf("control characters reached the terminal: %q", out)
		}
	}
	t.Run("open", func(t *testing.T) {
		type zzzzzzzzzzzzzz struct{ Magic int }
		var b bytes.Buffer
		if err := gob.NewEncoder(&b).Encode(zzzzzzzzzzzzzz{Magic: 1}); err != nil {
			t.Fatal(err)
		}
		name := "zzzzzzzzzzzzzz"
		bad := bytes.ReplaceAll(b.Bytes(), []byte(name), []byte(evil+name[len(evil):]))
		var h diskHeader
		if err := gob.NewDecoder(bytes.NewReader(bad)).Decode(&h); err == nil || !strings.Contains(err.Error(), evil) {
			t.Fatalf("gob's error does not quote the type name (the test checks nothing): %v", err)
		}
		dir := filepath.Join(t.TempDir(), "cache")
		os.MkdirAll(dir, 0o700)
		os.WriteFile(filepath.Join(dir, diskCacheFile), bad, 0o600)
		var l logLines
		openDiskCache(dir, 15, "", nil, l.logf)
		clean(t, l.String())
	})
	if runtime.GOOS == "windows" {
		return // ファイル名に制御文字を使えない
	}
	t.Run("remove", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "cache"+evil)
		var l logLines
		d := openDiskCache(dir, 15, "", nil, l.logf)
		os.MkdirAll(filepath.Join(d.path, "x"), 0o700) // 空でないフォルダは消せない
		d.remove()
		clean(t, l.String())
	})
	t.Run("save", func(t *testing.T) {
		root := t.TempDir()
		writeClaudeHistory(t, root, 1, 1)
		dir := filepath.Join(t.TempDir(), "cache"+evil)
		var l logLines
		c := newLoadCache()
		c.disk = openDiskCache(dir, 15, "", nil, l.logf)
		collectCached([]source.Source{&source.Claude{Root: root}}, map[string]bool{"claude": true}, 15, c)
		os.WriteFile(dir, []byte("not a folder"), 0o600) // 書けない
		c.saveToDisk()
		c.disk.wait()
		clean(t, l.String())
	})
}

// ディスクに残さないことにしたときは、わけを 1 行書く（実行ファイルが読めない・--prices が読めない・フォルダを作れない）。
func TestDiskCacheSaysWhyOff(t *testing.T) {
	quietLog(t)
	file := filepath.Join(t.TempDir(), "file")
	os.WriteFile(file, []byte("x"), 0o600)
	cases := []struct {
		name, dir, prices, want string
		build                   func() string
	}{
		{"executable", t.TempDir(), "", "kiroku's own executable", func() string { return "" }},
		{"prices", t.TempDir(), filepath.Join(t.TempDir(), "missing.json"), "--prices", nil},
		{"folder", file, "", "not saving", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.build != nil {
				old := buildHash
				buildHash = c.build
				t.Cleanup(func() { buildHash = old })
			}
			var l logLines
			if d := openDiskCache(c.dir, 15, c.prices, nil, l.logf); d != nil {
				t.Fatal("disk cache on")
			}
			out := l.String()
			if !strings.Contains(out, "not saving") || !strings.Contains(out, c.want) || strings.Count(out, "\n") != 1 {
				t.Errorf("log = %q, want one line with %q", out, c.want)
			}
		})
	}
}

// キャッシュのフォルダがシンボリックリンク（ほかの人も開けるフォルダを指す）なら、リンクの先の権限を変えず、そこに書かない。
// 起動のあとでリンクにされても、書くときに確かめる。serve の経過（logw）にわけを書く。
func TestDiskCacheRefusesLinkedFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symbolic links need privileges on Windows")
	}
	quietLog(t)
	root := t.TempDir()
	writeClaudeHistory(t, root, 1, 1)
	srcs := []source.Source{&source.Claude{Root: root}}
	want := map[string]bool{"claude": true}
	target := filepath.Join(t.TempDir(), "shared")
	os.MkdirAll(target, 0o777)
	os.Chmod(target, 0o777)
	noCopy := func(t *testing.T) {
		t.Helper()
		if st, _ := os.Stat(target); st.Mode().Perm() != 0o777 {
			t.Errorf("changed the linked folder to %o", st.Mode().Perm())
		}
		if ents, _ := os.ReadDir(target); len(ents) != 0 {
			t.Errorf("wrote into the linked folder: %v", ents)
		}
	}

	t.Run("at start", func(t *testing.T) {
		link := filepath.Join(t.TempDir(), "kiroku")
		os.Symlink(target, link)
		var l logLines
		if d := openDiskCache(link, 15, "", nil, l.logf); d != nil {
			c := newLoadCache()
			c.disk = d
			collectCached(srcs, want, 15, c)
			c.saveToDisk()
			d.wait()
		}
		noCopy(t)
		if !strings.Contains(l.String(), "symbolic link") {
			t.Errorf("log = %q", l.String())
		}
	})
	t.Run("before writing", func(t *testing.T) {
		link := filepath.Join(t.TempDir(), "kiroku")
		var l logLines
		c := newLoadCache()
		c.disk = openDiskCache(link, 15, "", nil, l.logf) // まだない
		collectCached(srcs, want, 15, c)
		os.Symlink(target, link)
		c.saveToDisk()
		c.disk.wait()
		noCopy(t)
		if !strings.Contains(l.String(), "symbolic link") {
			t.Errorf("log = %q", l.String())
		}
	})
	t.Run("serve", func(t *testing.T) {
		base := t.TempDir()
		os.Symlink(target, filepath.Join(base, "kiroku"))
		t.Setenv("KIROKU_CACHE_DIR", base)
		var out strings.Builder
		logw = &out
		fs := newFS("serve", "")
		c := addCommon(fs)
		if err := fs.Parse([]string{"--sources", "claude", "--claude-root", root, "--archive-dir", t.TempDir()}); err != nil {
			t.Fatal(err)
		}
		c.persist = true
		_, load, err := c.loader()
		if err != nil {
			t.Fatal(err)
		}
		load()
		noCopy(t)
		if !strings.Contains(out.String(), "not saving") || !strings.Contains(out.String(), "symbolic link") {
			t.Errorf("serve's log = %q, want why the cache is off", out.String())
		}
	})
}

// KIROKU_CACHE_DIR は、そのものではなく下の kiroku に残し、kiroku だけを 0700 にする。
// 前の版が KIROKU_CACHE_DIR のすぐ下に書いた serve-cache は読み、新しい場所に書いたら消す。--no-cache は両方を消す。
func TestKirokuCacheDirSubfolder(t *testing.T) {
	quietLog(t)
	root := t.TempDir()
	writeClaudeHistory(t, root, 1, 2)
	srcs := []source.Source{&source.Claude{Root: root}}
	want := map[string]bool{"claude": true}
	base := filepath.Join(t.TempDir(), "shared-cache")
	os.MkdirAll(base, 0o755)
	os.Chmod(base, 0o755)
	t.Setenv("KIROKU_CACHE_DIR", base)
	dir, err := cacheDir()
	if err != nil || dir != filepath.Join(base, "kiroku") {
		t.Fatalf("cacheDir = %q, %v", dir, err)
	}

	// 前の版の場所に、同じ実行ファイルで書いたもの
	old := filepath.Join(t.TempDir(), "old")
	saveOnce(t, old, srcs, want)
	b, _ := os.ReadFile(filepath.Join(old, diskCacheFile))
	legacy := filepath.Join(base, diskCacheFile)
	os.WriteFile(legacy, b, 0o600)

	d := openDiskCache(dir, 15, "", nil, t.Logf)
	if d == nil || len(d.loaded) == 0 {
		t.Fatal("did not read the cache an earlier kiroku saved in KIROKU_CACHE_DIR")
	}
	c := newLoadCache()
	c.disk = d
	collectCached(srcs, want, 15, c)
	c.saveToDisk()
	d.wait()
	if _, err := os.Stat(filepath.Join(dir, diskCacheFile)); err != nil {
		t.Errorf("not saved in the kiroku subfolder: %v", err)
	}
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Error("left the old copy directly in KIROKU_CACHE_DIR")
	}
	if runtime.GOOS != "windows" {
		if st, _ := os.Stat(base); st.Mode().Perm() != 0o755 {
			t.Errorf("changed KIROKU_CACHE_DIR itself to %o", st.Mode().Perm())
		}
		if st, _ := os.Stat(dir); st.Mode().Perm() != 0o700 {
			t.Errorf("kiroku subfolder %o, want 700", st.Mode().Perm())
		}
	}

	os.WriteFile(legacy, b, 0o600)
	if removed, err := removeDiskCache(); err != nil || !removed {
		t.Fatal(removed, err)
	}
	for _, p := range []string{legacy, filepath.Join(dir, diskCacheFile)} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("--no-cache left %s", p)
		}
	}
}

// 起動したときに読むのは、今回読む Source の塊だけ（ほかの --sources・前の --codex-home のものを serve のあいだメモリに置かない）。
func TestDiskCacheReadsOnlyPicked(t *testing.T) {
	quietLog(t)
	a, b := t.TempDir(), t.TempDir()
	writeClaudeHistory(t, a, 1, 2)
	writeClaudeHistory(t, b, 1, 2)
	sa, sb := &source.Claude{Root: a}, &source.Claude{Root: b}
	dir := filepath.Join(t.TempDir(), "cache")
	saveOnce(t, dir, []source.Source{sa, sb}, map[string]bool{"claude": true})
	if d := openDiskCache(dir, 15, "", nil, t.Logf); len(d.loaded) != 2 {
		t.Fatalf("saved %d sources, want 2", len(d.loaded))
	}
	d := openDiskCache(dir, 15, "", map[string]bool{sourceID(sa): true}, t.Logf)
	if len(d.loaded) != 1 || d.loaded[sourceID(sa)] == nil {
		t.Errorf("read %d sources, want only the picked one", len(d.loaded))
	}
	if d.take(sa, 15) == nil {
		t.Error("the picked source was not read")
	}
}

// フォルダを確かめたあと、書く前にシンボリックリンクに入れかえられても（分け合う KIROKU_CACHE_DIR の下など）、
// リンクの先には書かず、リンクの先の権限も変えない。書くのは確かめたフォルダの中だけ。
func TestDiskCacheFolderSwappedBeforeWrite(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symbolic links need privileges on Windows")
	}
	quietLog(t)
	root := t.TempDir()
	writeClaudeHistory(t, root, 1, 1)
	srcs := []source.Source{&source.Claude{Root: root}}
	want := map[string]bool{"claude": true}
	target := filepath.Join(t.TempDir(), "shared")
	os.MkdirAll(target, 0o777)
	os.Chmod(target, 0o777)
	dir := filepath.Join(t.TempDir(), "kiroku")
	var l logLines
	c := newLoadCache()
	c.disk = openDiskCache(dir, 15, "", nil, l.logf)
	collectCached(srcs, want, 15, c)
	cacheWriteSwap = func(d string) {
		os.Rename(d, d+".old")
		if err := os.Symlink(target, d); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(func() { cacheWriteSwap = nil })
	c.saveToDisk()
	c.disk.wait()
	if st, _ := os.Stat(target); st.Mode().Perm() != 0o777 {
		t.Errorf("changed the swapped-in folder to %o", st.Mode().Perm())
	}
	if ents, _ := os.ReadDir(target); len(ents) != 0 {
		t.Errorf("wrote into the swapped-in folder: %v", ents)
	}
}
