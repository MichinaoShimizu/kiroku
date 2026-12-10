//go:build unix

package cli

import (
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/MichinaoShimizu/kiroku/internal/source"
)

// fakeInfo は、持ち主だけを決めた FileInfo（root でなくても、ほかの人のファイルを試すため）。
type fakeInfo struct{ st *syscall.Stat_t }

func (f fakeInfo) Name() string       { return "serve-cache" }
func (f fakeInfo) Size() int64        { return 0 }
func (f fakeInfo) Mode() fs.FileMode  { return 0o600 }
func (f fakeInfo) ModTime() time.Time { return time.Time{} }
func (f fakeInfo) IsDir() bool        { return false }
func (f fakeInfo) Sys() any           { return f.st }

// 持ち主は syscall.Stat_t の uid。いまの利用者のものだけが「自分のもの」で、わからなければ自分のものとしない。
func TestFileOwner(t *testing.T) {
	p := filepath.Join(t.TempDir(), "f")
	os.WriteFile(p, []byte("x"), 0o600)
	st, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	if uid, ok := fileOwner(st); !ok || uid != os.Getuid() {
		t.Errorf("fileOwner = %d, %v; want %d", uid, ok, os.Getuid())
	}
	if !ownedByMe(st) {
		t.Error("own file not owned by me")
	}
	if ownedByMe(fakeInfo{&syscall.Stat_t{Uid: uint32(os.Getuid() + 1)}}) {
		t.Error("another user's file counted as mine")
	}
	if ownedByMe(fakeInfo{nil}) {
		t.Error("a file of unknown owner counted as mine")
	}
}

// root で動かしても、分け合う KIROKU_CACHE_DIR にほかの人が置いたキャッシュ（ファイル・kiroku フォルダ）は使わない。
// 持ち主を変えられるのは root だけなので、root のときだけ試す。
func TestDiskCacheRefusesOthersFiles(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("needs root to give a file to another user")
	}
	quietLog(t)
	root := t.TempDir()
	writeClaudeHistory(t, root, 1, 2)
	srcs := []source.Source{&source.Claude{Root: root}}
	want := map[string]bool{"claude": true}
	const other = 4242

	t.Run("file", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "cache")
		saveOnce(t, dir, srcs, want)
		if d := openDiskCache(dir, 15, "", nil, t.Logf); d == nil || len(d.loaded) == 0 {
			t.Fatal("the test checks nothing: own cache not read")
		}
		if err := os.Lchown(filepath.Join(dir, diskCacheFile), other, other); err != nil {
			t.Fatal(err)
		}
		var l logLines
		if d := openDiskCache(dir, 15, "", nil, l.logf); d == nil || len(d.loaded) != 0 {
			t.Error("read a cache file that belongs to another user")
		}
	})
	t.Run("folder", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "cache")
		os.MkdirAll(dir, 0o755)
		os.Chmod(dir, 0o755)
		if err := os.Lchown(dir, other, other); err != nil {
			t.Fatal(err)
		}
		var l logLines
		if d := openDiskCache(dir, 15, "", nil, l.logf); d != nil {
			t.Error("used a cache folder that belongs to another user")
		}
		if st, _ := os.Stat(dir); st.Mode().Perm() != 0o755 {
			t.Errorf("changed another user's folder to %o", st.Mode().Perm())
		}
	})
}
