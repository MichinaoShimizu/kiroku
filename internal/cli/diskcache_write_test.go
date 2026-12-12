package cli

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// noTemp は、書きかけのファイル（serve-cache.*.tmp）が dir に残っていないことを確かめる。
func noTemp(t *testing.T, dir string) {
	t.Helper()
	if tmp, _ := filepath.Glob(filepath.Join(dir, diskCacheFile+".*.tmp")); len(tmp) > 0 {
		t.Errorf("left %v", tmp)
	}
}

// 中身を作れなかったときは書かず、前に書いたものをそのまま残し、わけを 1 行書く。
func TestDiskCacheSnapshotError(t *testing.T) {
	setDiskCacheEvery(t, 0)
	dir := filepath.Join(t.TempDir(), "cache")
	var l logLines
	d := &diskCache{path: filepath.Join(dir, diskCacheFile), build: "b", gap: 15, logf: l.logf}
	d.save(func() (*diskFile, error) { return testDiskFile("b", "old"), nil })
	d.wait()
	d.save(func() (*diskFile, error) { return nil, errors.New("snapshot failed") })
	d.wait()
	if got := unitsOnDisk(t, d); len(got) != 1 || got[0] != "old" {
		t.Errorf("on disk: %v, want [old]", got)
	}
	noTemp(t, dir)
	if out := l.String(); strings.Count(out, "could not save the cache of history (snapshot failed)") != 1 || strings.Count(out, "\n") != 1 {
		t.Errorf("log = %q, want one line about the failed save", out)
	}
	// 失敗のあとも、次の save は書く
	d.save(func() (*diskFile, error) { return testDiskFile("b", "new"), nil })
	d.wait()
	if got := unitsOnDisk(t, d); len(got) != 1 || got[0] != "new" {
		t.Errorf("on disk: %v, want [new]", got)
	}
}

// 置きかえる先がファイルでない（名前を変えられない）ときはエラーを返し、書きかけのファイルを残さず、そこにあるものに触れない。
func TestDiskCacheWriteRenameError(t *testing.T) {
	setDiskCacheEvery(t, 0)
	dir := filepath.Join(t.TempDir(), "cache")
	path := filepath.Join(dir, diskCacheFile)
	inside := filepath.Join(path, "x")
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(inside, []byte("not kiroku's"), 0o600); err != nil {
		t.Fatal(err)
	}
	var l logLines
	d := &diskCache{path: path, build: "b", gap: 15, logf: l.logf}
	if err := d.write(testDiskFile("b", "u"), 0); err == nil {
		t.Error("write over a folder succeeded")
	}
	noTemp(t, dir)
	if b, err := os.ReadFile(inside); err != nil || string(b) != "not kiroku's" {
		t.Errorf("the folder's content changed: %q, %v", b, err)
	}
	// 裏で書くときは、わけを 1 行書く（serve は止めない）
	d.save(func() (*diskFile, error) { return testDiskFile("b", "u"), nil })
	d.wait()
	if out := l.String(); !strings.Contains(out, "could not save the cache of history") || strings.Count(out, "\n") != 1 {
		t.Errorf("log = %q, want one line about the failed save", out)
	}
	noTemp(t, dir)
}

// フォルダを作れない（同じ名前のファイルがある）ときはエラーを返し、何も書かず、そのファイルに触れない。
func TestDiskCacheWriteFolderError(t *testing.T) {
	file := filepath.Join(t.TempDir(), "cache")
	if err := os.WriteFile(file, []byte("not a folder"), 0o600); err != nil {
		t.Fatal(err)
	}
	d := &diskCache{path: filepath.Join(file, diskCacheFile), build: "b", gap: 15}
	if err := d.write(testDiskFile("b", "u"), 0); err == nil {
		t.Error("write into a file succeeded")
	}
	if b, err := os.ReadFile(file); err != nil || string(b) != "not a folder" {
		t.Errorf("the file changed: %q, %v", b, err)
	}
	noTemp(t, filepath.Dir(file))
}

// 前の場所の写しを消せなくても、新しい場所には書けているので書いたものを使い、消せないことは 1 回だけ知らせる。
func TestDiskCacheLegacyRemoveError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("folder permissions work differently on Windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("root can delete files in a read-only folder")
	}
	setDiskCacheEvery(t, 0)
	old := filepath.Join(t.TempDir(), "old")
	if err := os.MkdirAll(old, 0o700); err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(old, diskCacheFile)
	if err := os.WriteFile(legacy, []byte("legacy"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(old, 0o500); err != nil { // 中のファイルを消せない
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(old, 0o700) })
	var l logLines
	d := &diskCache{path: filepath.Join(t.TempDir(), "cache", diskCacheFile), legacy: legacy, build: "b", gap: 15, logf: l.logf}
	for _, u := range []string{"one", "two"} {
		d.save(func() (*diskFile, error) { return testDiskFile("b", u), nil })
		d.wait()
		if got := unitsOnDisk(t, d); len(got) != 1 || got[0] != u {
			t.Errorf("on disk: %v, want [%s]", got, u)
		}
	}
	if _, err := os.Stat(legacy); err != nil {
		t.Fatalf("the legacy copy is gone, so the test checks nothing: %v", err)
	}
	out := l.String()
	if strings.Count(out, "could not delete the cache of history an earlier kiroku saved") != 1 || strings.Count(out, "\n") != 1 {
		t.Errorf("log = %q, want one warning about the earlier copy", out)
	}
	if strings.Contains(out, "could not save") {
		t.Errorf("log = %q: the save itself succeeded", out)
	}
}
