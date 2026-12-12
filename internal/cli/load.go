// Package cli は kiroku のコマンド（serve・serve --check・serve --archive・update・help）と、tools/html が使う HTML の書き出し。
// 入口はリポジトリ直下の main.go で、使い方は cli.go（kiroku help）を見てね。
package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/MichinaoShimizu/kiroku/internal/core"
	"github.com/MichinaoShimizu/kiroku/internal/source"
)

var version = "dev" // Main で、ルートの main.go の version を入れる

// addrRe は kiroku serve のあとに書ける待ち受け先（:8484、127.0.0.1:8484、localhost:8484 など）。
var addrRe = regexp.MustCompile(`^[\w.\-\[\]:]*:\d+$`)

// defaultAddr は kiroku serve の待ち受け先。履歴は人に見せたくないものなので、手元からしか開けないようにする。
const defaultAddr = "127.0.0.1:8484"

// logw は読み込みの経過を書く先。serve の読み直しや json -o - では黙らせる。
var logw io.Writer = os.Stderr

func collect(all []source.Source, want map[string]bool, gap int) ([]*core.Session, []source.Report) {
	return collectCached(all, want, gap, nil)
}

// collectCached は collect と同じ。cache があれば、前回から変わっていない履歴は読み直さない（kiroku serve 用）。
func collectCached(all []source.Source, want map[string]bool, gap int, cache *loadCache) ([]*core.Session, []source.Report) {
	var data []*core.Session
	var rep []source.Report
	var picked []source.Source
	for _, s := range all {
		if want[s.Family()] {
			picked = append(picked, s)
		}
	}
	// エージェントどうしは互いに関係なく読めるので、並べて読む（いちばん遅いエージェントの時間で済む）。
	// 同じ会話を 2 度数えないための突き合わせは、読み終えてから all の順に行う
	type result struct {
		outs []loaded
		err  error
		took time.Duration
	}
	res := make([]result, len(picked))
	var wg sync.WaitGroup
	for i, s := range picked {
		wg.Add(1)
		go func() {
			defer wg.Done()
			t0 := time.Now()
			outs, err := cache.load(s, gap)
			res[i] = result{outs, err, time.Since(t0)}
			tracker.agentDone(s.Name(), sessions(outs), res[i].took)
		}()
	}
	wg.Wait()
	// 中身を出してはいけない会話（Kiro Crew の incognito・temporary）は、同じエージェントの別の履歴に残る写し
	// （Kiro CLI の SQLite）も隠す。同じ形の Key を使う別のエージェントのものは隠さないよう、エージェントの家族（Family）が同じものだけ
	withheld := map[string]bool{} // Family + "\x00" + Key
	// ほかのエージェントの履歴に残る写し（Kiro Crew の Codex・Claude Code の backend の会話の、それぞれ自身の記録）は Claim の鍵で隠す
	withheldClaims := map[string]bool{}
	for _, s := range picked {
		if w, ok := s.(source.Withholder); ok {
			for _, key := range w.Withheld() {
				withheld[s.Family()+"\x00"+key] = true
			}
		}
		if w, ok := s.(source.ClaimWithholder); ok {
			for _, c := range w.WithheldClaims() {
				withheldClaims[c] = true
			}
		}
	}
	// 選んでいない Source（--sources codex で Kiro を読まないときの Kiro Crew など）も、ほかのエージェントに残る写しは隠す。
	// all は選んでいないものもふくめて渡す（cli の loader・doctor）
	// 調べるのに読めないファイルがあれば（session_map.json が壊れているなど）、隠しきれていないかもしれないので「Data sources」に出す
	var scanRep []source.Report
	if len(picked) > 0 {
		for _, s := range all {
			if want[s.Family()] {
				continue
			}
			w, ok := s.(source.ClaimScanner)
			if !ok {
				continue
			}
			claims, err := cache.scan(w)
			for _, c := range claims {
				withheldClaims[c] = true
			}
			if err != nil {
				msg := err.Error()
				where := ""
				if ps := w.ScanPaths(); len(ps) > 0 {
					where = ps[0]
				}
				scanRep = append(scanRep, source.Report{Name: crewScanName, Where: where, Error: &msg,
					Detail:   "中身を残さない Kiro Crew の会話を調べきれず、その Codex・Claude Code の写しが中身ごと出ているかもしれない",
					DetailEn: "could not fully check which Kiro Crew conversations are private, so their copies in Codex or Claude Code may be shown in full"})
			}
		}
	}
	// 同じ会話が 2 か所に残っていたら、先に読んだほうを使う。withheld と同じく、エージェントの家族（Family）が同じものだけ
	// （同じ形の Key を使う別のエージェントの会話を落とさないように）
	seen := map[string]bool{} // Family + "\x00" + Key
	// Claim した会話のうち、セッションになったもの（時刻のない空の会話では、ほかの場所の写しを隠さない）
	claimed := map[string]bool{}
	for i := range picked {
		for _, o := range res[i].outs {
			if o.claim != "" && o.sess != nil {
				claimed[o.claim] = true
			}
		}
	}
	handoff := kasHandoffCredits(picked, func(i int) []loaded { return res[i].outs }, claimed)
	for i, s := range picked {
		n, dup, archived, oldest := 0, 0, 0, 0.0
		var ids []string
		_, keeps := s.(source.Keeper)
		outs, err := res[i].outs, res[i].err
		var fm core.Format // 読んだファイルの形の手がかり（ほかの場所と同じ会話だったものも、読んだファイルなので入れる）
		for _, o := range outs {
			fm.Merge(o.format)
			if o.yield != "" && claimed[o.yield] {
				dup++
				if o.key != "" {
					seen[s.Family()+"\x00"+o.key] = true // 同じ会話のほかの写し（Kiro CLI の SQLite）も、譲った先の会話だけを使う
				}
				continue
			}
			if o.key != "" {
				if seen[s.Family()+"\x00"+o.key] {
					dup++
					continue
				}
				seen[s.Family()+"\x00"+o.key] = true
			}
			n++
			if sess := o.sess; sess != nil {
				if cs := handoff[o.claim]; o.claim != "" && len(cs) > 0 {
					sess = withCredits(sess, cs)
					delete(handoff, o.claim) // 同じ鍵の写しが 2 つあっても 1 度だけ
				}
				if o.key != "" && withheld[s.Family()+"\x00"+o.key] || o.claim != "" && withheldClaims[o.claim] {
					// 写しを隠す。sess は kiroku serve のキャッシュにあり、前の画面のデータとしても読まれているので変えない
					data = append(data, source.HideWithheld(sess))
				} else {
					data = append(data, sess)
				}
				ids = append(ids, sess.ID)
				if keeps && strings.HasSuffix(sess.File, ".zst") { // 元が消えて、kiroku archive のコピーから読んだ
					archived++
				}
				if sess.Start > 0 && (oldest == 0 || sess.Start < oldest) {
					oldest = sess.Start
				}
			}
		}
		r := source.Report{Name: s.Name(), N: n, Dup: dup, Archived: archived, Where: s.Where(), Oldest: oldest, IDs: ids, Took: res[i].took,
			Unknown: fm.Unknown, BadLines: fm.Bad, AgentVersion: fm.Version}
		if k, ok := s.(source.Retainer); ok {
			r.Keep = k.Retention()
		}
		if f, ok := s.(source.FormatChecker); ok {
			r.Checked = f.ChecksFormat()
		}
		if d, ok := s.(source.Detailer); ok {
			r.Detail, r.DetailEn = d.Detail(), d.DetailEn()
		}
		if err != nil {
			msg := err.Error()
			r.Error = &msg
			fmt.Fprintf(logw, "  %s %s: skipped unreadable files (%s)\n", styleFor(logw).warn("!"), s.Name(), termMsg(msg))
		}
		rep = append(rep, r)
	}
	logSources(rep, len(data) > 0)
	for _, r := range scanRep {
		fmt.Fprintf(logw, "  %s %s: %s (%s)\n", styleFor(logw).warn("!"), r.Name, r.DetailEn, termMsg(*r.Error))
	}
	rep = append(rep, scanRep...)
	// ディスクに残すもの（diskcache.go）からは、隠した会話を外す。隠すものを調べきれなかったら残さない
	unsure := len(scanRep) > 0
	for i, s := range picked {
		_, w1 := s.(source.Withholder)
		_, w2 := s.(source.ClaimWithholder)
		unsure = unsure || (w1 || w2) && res[i].err != nil
	}
	cache.setWithheld(withheld, withheldClaims, unsure)
	sort.SliceStable(data, func(i, j int) bool { return data[i].Start < data[j].Start })
	return data, rep
}

// kasHandoffCredits は、Kiro Crew の会話が譲る（Yield）KAS の会話の Kiro IDE / CLI (V3) のセッション（"kiro-ide:" の Claim）に
// クレジットがないとき、譲って落とす Crew のセッションのクレジット（Claim の鍵ごと）。Kiro Crew 0.15.0 は KAS の会話のクレジットを
// 会話の記録ではなく使用量の行から数え（usage_store.py の _RECORD_KEEPING_HARNESSES）、KAS の会話の記録にクレジットがないことがあるので、
// 譲っても Crew の行のクレジットは残す。V3 のセッションにクレジットがあれば、同じターンのものなので足さない（2 度数えない）。
func kasHandoffCredits(picked []source.Source, outs func(int) []loaded, claimed map[string]bool) map[string][]core.Credit {
	has := map[string]bool{} // クレジットのある Claim したセッション
	for i := range picked {
		for _, o := range outs(i) {
			if o.claim != "" && o.sess != nil && len(o.sess.CEv) > 0 && o.sess.Credits != 0 {
				has[o.claim] = true
			}
		}
	}
	out := map[string][]core.Credit{}
	for i := range picked {
		for _, o := range outs(i) {
			if o.sess == nil || o.sess.Source != "Kiro Crew" || !strings.HasPrefix(o.yield, "kiro-ide:") || !claimed[o.yield] || has[o.yield] {
				continue
			}
			out[o.yield] = append(out[o.yield], o.sess.CEv...)
		}
	}
	return out
}

// withCredits は、s にクレジット cs を足した写し（s は kiroku serve のキャッシュにあるので変えない）。
func withCredits(s *core.Session, cs []core.Credit) *core.Session {
	c := *s
	c.CEv = append(append([]core.Credit(nil), s.CEv...), cs...)
	total := 0.0
	for _, x := range c.CEv {
		total += x.V
	}
	c.Credits = core.Round(total, 3)
	return &c
}

// crewScanName は、選んでいない Kiro Crew の記録を、中身を残さない会話の写しを隠すために調べたときの「Data sources」の名前。
const crewScanName = "Kiro Crew (private conversations check)"

// sessions は outs のうち、セッションになったもの（時刻のあるもの）の数。
func sessions(outs []loaded) int {
	n := 0
	for _, o := range outs {
		if o.sess != nil {
			n++
		}
	}
	return n
}

// logSources は、読んだエージェントの一覧を logw に書く。履歴があったものだけを並べ、残りは1行にまとめる
// （0 件が並ぶと、serve の address や key の行がその上に押し出されてしまうため）。
// どれも 0 件のときは、どこを探したのか分かるように全部書く。
func logSources(rep []source.Report, found bool) {
	st := styleFor(logw)
	var none []string
	for _, r := range rep {
		if found && r.N == 0 {
			none = append(none, r.Name)
			continue
		}
		fmt.Fprintf(logw, "  %s: %s %s %s\n", r.Name, plural(r.N, "session"), st.dim("("+where(r.Where)+")"), st.dim("in "+took(r.Took).String()))
	}
	if len(none) > 0 {
		fmt.Fprintf(logw, "  %s\n", st.dim("no history yet: "+strings.Join(none, ", ")))
	}
}

func loadPrices(path string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var raw map[string]any
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	for k, v := range raw {
		var p [5]float64
		switch x := v.(type) {
		case []any:
			for i := 0; i < 5 && i < len(x); i++ {
				p[i] = core.NumOr0(x[i])
			}
		case map[string]any:
			for i, n := range []string{"input", "output", "cache_write", "cache_write_1h", "cache_read"} {
				p[i] = core.NumOr0(x[n])
			}
		}
		core.Prices[strings.ToLower(k)] = p
		delete(core.LongPrices, strings.ToLower(k)) // 足した料金はプロンプトの長さによらず使う
	}
	return nil
}

// openBrowser は、ファイルの絶対パスか URL を既定のブラウザで開く。開くコマンド（xdg-open など）を起動できなければ、そのエラーを返す
// （ブラウザのない Linux・WSL・コンテナで、開いたと言わないように）。
var openBrowser = func(target string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", target)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", target)
	default:
		cmd = exec.Command("xdg-open", target)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }() // 終わったプロセスを残さない
	return nil
}

// cleanupOldExe は、Windows で update したときに残る kiroku.exe.old を消す（使っていなければ）。
func cleanupOldExe() { removeOldExe(runtime.GOOS, os.Executable) }

// removeOldExe は cleanupOldExe の中身（テストで OS と実行ファイルを変えられるよう、受け取る）。
func removeOldExe(goos string, executable func() (string, error)) {
	if goos != "windows" {
		return
	}
	if exe, err := executable(); err == nil {
		os.Remove(exe + ".old")
	}
}

// termMsg は、読めなかったファイルのエラー（ファイルの場所など、履歴から来た文字を含む）を端末に出せるようにする（termSafe）。
func termMsg(s string) string { return termSafe(s, 2000) }

// termSafe は、履歴から来た名前を端末にそのまま出せるようにする。制御文字（ESC で始まる色や画面の操作など）と、
// Unicode の書式文字（文字の向きを変える U+202E、幅のない空白など）、行・段落の区切りを取り除き、長い名前は n 文字で切る。
func termSafe(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) {
			return -1
		}
		return r
	}, s)
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	if s == "" {
		return "—"
	}
	return s
}
