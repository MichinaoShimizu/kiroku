package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MichinaoShimizu/kiroku/internal/core"
	"github.com/MichinaoShimizu/kiroku/internal/source"
)

// forkLine は、Claude Code の会話 session の行（/branch で写した行は、元の会話の sessionId のまま写る）。
func forkLine(session, uuid, text string) string {
	return fmt.Sprintf(`{"type":"user","sessionId":%q,"uuid":%q,"timestamp":"2026-09-30T01:00:00Z","cwd":"/Users/me/app","message":{"role":"user","content":%q}}`, session, uuid, text) + "\n"
}

// promptsOf は、会話 ID が id で終わるセッションの依頼の数（なければ -1）。
func promptsOf(data []*core.Session, id string) int {
	for _, s := range data {
		if strings.HasSuffix(s.ID, id) {
			return len(s.Prompts)
		}
	}
	return -1
}

// /branch で写した会話（BBBB）は、元の会話（AAAA）から写した行を数えない。どの元の会話と突き合わせたか（UnitMemo）も
// ディスクに残して次の起動で戻すので、元の会話を消したあとに起動しても、写した先を古い結果のまま出さずに読み直し、
// 写した行を数える。戻した覚え書きは、次に書き直したファイルにも残る。
func TestDiskCacheClaudeForkMemo(t *testing.T) {
	quietLog(t)
	root := t.TempDir()
	orig := filepath.Join(root, "-Users-me-app", "AAAA.jsonl")
	writeUnder(t, root, map[string]string{
		"-Users-me-app/AAAA.jsonl": forkLine("AAAA", "x1", "一") + forkLine("AAAA", "x2", "二"),
		"-Users-me-app/BBBB.jsonl": forkLine("AAAA", "x1", "一") + forkLine("AAAA", "x2", "二") + forkLine("BBBB", "y1", "三"),
	})
	dir := filepath.Join(t.TempDir(), "cache")
	want := map[string]bool{"claude": true}
	var reads atomic.Int64
	start := func() ([]*core.Session, *loadCache) { // 新しいプロセスのつもりで、Source も作り直す
		t.Helper()
		c := newLoadCache()
		c.disk = openDiskCache(dir, 15, "", nil, t.Logf)
		if c.disk == nil {
			t.Fatal("no disk cache")
		}
		data, _ := collectCached([]source.Source{&diskCountClaude{Claude: &source.Claude{Root: root}, n: &reads}}, want, 15, c)
		c.saveToDisk()
		c.disk.wait()
		return data, c
	}

	data, _ := start()
	if a, b := promptsOf(data, "AAAA"), promptsOf(data, "BBBB"); a != 2 || b != 1 {
		t.Fatalf("first start: AAAA %d, BBBB %d prompts, want 2 and 1", a, b)
	}
	// 2 回目: どちらも読み直さず、覚え書きを戻す。別の会話が増えたのでファイルを書き直す（戻した覚え書きも書く）
	writeUnder(t, root, map[string]string{"-Users-me-app/CCCC.jsonl": forkLine("CCCC", "z1", "四")})
	reads.Store(0)
	data, c := start()
	if n := reads.Load(); n != 1 {
		t.Errorf("second start read %d conversations, want 1 (only the new one)", n)
	}
	if b := promptsOf(data, "BBBB"); b != 1 {
		t.Errorf("second start: BBBB %d prompts, want 1", b)
	}
	if len(c.disk.loaded) != 0 {
		t.Errorf("loaded results were not taken: %v", c.disk.loaded)
	}
	// 3 回目: 元の会話を消すと、写した先だけを読み直して、写した行を数える
	if err := os.Remove(orig); err != nil {
		t.Fatal(err)
	}
	reads.Store(0)
	data, _ = start()
	if n := reads.Load(); n != 1 {
		t.Errorf("after deleting the origin, read %d conversations, want 1 (the branch)", n)
	}
	if a, b := promptsOf(data, "AAAA"), promptsOf(data, "BBBB"); a != -1 || b != 3 {
		t.Errorf("after deleting the origin: AAAA %d, BBBB %d prompts, want none and 3", a, b)
	}
}

// 形の合わない覚え書きは戻さない（読み直す）。
func TestClaudeRestoreUnitMemoRejects(t *testing.T) {
	root := t.TempDir()
	writeUnder(t, root, map[string]string{
		"-Users-me-app/BBBB.jsonl": forkLine("AAAA", "x1", "一") + forkLine("BBBB", "y1", "三"),
	})
	c := &source.Claude{Root: root}
	key := filepath.Join(root, "-Users-me-app", "BBBB.jsonl")
	for _, bad := range []string{``, `not json`, `{"ids":[]}`, `{"ids":"AAAA"}`} {
		c.RestoreUnitMemo(key, []byte(bad))
		if m, ok := c.UnitMemo(key); ok {
			t.Errorf("restored %q as %s", bad, m)
		}
	}
	c.RestoreUnitMemo(key, []byte(`{"ids":["AAAA"],"stamps":{}}`))
	if m, ok := c.UnitMemo(key); !ok || !strings.Contains(string(m), "AAAA") {
		t.Errorf("memo = %s, %v", m, ok)
	}
	// 戻した覚え書きの元の会話がなければ、Unit の Tag が変わる（読み直す）
	found := false
	for _, u := range c.Units() {
		if u.Key == key {
			found = true
			if !strings.Contains(u.Tag, "gone:AAAA") {
				t.Errorf("tag = %q, want gone:AAAA", u.Tag)
			}
		}
	}
	if !found {
		t.Errorf("no unit %s", key)
	}
}

// diskSnapshot は、読めなかった Unit を残さない（次の起動で読み直す）。
func TestDiskSnapshotSkipsErrors(t *testing.T) {
	src := &source.Claude{Root: t.TempDir()}
	sess := &core.Session{ID: "ok"}
	c := newLoadCache()
	c.saved = map[source.Source]*sourceCache{
		src: {units: map[string]unitCache{
			"bad":  {stamp: "s1", outs: []loaded{{key: "k1", sess: &core.Session{ID: "partial"}}}, err: errors.New("unreadable")},
			"good": {stamp: "s2", outs: []loaded{{key: "k2", sess: sess}}},
		}},
		&source.Claude{Root: "other"}: {fp: "whole source, no units"},
	}
	df, err := c.diskSnapshot("b")
	if err != nil {
		t.Fatal(err)
	}
	if len(df.sources) != 1 || len(df.sources[0].units) != 1 || df.sources[0].units[0].Key != "good" {
		t.Fatalf("snapshot = %+v", df.sources)
	}
	if u := df.sources[0].units[0]; u.Stamp != "s2" || len(u.Outs) != 1 || u.Outs[0].Sess != sess {
		t.Errorf("unit = %+v", u)
	}
	c.unsure = true
	if _, err := c.diskSnapshot("b"); err == nil {
		t.Error("wrote a snapshot although private conversations were not fully checked")
	}
}

// blockingSnap は、呼ばれたことを知らせ、release を閉じるまで返さない snapshot。
type blockingSnap struct {
	calls   atomic.Int64
	started chan struct{}
	release chan struct{}
	df      *diskFile
}

func newBlockingSnap(df *diskFile) *blockingSnap {
	return &blockingSnap{started: make(chan struct{}, 8), release: make(chan struct{}), df: df}
}

func (b *blockingSnap) snap() (*diskFile, error) {
	b.calls.Add(1)
	b.started <- struct{}{}
	<-b.release
	return b.df, nil
}

func waitStarted(t *testing.T, ch chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatal("the snapshot was not taken")
	}
}

func setDiskCacheEvery(t *testing.T, d time.Duration) {
	old := diskCacheEvery
	diskCacheEvery = d
	t.Cleanup(func() { diskCacheEvery = old })
}

func testDiskFile(build string, units ...string) *diskFile {
	ds := diskSource{id: "src"}
	for _, u := range units {
		ds.units = append(ds.units, diskUnit{Key: u, Stamp: "s-" + u})
	}
	return &diskFile{head: diskHeader{Magic: diskCacheMagic, Build: build, Gap: 15}, sources: []diskSource{ds}}
}

// unitsOnDisk は、ファイルに残った Unit の名前。
func unitsOnDisk(t *testing.T, d *diskCache) []string {
	t.Helper()
	loaded, _, err := d.read()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, sc := range loaded {
		for k := range sc.units {
			out = append(out, k)
		}
	}
	return out
}

// 書いている間に save が何度呼ばれても、書き終えてから最後の中身でもう 1 回だけ書く。
func TestDiskCacheSaveAgain(t *testing.T) {
	setDiskCacheEvery(t, 0)
	d := &diskCache{path: filepath.Join(t.TempDir(), "cache", diskCacheFile), build: "b", gap: 15}
	first := newBlockingSnap(testDiskFile("b", "first"))
	d.save(first.snap)
	waitStarted(t, first.started)
	second, third := newBlockingSnap(testDiskFile("b", "second")), newBlockingSnap(testDiskFile("b", "third"))
	close(second.release)
	close(third.release)
	d.save(second.snap)
	d.save(third.snap) // second は使われずに、third に置きかわる
	close(first.release)
	d.wait()
	if a, b, c := first.calls.Load(), second.calls.Load(), third.calls.Load(); a != 1 || b != 0 || c != 1 {
		t.Errorf("snapshots taken: first %d, second %d, third %d; want 1, 0, 1", a, b, c)
	}
	if got := unitsOnDisk(t, d); len(got) != 1 || got[0] != "third" {
		t.Errorf("on disk: %v, want [third]", got)
	}
	d.mu.Lock()
	writing, again := d.writing, d.again
	d.mu.Unlock()
	if writing || again {
		t.Errorf("after writing: writing %v, again %v", writing, again)
	}
	// 書き終えたあとの save は、また書く
	fourth := newBlockingSnap(testDiskFile("b", "fourth"))
	close(fourth.release)
	d.save(fourth.snap)
	d.wait()
	if got := unitsOnDisk(t, d); len(got) != 1 || got[0] != "fourth" {
		t.Errorf("on disk: %v, want [fourth]", got)
	}
}

// 続けて save しても、前に書き始めてから diskCacheEvery たつまでは書かない。
func TestDiskCacheSaveThrottle(t *testing.T) {
	every := 300 * time.Millisecond
	setDiskCacheEvery(t, every)
	d := &diskCache{path: filepath.Join(t.TempDir(), "cache", diskCacheFile), build: "b", gap: 15}
	var mu sync.Mutex
	var at []time.Time
	snap := func(name string) func() (*diskFile, error) {
		return func() (*diskFile, error) {
			mu.Lock()
			at = append(at, time.Now())
			mu.Unlock()
			return testDiskFile("b", name), nil
		}
	}
	d.save(snap("one"))
	d.wait()
	d.save(snap("two"))
	d.wait()
	if len(at) != 2 {
		t.Fatalf("%d writes, want 2", len(at))
	}
	if gap := at[1].Sub(at[0]); gap < every-10*time.Millisecond {
		t.Errorf("wrote again after %v, want at least %v", gap, every)
	}
	if got := unitsOnDisk(t, d); len(got) != 1 || got[0] != "two" {
		t.Errorf("on disk: %v, want [two]", got)
	}
}

// 書いている間に remove されたら（隠すものを調べきれなかった）、書いた中身を置かない。書きかけのファイルも残さない。
func TestDiskCacheRemoveDuringWrite(t *testing.T) {
	setDiskCacheEvery(t, 0)
	dir := filepath.Join(t.TempDir(), "cache")
	d := &diskCache{path: filepath.Join(dir, diskCacheFile), build: "b", gap: 15}
	old := newBlockingSnap(testDiskFile("b", "old"))
	close(old.release)
	d.save(old.snap)
	d.wait()
	if _, err := os.Stat(d.path); err != nil {
		t.Fatal(err)
	}
	stale := newBlockingSnap(testDiskFile("b", "stale"))
	d.save(stale.snap)
	waitStarted(t, stale.started) // 中身を作り始めた（gen を読んだ）あとで消す
	d.remove()
	close(stale.release)
	d.wait()
	if _, err := os.Stat(d.path); !os.IsNotExist(err) {
		t.Errorf("the cache written before remove was put in place (%v)", err)
	}
	if tmp, _ := filepath.Glob(filepath.Join(dir, diskCacheFile+".*.tmp")); len(tmp) > 0 {
		t.Errorf("left %v", tmp)
	}
	// remove のあとに作り始めた中身は置く
	fresh := newBlockingSnap(testDiskFile("b", "fresh"))
	close(fresh.release)
	d.save(fresh.snap)
	d.wait()
	if got := unitsOnDisk(t, d); len(got) != 1 || got[0] != "fresh" {
		t.Errorf("on disk: %v, want [fresh]", got)
	}
	// ないファイルの remove は何も言わない
	var logged []string
	d.logf = func(f string, a ...any) { logged = append(logged, fmt.Sprintf(f, a...)) }
	d.remove()
	d.remove()
	if len(logged) > 0 {
		t.Errorf("remove of a missing file logged %v", logged)
	}
	var nilCache *diskCache
	nilCache.remove() // --no-cache のときは nil
	nilCache.save(fresh.snap)
	nilCache.wait()
}

// 書きかけで止まった残り（serve-cache.*.tmp）は、次に開いたときに消す。
func TestDiskCacheRemovesLeftoverTemp(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cache")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	left := filepath.Join(dir, diskCacheFile+".123.tmp")
	os.WriteFile(left, []byte("x"), 0o600)
	keep := filepath.Join(dir, "other.tmp")
	os.WriteFile(keep, []byte("x"), 0o600)
	if openDiskCache(dir, 15, "", nil, nil) == nil {
		t.Fatal("no disk cache")
	}
	if _, err := os.Stat(left); !os.IsNotExist(err) {
		t.Error("left an unfinished cache file")
	}
	if _, err := os.Stat(keep); err != nil {
		t.Error("removed a file kiroku did not write")
	}
}

type emptyInner struct {
	S []int
}

type emptyTarget struct {
	S     []string
	M     map[string]int
	P     *int
	N     int
	Inner *emptyInner
	Arr   [2][]int
	List  []emptyInner
	hid   []int // 書き出さないフィールドは戻さない
}

// restoreEmpty は、emptyMarks の場所を空のスライス・マップとゼロを指すポインタに戻す。場所が形に合わないもの
// （ファイルが壊れている・別の形のもの）は false で、Unit を使わない。
func TestRestoreEmptyRejects(t *testing.T) {
	// 戻せるもの: 書いた場所と同じ形
	src := emptyTarget{S: []string{}, M: map[string]int{}, P: new(int), Inner: &emptyInner{S: []int{}}, List: []emptyInner{{S: []int{}}}}
	src.Arr[1] = []int{}
	var marks [][]int
	emptyMarks(reflect.ValueOf(&src).Elem(), nil, &marks)
	dst := emptyTarget{Inner: &emptyInner{}, List: []emptyInner{{}}}
	if !restoreEmpty(reflect.ValueOf(&dst).Elem(), marks) {
		t.Fatalf("could not restore %v", marks)
	}
	if dst.S == nil || dst.M == nil || dst.P == nil || dst.Inner.S == nil || dst.Arr[1] == nil || dst.Arr[0] != nil || dst.List[0].S == nil || dst.hid != nil {
		t.Errorf("restored %+v", dst)
	}

	for name, m := range map[string][]int{
		"field out of range":  {99},
		"negative field":      {-1},
		"unexported field":    {7},
		"index into an int":   {3, 0},
		"slice out of range":  {6, 5},
		"negative index":      {6, -1},
		"array out of range":  {5, 2},
		"through a nil ptr":   {4, 0},
		"an int":              {3},
		"a slice that is set": {0},
		"a map that is set":   {1},
		"a pointer to a set":  {2},
	} {
		v := emptyTarget{S: []string{"x"}, M: map[string]int{"a": 1}, P: new(int), List: []emptyInner{{}}}
		if restoreEmpty(reflect.ValueOf(&v).Elem(), [][]int{m}) {
			t.Errorf("%s: accepted %v", name, m)
		}
	}
	// 書き込めない値（アドレスのとれない値）には戻さない
	if restoreEmpty(reflect.ValueOf(emptyTarget{}), [][]int{{0}}) {
		t.Error("restored into a value that can't be set")
	}
	// 合わない場所のあるセッションは、Unit ごと使わない
	if _, ok := restoreUnit(diskUnit{Outs: []diskLoaded{{Sess: &core.Session{}, Empty: [][]int{{9999}}}}}); ok {
		t.Error("used a unit whose empty marks don't fit a session")
	}
	// セッションのない会話（時刻がない）は、そのまま戻す
	if outs, ok := restoreUnit(diskUnit{Outs: []diskLoaded{{Key: "k", Claim: "c"}}}); !ok || len(outs) != 1 || outs[0].key != "k" || outs[0].sess != nil {
		t.Errorf("restoreUnit without a session = %+v, %v", outs, ok)
	}
}

// 読み込みの結果を残す場所: KIROKU_CACHE_DIR（絶対パスだけ）、なければ OS のキャッシュの場所の kiroku
// （Windows は %LocalAppData%\kiroku が kiroku serve --archive の場所なので kiroku-cache）。場所がわからない・
// 相対パスになるときは使わない（今のフォルダの下に書かない）。
func TestCacheDirPerOS(t *testing.T) {
	abs := t.TempDir()
	t.Setenv("KIROKU_CACHE_DIR", "")
	switch runtime.GOOS {
	case "windows":
		t.Setenv("LocalAppData", abs)
		if d, err := cacheDir(); err != nil || d != filepath.Join(abs, "kiroku-cache") {
			t.Errorf("cacheDir = %q, %v", d, err)
		}
		t.Setenv("LocalAppData", "relative")
		if d, err := cacheDir(); err == nil {
			t.Errorf("relative %%LocalAppData%%: cacheDir = %q", d)
		}
	case "darwin", "ios":
		t.Setenv("HOME", abs)
		if d, err := cacheDir(); err != nil || d != filepath.Join(abs, "Library", "Caches", "kiroku") {
			t.Errorf("cacheDir = %q, %v", d, err)
		}
		t.Setenv("HOME", "relative")
		if d, err := cacheDir(); err == nil {
			t.Errorf("relative HOME: cacheDir = %q", d)
		}
	case "plan9":
		t.Skip("not supported")
	default:
		t.Setenv("XDG_CACHE_HOME", abs)
		if d, err := cacheDir(); err != nil || d != filepath.Join(abs, "kiroku") {
			t.Errorf("XDG_CACHE_HOME: cacheDir = %q, %v", d, err)
		}
		t.Setenv("XDG_CACHE_HOME", "relative/cache")
		if d, err := cacheDir(); err == nil {
			t.Errorf("relative XDG_CACHE_HOME: cacheDir = %q", d)
		}
		t.Setenv("XDG_CACHE_HOME", "")
		t.Setenv("HOME", abs)
		if d, err := cacheDir(); err != nil || d != filepath.Join(abs, ".cache", "kiroku") {
			t.Errorf("HOME: cacheDir = %q, %v", d, err)
		}
		t.Setenv("HOME", "relative") // relative/.cache になる
		if d, err := cacheDir(); err == nil {
			t.Errorf("relative HOME: cacheDir = %q", d)
		}
		// 場所がわからなければ、--no-cache は何も消さず、エラーにもしない
		t.Setenv("HOME", "")
		if removed, err := removeDiskCache(); removed || err != nil {
			t.Errorf("removeDiskCache without a cache folder = %v, %v", removed, err)
		}
	}
	t.Setenv("KIROKU_CACHE_DIR", abs)
	if d, err := cacheDir(); err != nil || d != filepath.Join(abs, "kiroku") {
		t.Errorf("KIROKU_CACHE_DIR: cacheDir = %q, %v", d, err)
	}
}
