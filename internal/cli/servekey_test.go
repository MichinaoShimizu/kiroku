package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MichinaoShimizu/kiroku/internal/web"
)

// kiroku serve の鍵は、本人しか読めないファイル（0600、フォルダは 0700）に作り、次からは同じ鍵を使う。
// ほかのユーザーが読める鍵や壊れた鍵は使わずに作り直す。
func TestServeKey(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "kiroku")
	t.Setenv("KIROKU_CONFIG_DIR", dir)
	if _, err := serveKey(false); err != errNoKey {
		t.Fatalf("鍵がないのに err = %v", err)
	}
	key, err := serveKey(true)
	if err != nil || len(key) != 64 {
		t.Fatalf("key = %q, %v", key, err)
	}
	if again, _ := serveKey(true); again != key {
		t.Error("2 回目に別の鍵を作った")
	}
	if got, _ := serveKey(false); got != key {
		t.Error("作った鍵を読めない")
	}
	path := filepath.Join(dir, keyFile)
	if runtime.GOOS != "windows" {
		for p, want := range map[string]os.FileMode{path: 0o600, dir: 0o700} {
			if st, _ := os.Stat(p); st.Mode().Perm() != want {
				t.Errorf("%s のモード = %v, want %v", p, st.Mode().Perm(), want)
			}
		}
		if err := os.Chmod(path, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := serveKey(false); err != errNoKey {
			t.Error("ほかのユーザーが読める鍵を使った")
		}
		fresh, err := serveKey(true)
		if err != nil || fresh == key {
			t.Errorf("読める鍵を作り直さない: %q %v", fresh, err)
		}
		if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
			t.Errorf("作り直した鍵のモード = %v", st.Mode().Perm())
		}
	}
	os.WriteFile(path, []byte("short\n"), 0o600)
	if k, err := serveKey(true); err != nil || k == "short" || len(k) != 64 {
		t.Errorf("壊れた鍵を作り直さない: %q %v", k, err)
	}
}

// 鍵を知っている画面にだけ見せる。鍵は X-Kiroku-Key ヘッダーでだけ受け付け、Cookie では通さない
// （Cookie はポートを区別しないので、同じコンピューターのほかのポートのサーバーにも送られ、鍵が盗まれる）。
// ?key= で開くと、鍵をページに入れない中継のページを返し、鍵の Cookie は渡さず、以前の版の Cookie は消させる。
// GET / だけは鍵なしで通す（履歴を入れない画面の骨組みを返すところ。TestServeShellHasNoHistory）。
func TestRequireKey(t *testing.T) {
	key := strings.Repeat("ab", 32)
	h := requireKey("127.0.0.1:8484", key, "", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("history")) }))
	do := func(method, target string, hdr string, c *http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, target, nil)
		if hdr != "" {
			r.Header.Set("X-Kiroku-Key", hdr)
		}
		if c != nil {
			r.AddCookie(c)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	oldCookie := &http.Cookie{Name: "kiroku_key_8484", Value: key}
	for _, c := range []struct {
		name   string
		method string
		target string
		hdr    string
		cookie *http.Cookie
	}{
		{"鍵なし", "GET", "/data.json", "", nil},
		{"違う鍵", "GET", "/?key=" + strings.Repeat("cd", 32), "", nil},
		{"空の鍵", "GET", "/?key=", "", nil},
		{"違うヘッダー", "GET", "/data.json", strings.Repeat("cd", 32), nil},
		{"短いヘッダー", "GET", "/data.json", key[:63], nil},
		{"以前の版の Cookie だけ（もう通さない）", "GET", "/data.json", "", oldCookie},
		{"以前の版の Cookie だけで /stamp", "GET", "/stamp", "", oldCookie},
		{"以前の版の Cookie だけで POST", "POST", "/archive", "", oldCookie},
		{"POST の ?key=", "POST", "/archive?key=" + key, "", nil},
		{"POST /", "POST", "/", "", nil},
		{"/ 以外は鍵なしで通さない", "GET", "/history?id=s1", "", nil},
		{"マニフェストへの POST", "POST", "/manifest.webmanifest", "", nil},
		{"マニフェストの下のパス", "GET", "/manifest.webmanifest/x", "", nil},
		{"マニフェストに似たパス", "GET", "/manifest.webmanifest.json", "", nil},
		{"マニフェストの末尾の /", "GET", "/manifest.webmanifest/", "", nil},
		{"マニフェストから ..", "GET", "/manifest.webmanifest/../data.json", "", nil},
		{"マニフェストから %2e%2e", "GET", "/manifest.webmanifest/%2e%2e/data.json", "", nil},
		{"// のマニフェスト", "GET", "//manifest.webmanifest", "", nil},
		{"/./ のマニフェスト", "GET", "/./manifest.webmanifest", "", nil},
		{"大文字のマニフェスト", "GET", "/MANIFEST.webmanifest", "", nil},
		{"マニフェストへの OPTIONS", "OPTIONS", "/manifest.webmanifest", "", nil},
		{"マニフェストへの PUT", "PUT", "/manifest.webmanifest", "", nil},
	} {
		w := do(c.method, c.target, c.hdr, c.cookie)
		if w.Code != 403 || w.Body.String() == "history" || !strings.Contains(w.Body.String(), "kiroku serve</code>") {
			t.Errorf("%s: %d %q", c.name, w.Code, w.Body.String())
		}
		for _, ck := range w.Result().Cookies() {
			if ck.Value != "" || ck.MaxAge >= 0 {
				t.Errorf("%s: 鍵の Cookie を渡した: %+v", c.name, ck)
			}
		}
	}
	// ヘッダーに鍵があれば通す（POST も。X-Kiroku と同じオリジンの確かめは、そのあとの /archive がする）
	for _, m := range []string{"GET", "POST"} {
		if w := do(m, "/data.json", key, nil); w.Code != 200 || w.Body.String() != "history" {
			t.Errorf("ヘッダーつきの %s = %d %q", m, w.Code, w.Body.String())
		}
	}
	// GET / は鍵なしで通す（返すのは骨組みだけ）。アプリのマニフェストも（ブラウザはヘッダーを付けずに読む）
	for _, p := range append([]string{"/"}, web.AppPaths...) {
		if w := do("GET", p, "", nil); w.Code != 200 {
			t.Errorf("鍵なしの GET %s = %d", p, w.Code)
		}
	}
	// 以前の版の Cookie が送られてきたら、どの答えでも消させる
	for _, target := range []string{"/", "/data.json"} {
		w := do("GET", target, "", oldCookie)
		cs := w.Result().Cookies()
		if len(cs) != 1 || cs[0].Name != "kiroku_key_8484" || cs[0].Value != "" || cs[0].MaxAge >= 0 || cs[0].Path != "/" {
			t.Errorf("%s: 以前の版の Cookie を消させていない: %+v", target, cs)
		}
	}
	// 以前の版の ?key= は、鍵が合っていても受け付けない（1.0 から）。鍵のない案内（403）を返し、鍵はページに入れない（セキュリティ）
	for _, target := range []string{"/?key=" + key, "/history?id=s1&key=" + key, "/?code=abc&key=" + key, "/?key=wrong", "/?k%65y=" + key, "/data.json?key=" + key} {
		w := do("GET", target, "", oldCookie)
		if w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), key) || strings.Contains(w.Body.String(), "<script>") ||
			!strings.Contains(w.Body.String(), "This address no longer opens kiroku") {
			t.Errorf("%s = %d %q, want 403 without the key", target, w.Code, w.Body.String())
		}
		if cs := w.Result().Cookies(); len(cs) != 1 || cs[0].Value != "" || cs[0].MaxAge >= 0 {
			t.Errorf("%s: 以前の版の Cookie を消させていない: %+v", target, cs)
		}
	}
	// ?code= の GET は中継のページ。鍵もコードもページに入れず、localStorage にしまうスクリプトだけを CSP で許す
	code := strings.Repeat("c", 64)
	w := do("GET", "/history?id=s1&code="+code, "", nil)
	body := w.Body.String()
	if w.Code != 200 || strings.Contains(body, key) || strings.Contains(body, code) || !strings.Contains(body, `<a id="to" href="/history?id=s1">`) ||
		!strings.Contains(body, `localStorage.setItem("kiroku:key", k)`) || !strings.Contains(body, "location.replace(") ||
		!strings.Contains(body, `<meta name="referrer" content="no-referrer">`) || strings.Contains(body, "http-equiv=\"refresh\"") {
		t.Fatalf("?code= = %d %q", w.Code, body)
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("中継のページの Cache-Control = %q", w.Header().Get("Cache-Control"))
	}
	if !strings.Contains(body, `content="`+hopKeyCSP+`"`) || !strings.Contains(hopKeyCSP, "default-src 'none'") || !strings.Contains(hopKeyCSP, cspHash(hopKeyScript)) ||
		strings.Contains(hopKeyCSP, "unsafe-inline") || !strings.Contains(hopKeyCSP, "connect-src 'self';") {
		t.Errorf("中継のページの CSP = %q", hopKeyCSP)
	}
	if strings.Count(body, "<script>") != 1 || !strings.Contains(body, "<script>"+hopKeyScript+"</script>") {
		t.Errorf("中継のページのスクリプトが hopKeyScript と違う（CSP のハッシュが合わない）: %q", body)
	}
	if strings.Contains(hopKeyScript, `q.get("key")`) {
		t.Error("中継のページが、アドレスの ?key= をまだ読む")
	}
	// 移る先はこのサイトの中だけ（//evil.example のような URL にはしない）。エスケープもする
	for _, target := range []string{"//evil.example/x?code=" + code, `/\evil.example/x?code=` + code, `/%5Cevil.example/x?code=` + code} {
		if w := do("GET", target, "", nil); !strings.Contains(w.Body.String(), `href="/evil.example/x"`) {
			t.Errorf("%s への移動 = %q", target, w.Body.String())
		}
	}
	if w := do("GET", `/?a=%22%3E%3Cscript%3E&code=`+code, "", nil); strings.Count(w.Body.String(), "<script>") != 1 {
		t.Errorf("移る先をエスケープしていない: %q", w.Body.String())
	}
}

// ?code= は使い捨て: GET では鍵を渡さずコードも使わない（中継のページだけ）。そのページが X-Kiroku つきの同じオリジンの POST で
// コードを鍵に換える。作ってから openCodeTTL のあいだ、作ったときのポートの serve で 1 回だけ。フォルダにはコードそのものを置かない。
func TestOpenCode(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "kiroku")
	t.Setenv("KIROKU_CONFIG_DIR", dir)
	key, _ := serveKey(true)
	h := sameOrigin("127.0.0.1:8484", nil, requireKey("127.0.0.1:8484", key, "", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("history")) })))
	do := func(method, target string, hdr map[string]string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, target, nil)
		r.Host = "localhost:8484"
		for k, v := range hdr {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	ok := map[string]string{"X-Kiroku": "1", "Origin": "http://localhost:8484"}
	code, err := newOpenCode("8484")
	if err != nil {
		t.Fatal(err)
	}
	cdir := filepath.Join(dir, openCodeDir)
	es, _ := os.ReadDir(cdir)
	if len(es) != 1 || strings.Contains(es[0].Name(), code) {
		t.Fatalf("コードのフォルダ = %v", es)
	}
	if st, _ := os.Stat(filepath.Join(cdir, es[0].Name())); runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Errorf("コードのファイルのモード = %v", st.Mode().Perm())
	}
	if st, _ := os.Stat(cdir); runtime.GOOS != "windows" && st.Mode().Perm() != 0o700 {
		t.Errorf("コードのフォルダのモード = %v", st.Mode().Perm())
	}
	// GET は中継のページだけ。鍵は入れず、コードも使わない
	w := do("GET", "/history?id=s1&code="+code, nil)
	body := w.Body.String()
	if w.Code != 200 || strings.Contains(body, key) || strings.Contains(body, code) || !strings.Contains(body, `<a id="to" href="/history?id=s1">`) ||
		w.Header().Get("Cache-Control") != "no-store" || strings.Count(body, "<script>") != 1 || !strings.Contains(body, "<script>"+hopKeyScript+"</script>") {
		t.Fatalf("GET ?code= = %d %q", w.Code, body)
	}
	for _, c := range []struct {
		name, method, target string
		hdr                  map[string]string
	}{
		{"X-Kiroku なし", "POST", "/?code=" + code, map[string]string{"Origin": "http://localhost:8484"}},
		{"ほかのオリジン", "POST", "/?code=" + code, map[string]string{"X-Kiroku": "1", "Origin": "http://evil.example"}},
		{"Origin: null", "POST", "/?code=" + code, map[string]string{"X-Kiroku": "1", "Origin": "null"}},
		{"?key= といっしょ", "POST", "/?code=" + code + "&key=" + key, ok},
		{"違うコード", "POST", "/?code=" + strings.Repeat("cd", 32), ok},
		{"短いコード", "POST", "/?code=" + code[:63], ok},
		{"大文字", "POST", "/?code=" + strings.ToUpper(code), ok},
		{"最初の値だけを見る", "POST", "/?code=" + strings.Repeat("cd", 32) + "&code=" + code, ok},
		{"空のコード", "POST", "/?code=", ok},
		{"鍵をコードとして", "POST", "/?code=" + key, ok},
		{"コードのファイル名", "POST", "/?code=" + es[0].Name(), ok},
	} {
		if w := do(c.method, c.target, c.hdr); w.Code != 403 || strings.Contains(w.Body.String(), key) {
			t.Errorf("%s: %d %q", c.name, w.Code, w.Body.String())
		}
	}
	// Origin のない POST では換えない（コードも使い切らない）
	r0 := httptest.NewRequest("POST", "/?code="+code, nil)
	r0.Host = "localhost:8484"
	r0.Header.Set("X-Kiroku", "1")
	if w := httptest.NewRecorder(); func() bool { h.ServeHTTP(w, r0); return w.Code != 403 || strings.Contains(w.Body.String(), key) }() {
		t.Error("Origin なしで鍵に換えられた")
	}
	// Host の確かめはコードを使う前（ほかの Host ではコードは残る）
	r := httptest.NewRequest("POST", "/?code="+code, nil)
	r.Host = "evil.example:8484"
	r.Header.Set("X-Kiroku", "1")
	r.Header.Set("Origin", "http://"+r.Host) // 画面からの POST は、ブラウザがいつも Origin を付ける
	if w := httptest.NewRecorder(); func() bool { h.ServeHTTP(w, r); return w.Code != 403 }() {
		t.Error("ほかの Host で通った")
	}
	if _, err := os.Lstat(filepath.Join(cdir, openCodeName("8484", code))); err != nil {
		t.Fatalf("通らなかった問い合わせでコードを使い切った: %v", err)
	}
	// ここまでの失敗では使い切らない。同時に 20 回換えようとしても、1 回だけ鍵が返る
	var mu sync.Mutex
	var wg sync.WaitGroup
	got := 0
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if w := do("POST", "/?code="+code, ok); w.Code == 200 {
				mu.Lock()
				defer mu.Unlock()
				got++
				if w.Body.String() != key || w.Header().Get("Cache-Control") != "no-store" {
					t.Errorf("POST ?code= = %q %q", w.Body.String(), w.Header().Get("Cache-Control"))
				}
			}
		}()
	}
	wg.Wait()
	if got != 1 {
		t.Errorf("鍵が %d 回返った（1 回だけのはず）", got)
	}
	// ほかのポートのコードは使えない
	other, _ := newOpenCode("8485")
	if w := do("POST", "/?code="+other, ok); w.Code != 403 {
		t.Errorf("ほかのポートのコード = %d", w.Code)
	}
	// 期限切れは通さず、次にコードを作るときに片づける（時計が戻って未来の時刻になったものも）
	past, future := time.Now().Add(-openCodeTTL-time.Minute), time.Now().Add(2*time.Minute)
	old, _ := newOpenCode("8484")
	if err := os.Chtimes(filepath.Join(cdir, openCodeName("8484", old)), past, past); err != nil {
		t.Fatal(err)
	}
	if w := do("POST", "/?code="+old, ok); w.Code != 403 {
		t.Errorf("期限切れのコード = %d", w.Code)
	}
	var stale []string
	for _, tm := range []time.Time{past, future} {
		c, _ := newOpenCode("8484")
		p := filepath.Join(cdir, openCodeName("8484", c))
		if err := os.Chtimes(p, tm, tm); err != nil {
			t.Fatal(err)
		}
		stale = append(stale, p)
	}
	if _, err := newOpenCode("8484"); err != nil {
		t.Fatal(err)
	}
	for _, p := range stale {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Errorf("古いコードを片づけていない: %s %v", p, err)
		}
	}
	if runtime.GOOS == "windows" {
		return
	}
	// ほかのユーザーが読めるコードのファイルや、シンボリックリンクは通さない
	loose, _ := newOpenCode("8484")
	if err := os.Chmod(filepath.Join(cdir, openCodeName("8484", loose)), 0o644); err != nil {
		t.Fatal(err)
	}
	link := strings.Repeat("ef", 32)
	if err := os.Symlink(filepath.Join(dir, keyFile), filepath.Join(cdir, openCodeName("8484", link))); err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{loose, link} {
		if w := do("POST", "/?code="+c, ok); w.Code != 403 {
			t.Errorf("%s = %d", c, w.Code)
		}
	}
	// コードのフォルダがシンボリックリンクなら、作りも使いもしない
	planted, _ := newOpenCode("8484")
	elsewhere := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.Rename(cdir, elsewhere); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, cdir); err != nil {
		t.Fatal(err)
	}
	if w := do("POST", "/?code="+planted, ok); w.Code != 403 {
		t.Errorf("リンクのフォルダのコード = %d", w.Code)
	}
	if _, err := newOpenCode("8484"); err == nil {
		t.Error("リンクのフォルダにコードを作った")
	}
}

// ブラウザには鍵つきの URL をそのまま渡さず（プロセスの引数はほかのユーザーにも見える）、本人だけが読める HTML から移る。
func TestOpenWithKey(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "kiroku")
	t.Setenv("KIROKU_CONFIG_DIR", dir)
	var opened []string
	old := openBrowser
	openBrowser = func(target string) error { opened = append(opened, target); return nil }
	defer func() { openBrowser = old }()
	key, _ := serveKey(true)
	if err := openWithKey("http://localhost:8484/"); err != nil {
		t.Fatal(err)
	}
	if len(opened) != 1 || strings.Contains(opened[0], key) || strings.Contains(opened[0], "code") {
		t.Fatalf("ブラウザに渡したもの = %q", opened)
	}
	// 開く HTML には鍵を入れず、使い捨てのコードの URL を入れる（ブラウザの履歴に残るのは、使い終わったコードだけ）
	b, err := os.ReadFile(opened[0])
	m := regexp.MustCompile(`content="0;url=http://localhost:8484/\?code=([0-9a-f]{64})"`).FindStringSubmatch(string(b))
	if err != nil || m == nil || strings.Contains(string(b), key) {
		t.Fatalf("開く HTML = %q %v", b, err)
	}
	if !useOpenCode(m[1], "8484") || useOpenCode(m[1], "8484") {
		t.Error("開く HTML のコードが、1 回だけ使えるコードになっていない")
	}
	if st, _ := os.Stat(opened[0]); runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Errorf("開く HTML のモード = %v", st.Mode().Perm())
	}
}

// kiroku serve は、そのアドレスで kiroku serve がもう動いていれば、止めずに、動いている画面を鍵つきで開く（5.0 で消した kiroku open の代わり）。
// 動いていなければ開かない。--no-open なら開かずにアドレスだけ。鍵はブラウザのコマンドに渡さない
func TestOpenRunning(t *testing.T) {
	t.Setenv("KIROKU_CONFIG_DIR", filepath.Join(t.TempDir(), "kiroku"))
	var opened []string
	oldOpen, oldLooks := openBrowser, looksLikeServe
	defer func() { openBrowser, looksLikeServe = oldOpen, oldLooks }()
	openBrowser = func(target string) error { opened = append(opened, target); return nil }
	key, _ := serveKey(true)
	running := false
	looksLikeServe = func(addr string) bool {
		if addr != "127.0.0.1:18999" {
			t.Errorf("looksLikeServe(%q)", addr)
		}
		return running
	}
	if ok, err := openRunning("0.0.0.0:18999", true); ok || err != nil || len(opened) != 0 {
		t.Fatalf("動いていないのに開いた: %v %v %q", ok, err, opened)
	}
	running = true
	out := captureOutput(t, func() {
		if ok, err := openRunning("127.0.0.1:18999", false); !ok || err != nil {
			t.Fatalf("--no-open: %v %v", ok, err)
		}
	})
	if len(opened) != 0 || !strings.Contains(out, "already running at http://localhost:18999/") {
		t.Errorf("--no-open で開いた、またはアドレスを出さない: %q %q", opened, out)
	}
	captureOutput(t, func() {
		if ok, err := openRunning("127.0.0.1:18999", true); !ok || err != nil {
			t.Fatal(ok, err)
		}
	})
	if len(opened) != 1 || strings.Contains(opened[0], key) {
		t.Errorf("開いたもの = %q", opened)
	}
	if b, err := os.ReadFile(opened[0]); err != nil || strings.Contains(string(b), key) {
		t.Errorf("中継のページに鍵が入っている、または読めない: %v", err)
	}
}

// ポートが使用中のとき、kiroku serve かどうかは鍵を送らずに確かめる（ポートをほかのプログラムが握っていても、鍵を渡さない。セキュリティ）。
// kiroku serve の鍵なしの 403 の案内（英語・日本語）だけを kiroku serve とみなす
func TestLooksLikeServeSendsNoKey(t *testing.T) {
	t.Setenv("KIROKU_CONFIG_DIR", filepath.Join(t.TempDir(), "kiroku"))
	key, _ := serveKey(true)
	for _, c := range []struct {
		name string
		code int
		body string
		want bool
	}{
		{"kiroku serve (en)", 403, lockedPage, true},
		{"kiroku serve (ja)", 403, lockedPageJA, true},
		{"other program", 200, "hello", false},
		{"other 403", 403, "<h1>Forbidden</h1>", false},
	} {
		var got http.Header
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			got = r.Header.Clone()
			w.WriteHeader(c.code)
			io.WriteString(w, c.body)
		}))
		if ok := looksLikeServe(strings.TrimPrefix(srv.URL, "http://")); ok != c.want {
			t.Errorf("%s: %v, want %v", c.name, ok, c.want)
		}
		srv.Close()
		for k, v := range got {
			if strings.Contains(strings.Join(v, " "), key) {
				t.Errorf("%s: the key was sent in %s", c.name, k)
			}
		}
	}
}

// 中継のページは、移るまでの一瞬に白い背景や青いリンクを見せない（背景と文字はローディング画面の背景の色）。
// 移る先はエスケープし、open.html は Referer に鍵つきの URL を出さない。
func TestHopPage(t *testing.T) {
	p := hopPage(`/x?a="><script>`, "")
	for _, want := range []string{`name="color-scheme" content="dark"`, "background:var(--bg);color:var(--bg)", "a{color:inherit;animation:show .3s 2s forwards}"} {
		if !strings.Contains(p, want) {
			t.Errorf("中継のページに %q がない: %s", want, p)
		}
	}
	if strings.Contains(p, "<script>") || !strings.Contains(p, `url=/x?a=&#34;&gt;&lt;script&gt;"`) {
		t.Errorf("移る先をエスケープしていない: %s", p)
	}
	dir := filepath.Join(t.TempDir(), "kiroku")
	t.Setenv("KIROKU_CONFIG_DIR", dir)
	old := openBrowser
	openBrowser = func(string) error { return nil }
	defer func() { openBrowser = old }()
	if err := openWithKey("http://localhost:8484/"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "open.html"))
	if !strings.Contains(string(b), `<meta name="referrer" content="no-referrer">`) || !strings.Contains(string(b), "color:var(--bg)") {
		t.Errorf("open.html = %s", b)
	}
}

// 中継のあとに移る先は、いつもこのサイトの中（ブラウザがタブ・改行を読み飛ばしたり \ を / と読んだりしても // にならない）
func TestHopTargetStaysOnSite(t *testing.T) {
	for _, p := range []string{"/", "//evil", "/\\evil", "/\t/evil", "/\r/evil", "/\\\t\\evil", "/\x7f/evil", "/a/\tb", "/x y"} {
		to := hopTarget(p)
		if !strings.HasPrefix(to, "/") || strings.HasPrefix(to, "//") || strings.HasPrefix(to, "/\\") || strings.ContainsFunc(to, func(c rune) bool { return c < 0x20 || c == 0x7f || c == '\\' }) {
			t.Errorf("hopTarget(%q) = %q", p, to)
		}
		// ブラウザと同じく、タブと改行を除いてもこのサイトの中
		if s := strings.NewReplacer("\t", "", "\r", "", "\n", "").Replace(to); strings.HasPrefix(s, "//") {
			t.Errorf("hopTarget(%q) = %q becomes %q in a browser", p, to, s)
		}
	}
	if got := hopTarget("/a/b"); got != "/a/b" {
		t.Errorf("plain path = %q", got)
	}
}

// 鍵のないブラウザーへの案内と、以前の版の ?key= への案内は、--lang があればその言語、なければ Accept-Language の言語にする
// （画面の showLocked と同じ文）。
func TestLockedPageLanguage(t *testing.T) {
	key := strings.Repeat("a", 64)
	const lockedEN, lockedJA = "Open kiroku with its key", "鍵を付けて kiroku を開いてください"
	const oldEN, oldJA = "This address no longer opens kiroku", "このアドレスでは kiroku を開けません"
	for _, c := range []struct{ lang, al, locked, old string }{
		{"", "ja,en;q=0.8", lockedJA, oldJA},
		{"", "ja-JP", lockedJA, oldJA},
		{"", "en-US,ja;q=0.5", lockedEN, oldEN},
		{"", "", lockedEN, oldEN},
		{"en", "ja-JP", lockedEN, oldEN},
		{"ja", "en-US", lockedJA, oldJA},
		{"ja", "", lockedJA, oldJA},
		{"fr", "ja-JP", lockedJA, oldJA}, // 知らない言語は指定なしと同じ
	} {
		h := requireKey("127.0.0.1:8484", key, c.lang, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		for target, want := range map[string]string{"/data.json": c.locked, "/?key=" + key: c.old} {
			req := httptest.NewRequest("GET", "http://127.0.0.1:8484"+target, nil)
			req.Header.Set("Accept-Language", c.al)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), want) {
				t.Errorf("--lang %q, Accept-Language %q, %s: %d %q, want %q", c.lang, c.al, target, rec.Code, rec.Body.String(), want)
			}
		}
	}
	if !strings.Contains(hopKeyScript, "もう一度 kiroku serve を実行してください") {
		t.Error("中継のページに日本語の知らせがない")
	}
}

// 鍵のない案内のページは、画面や loading.html と同じく暗い（白い背景と青いリンクにしない）。
// <style> は CSP のハッシュで許したものだけで、スクリプトはない。
func TestLockedPageDark(t *testing.T) {
	hash := regexp.MustCompile(`style-src ('sha256-[A-Za-z0-9+/=]+')`)
	for name, p := range map[string]string{"lockedPage": lockedPage, "lockedPageJA": lockedPageJA, "oldKeyPage": oldKeyPage, "oldKeyPageJA": oldKeyPageJA} {
		for _, want := range []string{`<meta name="color-scheme" content="dark">`, "color-scheme:dark", "--bg:#141218", "html{background:var(--bg)}", "a{color:var(--acc)}", "--acc:#d0bcff",
			`<meta http-equiv="Content-Security-Policy" content="` + lockedCSP + `">`} {
			if !strings.Contains(p, want) {
				t.Errorf("%s に %q がない: %s", name, want, p)
			}
		}
		styles := regexp.MustCompile(`(?s)<style>(.*?)</style>`).FindAllStringSubmatch(p, -1)
		m := hash.FindStringSubmatch(p)
		if len(styles) != 1 || m == nil || m[1] != cspHash(styles[0][1]) {
			t.Errorf("%s の <style> が CSP のハッシュと合わない: %v %v", name, styles, m)
		}
		if strings.Contains(p, "<script") || strings.Contains(p, "style=") || !strings.Contains(lockedCSP, "default-src 'none'") || strings.Contains(lockedCSP, "unsafe-inline") {
			t.Errorf("%s にスクリプトかインラインのスタイルがある、または CSP がゆるい: %s", name, p)
		}
	}
}

// 中継のページ（?code=）は、--lang を <html data-lang> で渡す（ValidLang のものだけ。スクリプトの外なので CSP のハッシュは同じ）。
func TestHopKeyPageLang(t *testing.T) {
	key := strings.Repeat("a", 64)
	for lang, want := range map[string]string{"": `data-lang=""`, "en": `data-lang="en"`, "ja": `data-lang="ja"`, `x"><script>`: `data-lang=""`} {
		h := requireKey("127.0.0.1:8484", key, lang, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", "http://127.0.0.1:8484/?code="+strings.Repeat("c", 64), nil))
		body := rec.Body.String()
		if !strings.Contains(body, `<html lang="en" `+want+`>`) || strings.Count(body, "<script>") != 1 || !strings.Contains(body, "<script>"+hopKeyScript+"</script>") {
			t.Errorf("--lang %q: %q", lang, body)
		}
		if got := hopKeyPage("/", lang); !strings.Contains(got, want) {
			t.Errorf("hopKeyPage(%q) = %q", lang, got)
		}
	}
	if strings.Contains(hopKeyScript, "kiroku:lang") {
		t.Error("中継のページが、以前の版で選んだ言語（kiroku:lang）をまだ読む")
	}
}

// 中継のページの言語は、画面（state.js の LANG）と同じ順で決まる（?lang=、--lang、ブラウザーの言語。以前の版で選んだ言語は使わない）。
// web の TestLoadingLangMatchesView と同じく、両方を node で動かして比べる。
func TestHopKeyLangMatchesView(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node がないので省略")
	}
	state, err := os.ReadFile(filepath.Join("internal", "web", "js", "state.js")) // TestMain がリポジトリの直下に移る
	if err != nil {
		t.Fatal(err)
	}
	lf := func(x string) string { return strings.ReplaceAll(x, "\r\n", "\n") } // Windows のチェックアウトは CRLF
	view := regexp.MustCompile(`(?s)const LANGS = .*?\}\)\(\);\n`).FindString(lf(string(state)))
	pick := regexp.MustCompile(`(?s)const pick = \(\) => \{.*?\};\n  const ja = `).FindString(hopKeyScript)
	if view == "" || pick == "" {
		t.Fatal("state.js の LANG か hopKeyScript の pick が見つからない")
	}
	pick = strings.TrimSuffix(pick, "\n  const ja = ")
	args, _ := json.Marshal([]string{view + "return LANG;", "const q = new URLSearchParams(location.search);\n" + pick + "return pick();"})
	code := `const [view, pick] = ` + string(args) + `;
const viewLang = new Function("location", "navigator", "localStorage", "__LANG__", view);
const hopLang = new Function("location", "navigator", "localStorage", "document", pick);
let bad = 0;
for (const q of ["", "?lang=ja", "?lang=en", "?lang=fr"]) for (const flag of ["", "en", "ja"]) for (const nav of ["en-US", "ja-JP", "ja", ""]) for (const saved of [null, "ja", "en"]) {
  const loc = {search: q}, nv = {languages: nav ? [nav] : [], language: nav}, ls = {getItem: k => k === "kiroku:lang" && saved ? JSON.stringify(saved) : null};
  const v = viewLang(loc, nv, ls, flag), h = hopLang(loc, nv, ls, {documentElement: {dataset: {lang: flag}}});
  const want = ["en", "ja"].includes(q.slice(6)) ? q.slice(6) : flag || (nav.startsWith("ja") ? "ja" : "en");
  if (v !== want || h !== want) { bad++; console.error(JSON.stringify({q, flag, nav, saved}), "view", v, "hop", h, "want", want); }
}
if (bad) process.exit(1);
`
	f := filepath.Join(t.TempDir(), "lang.js")
	if err := os.WriteFile(f, []byte(code), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(node, f).CombinedOutput(); err != nil {
		t.Errorf("中継のページと画面で言語が違う:\n%s", out)
	}
}

// ブラウザを開くコマンドを起動できないとき（xdg-open のない Linux など）は、開いたと言わずにエラーを返し、
// 代わりに開くファイル（本人しか読めない open.html）を言う
func TestOpenWithKeyReportsBrowserFailure(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "kiroku")
	t.Setenv("KIROKU_CONFIG_DIR", dir)
	old := openBrowser
	openBrowser = func(string) error { return errors.New(`exec: "xdg-open": executable file not found in $PATH`) }
	defer func() { openBrowser = old }()
	err := openWithKey("http://localhost:8484/")
	if err == nil || !strings.Contains(err.Error(), "xdg-open") || !strings.Contains(err.Error(), filepath.Join(dir, "open.html")) {
		t.Fatalf("openWithKey = %v, want the launch error and the path of open.html", err)
	}
}

// 合っている ?key=（以前の版のアドレス）が来たら、ページと同じく、ターミナルにも 1 度だけ鍵の変え方を出す（その鍵はブラウザーの
// 履歴に残っているので）。鍵そのものは出さない。違う鍵では何も出さない（鍵を当てられたかを知らせない）。鍵は変えない
func TestOldKeyWarnsInTerminal(t *testing.T) {
	var out bytes.Buffer
	oldW := logw
	logw = &out
	t.Cleanup(func() { logw = oldW })
	oldKeyWarn = sync.Once{}
	t.Cleanup(func() { oldKeyWarn = sync.Once{} })
	key := strings.Repeat("ab", 32)
	h := requireKey("127.0.0.1:8484", key, "", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	logw = io.Discard // 最初の読み込みが終わったあと（live.start）と同じ。警告はそれでも出る
	get := func(target string) int {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", target, nil)
		r.Host = "127.0.0.1:8484"
		h.ServeHTTP(w, r)
		return w.Code
	}
	if get("/?key="+strings.Repeat("cd", 32)) != http.StatusForbidden || out.Len() != 0 {
		t.Fatalf("違う鍵で出した: %q", out.String())
	}
	for range 2 {
		if get("/?key="+key) != http.StatusForbidden {
			t.Fatal("合っている ?key= を受け付けた")
		}
	}
	s := out.String()
	if strings.Count(s, "?key=") != 1 || !strings.Contains(s, "serve-key") || strings.Contains(s, key) {
		t.Errorf("ターミナル = %q, want 1 度だけ、鍵を含まない警告", s)
	}
}
