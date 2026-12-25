package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/MichinaoShimizu/kiroku/internal/core"
	"github.com/MichinaoShimizu/kiroku/internal/report"
	"github.com/MichinaoShimizu/kiroku/internal/source"
	"github.com/MichinaoShimizu/kiroku/internal/web"
)

// snapshot は、ある時点で読んだ履歴の集計。
type snapshot struct {
	data   []*core.Session
	weeks  map[string]*report.Week
	months map[string]*report.Summary
	meta   map[string]any
	rep    []source.Report
	gen    float64 // 読んだ時刻（UNIX 秒）。画面はこれが変わったら取り込み直す
}

// live は kiroku serve の中身。履歴の指紋が変わったときだけ読み直し、最新の集計を配る。
type live struct {
	mu    sync.RWMutex
	snap  snapshot
	html  []byte
	json  []byte                    // /data.json（依頼文と応答の文は入れない。画面を早く出すため）
	texts []byte                    // /texts.json（依頼文と応答の文。画面は data.json で描いてから読む）
	byID  map[string][]sessionTexts // /texts.json?id=…（自動更新で変わった会話の文だけを読む）
	load  func() snapshot
	paths []string // 履歴の場所
	roots []string // /history で見せてよいファイルの場所（履歴の場所と kiroku archive のコピーの場所）
	print io.Writer
	keep  func() error  // 画面から kiroku archive をオンにする（nil ならできない）
	lang  string        // the view's language when the page doesn't choose one (kiroku serve --lang)
	ready bool          // 最初の読み込みが終わったか（mu で守る）。終わるまでは読み込み中の画面と 503 を返す
	fail  error         // 最初の読み込みの失敗（mu で守る）。読み込み中の画面に出す
	prog  *loadProgress // 最初の読み込みの進み具合（読み込み中の画面が /progress で見る）
	// stale は、最初の読み込みのあとの読み直しに失敗し、前の集計のまま答えているか（mu で守る）。/stamp のヘッダーで画面に知らせる
	stale bool
	// prs は kiroku serve --prs の一覧（nil ならオフ。/prs は 404 で、kiroku は GitHub に何も問い合わせない）
	prs *prBoard

	reload sync.Mutex // 読み直しは 1 本ずつ（load の中の loadCache は同時に使えない）
}

func (l *live) refresh() error {
	l.reload.Lock()
	defer l.reload.Unlock()
	snap := l.load()
	if l.prs != nil { // 画面の表示の切り替えに「プルリクエスト」を出す（履歴ではない設定）
		if snap.meta == nil {
			snap.meta = map[string]any{}
		}
		snap.meta["prs"] = true
	}
	// /data.json は依頼文と応答の文を抜いたもの（1 年分の履歴で 19 MB のうち 7 割が文）。文は /texts.json で別に配り、
	// 画面は数字と時刻で先に描いてから読む
	lean, texts := splitTexts(snap.data)
	tjs, err := json.Marshal(texts)
	if err != nil {
		return err
	}
	parts, err := web.Marshal(lean, snap.weeks, snap.months, snap.meta, snap.gen) // /data.json
	if err != nil {
		return err
	}
	// / は鍵なしでも開けるので（requireKey）、HTML には履歴を入れない（画面の骨組み）。画面は鍵を付けて /data.json を読む
	shell, err := web.Marshal([]*core.Session{}, map[string]*report.Week{}, map[string]*report.Summary{}, shellMeta(snap.meta), 0)
	if err != nil {
		return err
	}
	shell.Lang = l.lang
	html, err := shell.HTML(true)
	if err != nil {
		return err
	}
	js := parts.JSON()
	l.mu.Lock()
	byID := make(map[string][]sessionTexts, len(texts.Sessions))
	for _, st := range texts.Sessions {
		byID[st.id] = append(byID[st.id], st)
	}
	l.snap, l.html, l.json, l.texts, l.byID, l.stale = snap, []byte(html), js, tjs, byID, false
	l.mu.Unlock()
	return nil
}

// shellMeta は、画面の骨組み（鍵なしで返す /）の META。履歴から作ったものは入れず、shell（data.json を読むこと）と、
// 履歴ではない設定（デモの時計と --prs）だけにする。
func shellMeta(meta map[string]any) map[string]any {
	out := map[string]any{"shell": true}
	if v, ok := meta["demo"]; ok {
		out["demo"] = v
	}
	if v, ok := meta["prs"]; ok { // --prs（設定）。画面は data.json を待たずにプルリクエストの一覧を読み始める
		out["prs"] = v
	}
	return out
}

// start は最初の読み込みをして、そのあと履歴を見張る（watch）。serveLiveWith が待ち受けを始めてから別の goroutine で呼ぶ。
// 失敗しても止めず、読み込み中の画面にエラーを出して見張りを続ける（履歴が変われば読み直しを試す）。
func (l *live) start(every time.Duration, stop <-chan struct{}) {
	t0 := time.Now()
	// 指紋は読み込みの前に取る。読み込みのあいだ（大きな履歴では数秒）に書かれた履歴も、あとで読み直す
	last := l.fingerprint()
	tracker = l.prog
	err := l.refresh()
	// ここから先の読み直しでは、エージェントごとの行も進み具合も出さない。
	// ready にする前に書きかえるので、/archive からの読み直しとはぶつからない
	logw, tracker = io.Discard, nil
	if err != nil {
		l.mu.Lock()
		l.fail = err
		l.mu.Unlock()
		fmt.Fprintf(l.print, "%s could not read history: %v %s\n", styleFor(l.print).warn("!"), err, styleFor(l.print).dim("(still serving; will try again when history changes)"))
	} else {
		l.markReady()
		fmt.Fprintf(l.print, "%s loaded in %s %s\n", plural(l.count(), "session"), took(time.Since(t0)), styleFor(l.print).dim("(checking for new history every "+every.String()+")"))
	}
	l.watch(last, every, stop)
}

func (l *live) markReady() {
	l.mu.Lock()
	l.ready, l.fail = true, nil
	l.mu.Unlock()
}

// setStale は、読み直しに失敗して前の集計のまま答えているかを覚える。
func (l *live) setStale(v bool) {
	l.mu.Lock()
	l.stale = v
	l.mu.Unlock()
}

// loaded は最初の読み込みが終わったか。まだなら 503 を返して false（fail があればその中身を本文にする）。
func (l *live) loaded(w http.ResponseWriter) bool {
	l.mu.RLock()
	ready, fail := l.ready, l.fail
	l.mu.RUnlock()
	if ready {
		return true
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Retry-After", "1")
	msg := ""
	if fail != nil { // くわしいわけ（ファイルの場所など）は端末に出してあるので、画面には出さない
		msg = "could not read history; see the terminal where kiroku serve runs for details"
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusServiceUnavailable)
	_, _ = io.WriteString(w, msg)
	return false
}

// took は読み込みにかかった時間を短く書く（1 秒未満はミリ秒、それより長いと 0.1 秒まで）。
func took(d time.Duration) time.Duration {
	if d < time.Second {
		return d.Round(time.Millisecond)
	}
	return d.Round(100 * time.Millisecond)
}

func (l *live) fingerprint() string {
	return source.Fingerprint(l.paths)
}

// settler は、履歴の書き込みが落ち着くのを待ってから読み直すための判定。
// エージェントが動いている間は履歴が数秒ごとに追記されるので、変化のたびに全部を読み直すと重い。
// 変化が settle のあいだ止まったら読み直す。書き込みが続いても、最初の変化から max たったら読み直す。
type settler struct {
	settle, max    time.Duration
	pending        bool
	first, changed time.Time
}

// step は 1 回の確認の結果（指紋が変わったか）を受け取り、いま読み直すべきかを返す。
func (s *settler) step(changed bool, now time.Time) bool {
	if changed {
		if !s.pending {
			s.pending, s.first = true, now
		}
		s.changed = now
	}
	if !s.pending || (now.Sub(s.changed) < s.settle && now.Sub(s.first) < s.max) {
		return false
	}
	s.pending = false
	return true
}

// watch は every ごとに指紋を取り、変化が落ち着いたら読み直す（落ち着くまで every の 2 倍、長くても 12 倍）。
// 読み直しは 1 本ずつしか走らない。stop が閉じられたら終わる（テスト用）。
func (l *live) watch(last string, every time.Duration, stop <-chan struct{}) {
	s := settler{settle: 2 * every, max: 12 * every}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
		}
		fp := l.fingerprint()
		changed := fp != last
		last = fp
		if !s.step(changed, time.Now()) {
			continue
		}
		before := l.count()
		if err := l.refresh(); err != nil {
			l.setStale(true) // 端末に出す前に（出たのを見てから /stamp を読んでも、失敗が見えるように）
			fmt.Fprintf(l.print, "%s reload failed: %v\n", styleFor(l.print).warn("!"), err)
			continue
		}
		l.markReady() // 最初の読み込みに失敗していたときは、ここで画面が開けるようになる
		// セッションの数が変わらなければ出さない（開いているセッションへの書き足しのたびに、同じ行が並ばないように）
		if after := l.count(); after != before {
			fmt.Fprintf(l.print, "%s history changed → %d sessions (%+d)\n", time.Now().Format("15:04:05"), after, after-before)
		}
	}
}

func (l *live) count() int {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return len(l.snap.data)
}

func (l *live) handler() http.Handler {
	mux := http.NewServeMux()
	send := func(w http.ResponseWriter, kind string, body []byte) {
		w.Header().Set("Content-Type", kind)
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(body)
	}
	loading := web.LoadingFor(l.lang)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		l.mu.RLock()
		ready := l.ready
		l.mu.RUnlock()
		if !ready { // 読み終わるまでは、stamp を見て読み直す小さな画面
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write(loading)
			return
		}
		l.mu.RLock()
		defer l.mu.RUnlock()
		send(w, "text/html; charset=utf-8", l.html)
	})
	// マニフェスト（アプリとしてインストールするためのもの）。履歴を入れていないので鍵なしで返す（requireKey）
	mux.HandleFunc("/manifest.webmanifest", func(w http.ResponseWriter, r *http.Request) {
		send(w, "application/manifest+json", web.Manifest())
	})
	mux.HandleFunc("/data.json", func(w http.ResponseWriter, r *http.Request) {
		if !l.loaded(w) {
			return
		}
		l.mu.RLock()
		defer l.mu.RUnlock()
		send(w, "application/json", l.json)
	})
	// /texts.json は依頼文と応答の文（splitTexts）。/data.json と同じく鍵が要る。
	// ?id=<セッション ID> を（textsMaxIDs 個まで）付けると、その会話の文だけ（自動更新で変わった会話）
	mux.HandleFunc("/texts.json", func(w http.ResponseWriter, r *http.Request) {
		if !l.loaded(w) {
			return
		}
		ids := r.URL.Query()["id"]
		l.mu.RLock()
		defer l.mu.RUnlock()
		if len(ids) == 0 {
			send(w, "application/json", l.texts)
			return
		}
		if len(ids) > textsMaxIDs {
			http.Error(w, "too many ids", http.StatusBadRequest)
			return
		}
		out := textsJSON{Sessions: []sessionTexts{}}
		seen := map[string]bool{}
		for _, id := range ids {
			if !seen[id] {
				seen[id] = true
				out.Sessions = append(out.Sessions, l.byID[id]...)
			}
		}
		b, err := json.Marshal(out)
		if err != nil {
			http.Error(w, "could not encode", http.StatusInternalServerError)
			return
		}
		send(w, "application/json", b)
	})
	// /history?id=<セッション ID> は、そのセッションの履歴ファイルをそのまま見せる（テキストの履歴だけ）。
	// 読めるのは読み込んだセッションの履歴ファイルだけで、任意のパスは受け付けない。
	mux.HandleFunc("/history", func(w http.ResponseWriter, r *http.Request) {
		if !l.loaded(w) {
			return
		}
		id := r.URL.Query().Get("id")
		l.mu.RLock()
		path := ""
		for _, d := range l.snap.data {
			if d.ID == id {
				path = d.File
				break
			}
		}
		l.mu.RUnlock()
		if path == "" || !(strings.HasSuffix(path, ".jsonl") || strings.HasSuffix(path, ".json") || strings.HasSuffix(path, ".jsonl.zst")) {
			http.NotFound(w, r)
			return
		}
		real, ok := l.allowed(path)
		if !ok {
			http.NotFound(w, r)
			return
		}
		f, err := core.OpenRegular(real) // 名前つきパイプなどは開かない（開くだけで止まる）
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer f.Close()
		var body io.Reader = f
		if strings.HasSuffix(path, ".zst") { // kiroku archive や Codex の圧縮した履歴は、ほどいて見せる
			d, err := core.NewZstdReader(f)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			defer d.Close()
			body = d
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		if _, err := io.Copy(w, body); err != nil && errors.Is(err, core.ErrZstdTooLarge) {
			// ほどいた大きさが上限を超えた .zst は、途中までを全体に見せないよう、応答を切る（ブラウザでは失敗になる）
			l.logf("could not send history file %s: %v\n", termMsg(path), err)
			panic(http.ErrAbortHandler)
		}
	})
	// /edits?id=<セッション ID> は、そのセッションで AI が編集のツールで変えたコードの差分（プロンプトの流れの「コードの変更」）。
	// /history と同じく、読み込んだセッションの履歴ファイルだけを読み、押したときだけ読んで覚えておかない。
	mux.HandleFunc("/edits", func(w http.ResponseWriter, r *http.Request) {
		if !l.loaded(w) {
			return
		}
		id := r.URL.Query().Get("id")
		l.mu.RLock()
		path := ""
		for _, d := range l.snap.data {
			if d.ID == id {
				path = d.File
				break
			}
		}
		l.mu.RUnlock()
		if path == "" || !source.CodeEditFile(path) && !source.SQLiteHistory(path) {
			http.NotFound(w, r)
			return
		}
		real, ok := l.allowed(path)
		if !ok {
			http.NotFound(w, r)
			return
		}
		var edits []core.CodeEdit
		var cut bool
		var err error
		if source.SQLiteHistory(path) { // Kiro CLI（SQLite）は全会話が 1 つのデータベースなので、この会話だけを読む
			edits, cut, err = source.CodeEditsSQLite(real, id)
		} else {
			edits, cut, err = source.CodeEdits(real)
		}
		if err != nil && len(edits) == 0 {
			http.NotFound(w, r)
			return
		}
		if edits == nil {
			edits = []core.CodeEdit{}
		}
		b, err := json.Marshal(struct {
			Edits []core.CodeEdit `json:"edits"`
			Cut   bool            `json:"cut,omitempty"`
		}{edits, cut})
		if err != nil {
			http.Error(w, "could not encode", http.StatusInternalServerError)
			return
		}
		send(w, "application/json", b)
	})
	// /prompt?id=<セッション ID>&i=<何件目> と /reply?… は、HTML には先頭だけを入れた依頼文・応答の全文を返す
	// （依頼の流れの「全文を読み込む」）。
	full := func(pick func(core.Prompt) string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !l.loaded(w) {
				return
			}
			id, i := r.URL.Query().Get("id"), -1
			if n, err := strconv.Atoi(r.URL.Query().Get("i")); err == nil {
				i = n
			}
			text := ""
			l.mu.RLock()
			for _, d := range l.snap.data {
				if d.ID == id {
					if i >= 0 && i < len(d.Prompts) {
						text = pick(d.Prompts[i])
					}
					break
				}
			}
			l.mu.RUnlock()
			if text == "" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			_, _ = io.WriteString(w, text)
		}
	}
	mux.HandleFunc("/prompt", full(func(p core.Prompt) string { return p.Full() }))
	mux.HandleFunc("/reply", full(func(p core.Prompt) string {
		if p.Reply == nil {
			return ""
		}
		return p.Reply.Full()
	}))
	// POST /archive は、画面の「kiroku にコピーを残す」（kiroku serve --archive on と同じ）。新しい集計を返す。
	// ほかのサイトのページから押させないよう、画面だけが付ける X-Kiroku ヘッダーを求める
	// （付けるとブラウザは先に確認の問い合わせ（preflight）をするが、ここは答えないので、ほかのサイトからは送れない）。
	mux.HandleFunc("/archive", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("X-Kiroku") != "1" || r.Header.Get("Origin") != "http://"+r.Host {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if l.keep == nil {
			http.NotFound(w, r)
			return
		}
		if !l.loaded(w) { // 最初の読み込みと重ねて読まない
			return
		}
		// くわしいわけ（ファイルの場所など）は端末に出し、画面には短い文だけを返す
		if err := l.keep(); err != nil {
			l.logf("could not turn on kiroku archive: %v\n", err)
			http.Error(w, "could not turn on kiroku archive; see the terminal where kiroku serve runs for details", http.StatusInternalServerError)
			return
		}
		if err := l.refresh(); err != nil {
			l.logf("reload failed: %v\n", err)
			http.Error(w, "could not read history; see the terminal where kiroku serve runs for details", http.StatusInternalServerError)
			return
		}
		l.mu.RLock()
		defer l.mu.RUnlock()
		send(w, "application/json", l.json)
	})
	// /progress は、読み込み中の画面が見る進み具合（エージェントごとの数とかかった時間、いまの段階）。
	mux.HandleFunc("/progress", func(w http.ResponseWriter, r *http.Request) {
		l.mu.RLock()
		ready, failed := l.ready, l.fail != nil
		l.mu.RUnlock()
		send(w, "application/json", l.prog.json(ready, failed))
	})
	// /prs は、自分に関係する開いているプルリクエスト（kiroku serve --prs のときだけ。prs.go）。
	// GET は、一覧を開いたとき（新しい結果があれば問い合わせない）。POST は「更新」で、/archive と同じく X-Kiroku ヘッダーと同じオリジンを求める。
	mux.HandleFunc("/prs", func(w http.ResponseWriter, r *http.Request) {
		if l.prs == nil {
			http.NotFound(w, r)
			return
		}
		force := false
		switch r.Method {
		case http.MethodGet:
		case http.MethodPost:
			if r.Header.Get("X-Kiroku") != "1" || r.Header.Get("Origin") != "http://"+r.Host {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			force = true
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		// ブラウザが待つのをやめても問い合わせは止めない（止めると、失敗として覚えてしまう。gh には prsTimeout の締め切りがある）
		send(w, "application/json", l.prs.get(context.Background(), force))
	})
	mux.HandleFunc("/stamp", func(w http.ResponseWriter, r *http.Request) {
		if !l.loaded(w) { // 読み込み中の画面は、これが 200 になったら読み直す
			return
		}
		l.mu.RLock()
		defer l.mu.RUnlock()
		if l.stale { // 読み直しに失敗して前の集計のまま。画面は「最終確認」の代わりにそれを出す（くわしいわけは端末だけ）
			w.Header().Set("X-Kiroku-Reload", "failed")
		}
		send(w, "text/plain", []byte(strconv.FormatFloat(l.snap.gen, 'f', -1, 64)))
	})
	return secureHeaders(mux)
}

// secureHeaders は、すべての答えに、ほかのサイトに埋め込ませない・中身の種類を推測させない・
// どこから来たかを送らない、といったヘッダーをつける（kiroku serve の画面は自分のサイトの中だけで動く）。
// Content-Security-Policy は frame-ancestors だけ（ほかの決まりは HTML の中の meta に書く）。
func secureHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Frame-Options", "DENY")
		h.Set("Content-Security-Policy", "frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

// logf は端末に出す（print がなければ何もしない）。
func (l *live) logf(format string, args ...any) {
	if l.print != nil {
		fmt.Fprintf(l.print, format, args...)
	}
}

// allowed は、/history で path を見せてよいか。シンボリックリンクをたどった本当の場所が、
// 読んでいる履歴の場所（roots）の下にあるときだけ見せる（履歴の中身で、ほかのファイルを読ませないため）。
// 見せてよければ、たどった先の場所を返す。
func (l *live) allowed(path string) (string, bool) {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", false
	}
	for _, root := range l.roots {
		if root == "" {
			continue
		}
		if r, err := filepath.EvalSymlinks(root); err == nil {
			root = r
		}
		if within(root, real) {
			return real, true
		}
	}
	return "", false
}

// within は p が root か、その下にあるか。
func within(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	return err == nil && (rel == "." || filepath.IsLocal(rel))
}

// historyRoots は、/history で見せてよい場所: Source が読む場所と、kiroku archive のコピーの場所。
func historyRoots(picked []source.Source) []string {
	var out []string
	for _, s := range picked {
		out = append(out, source.WatchPaths(s)...)
		if k, ok := s.(source.Keeper); ok {
			for _, x := range k.Keep() {
				out = append(out, x.Dst)
			}
		}
	}
	return out
}

// sameOrigin は、ほかのサイトのページから手元の履歴を読まれないようにする（DNS リバインディング対策）。
// Host が、このコンピューターを指す名前（localhost・ループバック・待ち受けている IP・このコンピューターの IP とホスト名）か、
// allow で足した名前のときだけ通す。0.0.0.0 などで外に開いても、よそのサイトが自分のドメインをこのコンピューターに向けて
// 読みに来られないよう、Host は必ず確かめる（同じネットワークのほかの機器から開くのは、本人が選んだことなので通す）。
func sameOrigin(addr string, allow []string, next http.Handler) http.Handler {
	host, port, _ := net.SplitHostPort(addr)
	fixed := []string{"localhost", "127.0.0.1", "::1"}
	if ip := net.ParseIP(host); ip == nil || !ip.IsUnspecified() {
		fixed = append(fixed, host) // 待ち受けている名前・IP
	}
	fixed = append(fixed, allow...)
	ok := func(h string, names []string) bool {
		for _, n := range names {
			if n = strings.ToLower(strings.Trim(n, "[]")); n == "" {
				continue
			}
			if h == strings.ToLower(net.JoinHostPort(n, port)) || (port == "80" && h == n) {
				return true
			}
		}
		return false
	}
	wide := host == "" || net.ParseIP(host) != nil && net.ParseIP(host).IsUnspecified()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := strings.ToLower(r.Host)
		if !ok(h, fixed) && !(wide && ok(h, localNames())) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// localNames は、このコンピューターの IP とホスト名（0.0.0.0 などで待ち受けているときに、ほかの機器から開ける名前）。
// IP は DHCP などで変わるので、そのつど調べる。テストで差しかえる。
var localNames = func() []string {
	var out []string
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok {
				out = append(out, n.IP.String())
			}
		}
	}
	if h, err := os.Hostname(); err == nil && h != "" {
		out = append(out, h)
		if !strings.Contains(h, ".") {
			out = append(out, h+".local")
		}
	}
	return out
}

// listenAddr は、ポートだけ（:8485）のときに手元（127.0.0.1）だけで待ち受けるようにする。
// ポートだけを全部のネットワークで待ち受けると、同じネットワークのほかの人から履歴が見えてしまうため。
// 外に開くときは 0.0.0.0:8485 のようにはっきり書く。
func listenAddr(addr string) string {
	if strings.HasPrefix(addr, ":") {
		return "127.0.0.1" + addr
	}
	return addr
}

// viewURL は、待ち受け先 addr の画面の URL（手元やすべてのネットワークで待ち受けるときは localhost）。
func viewURL(addr string) string {
	host, port, _ := net.SplitHostPort(addr)
	if host == "127.0.0.1" || host == "::" || host == "0.0.0.0" || host == "" {
		return "http://localhost:" + port + "/"
	}
	return "http://" + addr + "/"
}

// serveHTTP は待ち受けたポートで srv を動かし、startLive は最初の読み込みと履歴の見張りを別の goroutine で始める
// （どちらもテストで、止められるものに差しかえる）。
var (
	serveHTTP = func(srv *http.Server, ln net.Listener) error { return srv.Serve(ln) }
	startLive = func(l *live, every time.Duration) { go l.start(every, nil) }
)

// newServer は kiroku serve の http.Server。ヘッダーを送らないまま、つなぎっぱなしにする相手で詰まらないよう時間を区切る。
// 履歴ファイル（/history）は大きいことがあるので、書き出しの時間（WriteTimeout）は区切らない。
func newServer(h http.Handler) *http.Server {
	return &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}
}

// scanWatchPaths は、選んでいない Source のうち source.ClaimScanner のものが調べる場所（Kiro を選んでいないときの Kiro Crew の場所）。
// kiroku serve はここも見張り、変わったら読み直す。あとから中身を残さない会話になった Crew の会話（session_map の flags、
// 会話の記録の memory_mode、state.json、crew-log）の Codex・Claude Code の写しを、ほかの履歴が変わるのを待たずに隠すため。
// /history で見せてよい場所（historyRoots）には入れない。
func scanWatchPaths(all []source.Source, want map[string]bool) []string {
	var out []string
	for _, s := range all {
		if want[s.Family()] {
			continue
		}
		if w, ok := s.(source.ClaimScanner); ok {
			out = append(out, w.ScanPaths()...)
		}
	}
	return out
}

// looksLikeServe は、addr で答えるのが kiroku serve らしいか。鍵は送らない（ポートをほかのプログラムが握っていても、鍵を渡さない）。
// 鍵のない問い合わせに kiroku serve が返す 403 の案内で見分ける。まねされても、開くときに渡すのは使い捨てのコードだけ（鍵は出さない）
var looksLikeServe = func(addr string) bool {
	// リダイレクトをたどらず、プロキシも使わない（ポートを握るほかのプログラムに、kiroku からほかの URL を取りに行かせない）
	c := http.Client{Timeout: 700 * time.Millisecond, Transport: &http.Transport{Proxy: nil},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	r, err := c.Get("http://" + addr + "/stamp")
	if err != nil {
		return false
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(r.Body, 64<<10))
	return r.StatusCode == http.StatusForbidden && (strings.Contains(string(b), "<h1>Open kiroku with its key</h1>") || strings.Contains(string(b), "<h1>鍵を付けて kiroku を開いてください</h1>"))
}

// probeAddr は、すべてのネットワークで待ち受けるアドレスを、手元から問い合わせるアドレスにする。
func probeAddr(addr string) string {
	if strings.HasPrefix(addr, "0.0.0.0:") {
		return "127.0.0.1:" + strings.TrimPrefix(addr, "0.0.0.0:")
	}
	if strings.HasPrefix(addr, "[::]:") {
		return "127.0.0.1:" + strings.TrimPrefix(addr, "[::]:")
	}
	return addr
}

// openRunning は、addr で kiroku serve がもう動いていれば（鍵は送らずに確かめる）、止めずに、動いている画面を鍵つきで開く（5.0 より前の kiroku open）。
// open が false（--no-open）なら、開かずにアドレスだけ出す。動いていなければ false
func openRunning(addr string, open bool) (bool, error) {
	if !looksLikeServe(probeAddr(addr)) {
		return false, nil
	}
	url := viewURL(addr)
	if !open {
		fmt.Printf("kiroku serve is already running at %s\n", url)
		return true, nil
	}
	if err := openWithKey(url); err != nil {
		return true, err
	}
	fmt.Printf("kiroku serve is already running at %s; opened it in your browser\n", url)
	return true, nil
}

// serveLiveWith は kiroku serve。allow は Host として受け付ける名前を足すもの、keep は画面から kiroku archive をオンにする関数、
// lang は画面の言語（--lang）、watch は picked のほかに見張る場所（scanWatchPaths）、prs は --prs（自分に関係するプルリクエストを gh で GitHub に問い合わせる）。
// 先に待ち受けてから読む（履歴が多いと最初の読み込みに時間がかかり、その間ポートが開いていないとブラウザが「つながらない」になるため）。
// 読み終わるまでは、読み込み中の画面を出す。
func serveLiveWith(addr string, allow []string, every time.Duration, picked []source.Source, load func() snapshot, keep func() error, open bool, lang string, watch []string, prs bool) error {
	if every < time.Second {
		every = time.Second
	}
	addr = listenAddr(addr)
	ln, err := net.Listen("tcp", addr) // ポートがふさがっていたら、読む前にすぐ止める
	if err != nil {
		if running, err := openRunning(addr, open); running {
			return err
		}
		return fmt.Errorf("could not listen on %s (try another port, e.g. \"kiroku serve :8485\"): %w", addr, err)
	}
	var paths []string
	for _, s := range picked {
		paths = append(paths, source.WatchPaths(s)...)
	}
	paths = append(paths, watch...)
	key, err := serveKey(true)
	if err != nil {
		ln.Close()
		return fmt.Errorf("could not create the key for kiroku serve: %w", err)
	}
	var names []string
	for _, s := range picked {
		names = append(names, s.Name())
	}
	l := &live{load: load, paths: paths, roots: historyRoots(picked), print: logw, keep: keep, prog: newProgress(names), lang: lang}
	if prs {
		l.prs = newPRBoard(l.logf)
	}
	addr = ln.Addr().String()
	url := viewURL(addr)
	st := styleFor(l.print)
	fmt.Fprintf(l.print, "serving %s %s\n", st.bold(url), st.dim("(reading history…; press Ctrl+C to stop)"))
	startLive(l, every)
	fmt.Fprintln(l.print, st.dim("only browsers with its key can open it (to protect it from other users of this computer); run \"kiroku serve\" again to open it in another browser"))
	if prs {
		fmt.Fprintln(l.print, st.dim("--prs: the view has a Pull requests page; kiroku asks GitHub through gh when you open the view in a browser and when you open or refresh that page, and sends nothing from your history"))
	}
	if open {
		if err := openWithKey(url); err != nil {
			fmt.Fprintf(l.print, "could not open a browser: %v\n", err)
		}
	}
	err = serveHTTP(newServer(secureHeaders(sameOrigin(addr, allow, requireKey(l.print, addr, key, lang, l.handler())))), ln)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// textsMaxIDs は /texts.json?id= で一度に頼める会話の数（それより多く変わったら、画面は全部を読む）。
const textsMaxIDs = 50

// sessionTexts は /texts.json の 1 つのセッション: ID と、依頼ごとの [依頼文, 応答の文（なければ null）]。
// 並びは /data.json の sessions と同じ（画面は ID と依頼の数を確かめてから入れる。ID が同じ会話が 2 つあれば、依頼の数で見分ける）。
type sessionTexts struct {
	id    string
	pairs [][2]*string
}

func (t sessionTexts) MarshalJSON() ([]byte, error) {
	return json.Marshal([]any{t.id, t.pairs})
}

// textsJSON は /texts.json の中身。
type textsJSON struct {
	Sessions []sessionTexts `json:"sessions"`
}

// splitTexts は、依頼文と応答の文を抜いたセッション（/data.json 用。もとのセッションは変えず、浅く写したもの）と、
// 抜いた文（/texts.json 用）に分ける。抜いたセッションには文の印（TextHash）を付ける（時刻を変えずに伸びた応答も見分けられるように）。切った長さ（Len）は data.json に残すので、長すぎる依頼の数え方は変わらない。
func splitTexts(data []*core.Session) ([]*core.Session, textsJSON) {
	lean := make([]*core.Session, len(data))
	out := textsJSON{Sessions: make([]sessionTexts, len(data))}
	for i, s := range data {
		c := *s
		h := fnv.New64a()
		c.Prompts = make([]core.Prompt, len(s.Prompts))
		pairs := make([][2]*string, len(s.Prompts))
		for k, p := range s.Prompts {
			text := p.Text
			pairs[k][0] = &text
			fmt.Fprintf(h, "%d:%s\x00", len(text), text)
			p.Text = ""
			if p.Reply != nil {
				r := *p.Reply
				rt := r.Text
				pairs[k][1] = &rt
				fmt.Fprintf(h, "r%d:%s\x00", len(rt), rt)
				r.Text = ""
				p.Reply = &r
			}
			c.Prompts[k] = p
		}
		c.TextHash = fmt.Sprintf("%016x", h.Sum64())
		lean[i], out.Sessions[i] = &c, sessionTexts{id: s.ID, pairs: pairs}
	}
	return lean, out
}
