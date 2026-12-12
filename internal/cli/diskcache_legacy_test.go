package cli

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/MichinaoShimizu/kiroku/internal/source"
)

// --no-cache は、シンボリックリンクにされた $KIROKU_CACHE_DIR/kiroku をたどってリンクの先の serve-cache を消さない
// （kiroku はそこに書かない）。そう 1 行で言い、前の場所の serve-cache はこれまでどおり消す。
func TestRemoveDiskCacheLinkedFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symbolic links need privileges on Windows")
	}
	base, target := t.TempDir(), t.TempDir()
	victim := filepath.Join(target, diskCacheFile)
	os.WriteFile(victim, []byte("someone else's file"), 0o600)
	if err := os.Symlink(target, filepath.Join(base, "kiroku")); err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(base, diskCacheFile)
	os.WriteFile(legacy, []byte("x"), 0o600)
	t.Setenv("KIROKU_CACHE_DIR", base)
	removed, err := removeDiskCache()
	if !errors.Is(err, errLinkedCache) {
		t.Errorf("err = %v, want errLinkedCache", err)
	}
	if _, err := os.Stat(victim); err != nil {
		t.Errorf("deleted through the linked folder: %v", err)
	}
	if _, err := os.Lstat(legacy); !os.IsNotExist(err) || !removed {
		t.Errorf("left the old serve-cache in KIROKU_CACHE_DIR (removed=%v)", removed)
	}
}

// 前の場所の serve-cache（$KIROKU_CACHE_DIR/serve-cache）がシンボリックリンクなら、リンクの先は読まず、リンクそのものだけを消す
// （新しい場所に書いたときと --no-cache）。
func TestLegacyCacheLinkNotRead(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symbolic links need privileges on Windows")
	}
	quietLog(t)
	root := t.TempDir()
	writeClaudeHistory(t, root, 1, 2)
	srcs := []source.Source{&source.Claude{Root: root}}
	want := map[string]bool{"claude": true}
	elsewhere := filepath.Join(t.TempDir(), "elsewhere")
	saveOnce(t, elsewhere, srcs, want) // 読めば使える形のファイル
	target := filepath.Join(elsewhere, diskCacheFile)

	base := t.TempDir()
	t.Setenv("KIROKU_CACHE_DIR", base)
	dir, _ := cacheDir()
	legacy := filepath.Join(base, diskCacheFile)
	if err := os.Symlink(target, legacy); err != nil {
		t.Fatal(err)
	}
	d := openDiskCache(dir, 15, "", nil, t.Logf)
	if d == nil {
		t.Fatal("no disk cache")
	}
	if len(d.loaded) != 0 {
		t.Error("read the old serve-cache through a symbolic link")
	}
	c := newLoadCache()
	c.disk = d
	collectCached(srcs, want, 15, c)
	c.saveToDisk()
	d.wait()
	if _, err := os.Lstat(legacy); !os.IsNotExist(err) {
		t.Error("left the link")
	}
	if _, err := os.Stat(target); err != nil {
		t.Errorf("deleted the link's target: %v", err)
	}

	os.Symlink(target, legacy)
	if removed, err := removeDiskCache(); err != nil || !removed {
		t.Fatal(removed, err)
	}
	if _, err := os.Lstat(legacy); !os.IsNotExist(err) {
		t.Error("--no-cache left the link")
	}
	if _, err := os.Stat(target); err != nil {
		t.Errorf("--no-cache deleted the link's target: %v", err)
	}
}

// 前の場所の名前（$KIROKU_CACHE_DIR/serve-cache）がフォルダなら、kiroku が書いたものではないので、読まず、消さず、
// 書くたびに「保存できない」とも言わない（空のフォルダも消さない）。
func TestLegacyCacheFolderLeftAlone(t *testing.T) {
	quietLog(t)
	root := t.TempDir()
	writeClaudeHistory(t, root, 1, 2)
	srcs := []source.Source{&source.Claude{Root: root}}
	want := map[string]bool{"claude": true}
	for _, full := range []bool{true, false} {
		base := t.TempDir()
		t.Setenv("KIROKU_CACHE_DIR", base)
		dir, _ := cacheDir()
		legacy := filepath.Join(base, diskCacheFile)
		os.MkdirAll(legacy, 0o700)
		if full {
			os.WriteFile(filepath.Join(legacy, "keep"), []byte("x"), 0o600)
		}
		var l logLines
		d := openDiskCache(dir, 15, "", nil, l.logf)
		c := newLoadCache()
		c.disk = d
		collectCached(srcs, want, 15, c)
		c.saveToDisk()
		d.wait()
		if out := l.String(); out != "" {
			t.Errorf("full=%v: log = %q, want nothing", full, out)
		}
		if _, err := os.Stat(filepath.Join(dir, diskCacheFile)); err != nil {
			t.Errorf("full=%v: not saved: %v", full, err)
		}
		if st, err := os.Lstat(legacy); err != nil || !st.IsDir() {
			t.Errorf("full=%v: removed the folder named serve-cache: %v", full, err)
		}
		if _, err := removeDiskCache(); err != nil {
			t.Errorf("full=%v: --no-cache: %v", full, err)
		}
		if st, err := os.Lstat(legacy); err != nil || !st.IsDir() {
			t.Errorf("full=%v: --no-cache removed the folder named serve-cache: %v", full, err)
		}
	}
}

// 「saves what it reads to <場所>」の場所（KIROKU_CACHE_DIR から来る）は、制御文字を除いて端末に出す。
func TestDiskCacheWhereIsTerminalSafe(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file names can't hold control characters")
	}
	quietLog(t)
	root := t.TempDir()
	writeClaudeHistory(t, root, 1, 1)
	cdir := filepath.Join(t.TempDir(), "c\x1b]0;owned\x07")
	t.Setenv("KIROKU_CACHE_DIR", cdir)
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
	// 裏の保存が終わるのを待つ（終わる前に TempDir を消すと、書きかけのファイルが残って消せずに落ちる）
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(cdir, "kiroku", diskCacheFile)); err == nil {
			break
		}
	}
	if !strings.Contains(out.String(), "saves what it reads to") {
		t.Fatalf("log = %q (the test checks nothing)", out.String())
	}
	if strings.ContainsAny(out.String(), "\x1b\x07") {
		t.Errorf("control characters reached the terminal: %q", out.String())
	}
}
