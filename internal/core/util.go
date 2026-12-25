// Package core は、どのエージェントの履歴からも同じ形のセッションを組み立てるための部品。
package core

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/klauspost/compress/zstd"
)

// Obj は JSON のオブジェクトを読むための小さな道具。
type Obj = map[string]any

func Map(v any) Obj {
	m, _ := v.(map[string]any)
	return m
}

func List(v any) []any {
	l, _ := v.([]any)
	return l
}

func Str(v any) string {
	s, _ := v.(string)
	return s
}

// Num は数値だけを返す（bool や文字列は 0, false）。
// MaxNum は、履歴から数として受けとる値の大きさの上限。トークン数・額・回数・ミリ秒の時刻（2026 年で約 1.7e12）は
// どれもずっと小さい。これを超える値や NaN・無限大は壊れた・悪意のある記録とみなして読まない
// （1.7e308 のような値を 2 つ足すと +Inf になり、JSON に書けず画面全体が出なくなる）。
const MaxNum = 1e15

// Num は、履歴の JSON の数（float64）。数でないもの、NaN・無限大、MaxNum を超える大きさのものは ok=false。
func Num(v any) (float64, bool) {
	f, ok := v.(float64)
	if !ok || math.IsNaN(f) || math.IsInf(f, 0) || math.Abs(f) > MaxNum {
		return 0, false
	}
	return f, true
}

func NumOr0(v any) float64 {
	f, _ := Num(v)
	return f
}

// Count は、履歴の数のうち負にならないもの（トークン数など）。負の値は壊れた・悪意のある記録とみなして 0 にする。
func Count(v any) float64 { return max(0, NumOr0(v)) }

// Get はネストしたキーをたどる。途中で見つからなければ nil。
func Get(v any, keys ...string) any {
	for _, k := range keys {
		m := Map(v)
		if m == nil {
			return nil
		}
		v = m[k]
	}
	return v
}

// 履歴の時刻としてありえる範囲。外れた時刻（"timestamp": 100 や "0001-01-01T00:00:00Z" など）は読めなかったものとする。
// 1 つでも混ざると、セッションが 1970 年から始まったり（何十年分の週を回して重くなる）、
// 「いちばん古い記録」がおかしくなったりするため。
//   - 下限: 2000-01-01 UTC（AI エージェントの履歴がそれより前にあることはない）
//   - 上限: いまから 1 日先まで（時計のずれやタイムゾーンの書き間違いくらいは許す）
var (
	minTS      = float64(time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC).Unix())
	maxTSAhead = 24 * time.Hour
	nowForTS   = time.Now // テストで差し替える
)

func plausibleTS(sec float64) bool {
	if math.IsNaN(sec) || math.IsInf(sec, 0) {
		return false
	}
	return sec >= minTS && sec <= float64(nowForTS().Add(maxTSAhead).Unix())
}

// unixSec は time.Time を UNIX 秒にする（UnixNano は 1678 年より前や 2262 年より後であふれるので使わない）。
func unixSec(t time.Time) float64 {
	return float64(t.Unix()) + float64(t.Nanosecond())/1e9
}

// ParseTS は ISO 文字列 / UNIX 秒 / UNIX ミリ秒 をすべて UNIX 秒にする。
// 読めないときと、ありえない時刻（plausibleTS）のときは ok=false。
func ParseTS(v any) (float64, bool) {
	t, ok := parseTS(v)
	if !ok || !plausibleTS(t) {
		return 0, false
	}
	return t, true
}

func parseTS(v any) (float64, bool) {
	switch x := v.(type) {
	case nil:
		return 0, false
	case int64: // SQLite の INTEGER 列
		return parseTS(float64(x))
	case int:
		return parseTS(float64(x))
	case []byte:
		return parseTS(string(x))
	case float64:
		if x > 1e12 {
			return x / 1000, true
		}
		return x, true
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return 0, false
		}
		if isInt(s) {
			n, err := strconv.ParseInt(s, 10, 64)
			if err != nil {
				return 0, false
			}
			return parseTS(float64(n))
		}
		for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999999Z07:00"} {
			if t, err := time.Parse(layout, strings.Replace(s, " ", "T", 1)); err == nil {
				return unixSec(t), true
			}
		}
		for _, layout := range []string{"2006-01-02T15:04:05.999999999", "2006-01-02T15:04", "2006-01-02"} {
			if t, err := time.ParseInLocation(layout, strings.Replace(s, " ", "T", 1), time.Local); err == nil {
				return unixSec(t), true
			}
		}
	}
	return 0, false
}

func isInt(s string) bool {
	s = strings.TrimPrefix(s, "-")
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// TextOf は content（文字列 or ブロック配列）から人が書いた文字だけ取り出す。
func TextOf(content any) string {
	switch c := content.(type) {
	case string:
		return c
	case []any:
		var parts []string
		for _, b := range c {
			m := Map(b)
			if m == nil {
				continue
			}
			if Str(m["type"]) == "text" {
				if t := Str(m["text"]); t != "" {
					parts = append(parts, t)
				}
			} else if Str(m["kind"]) == "text" { // Kiro CLI
				if t, ok := m["data"].(string); ok && t != "" {
					parts = append(parts, t)
				}
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

// ReadJSONL は 1 行ずつ JSON を読む。壊れた行は飛ばす。名前が .zst で終わるファイルは zstd で圧縮されたものとして読む。
// 開けない・途中で読めなくなったときはエラーを返す（それまでに読めた行は fn に渡してある）。
// MaxLine より長い行と、.zst の中の値が MaxValues より多い行は飛ばして続きを読み、最後にそのことをエラーで返す（読めないファイルとして知らせる）。
// ふつうのファイルでないもの（名前つきパイプなど）は開かずにエラーを返す（OpenRegular）。
func ReadJSONL(path string, fn func(Obj)) error {
	return ReadJSONLBad(path, fn, nil)
}

// ReadJSONLBad は ReadJSONL と同じ。bad が nil でなければ、JSON のオブジェクトとして読めなかった行を数える
// （kiroku serve --check の「Format check」）。空白だけの行と、改行で終わっていない最後の行（エージェントが書いている途中）は数えない。
func ReadJSONLBad(path string, fn func(Obj), bad *int) error {
	f, err := OpenRegular(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if strings.HasSuffix(path, ".zst") {
		d, err := NewZstdFileReader(f)
		if err != nil {
			return err
		}
		defer d.Close()
		return readJSONLFrom(d, fn, bad, true)
	}
	return readJSONLFrom(f, fn, bad, false)
}

// NewZstdFileReader は、.zst のファイルを、ほどいた大きさが上限（zstdLimit）に収まり、行が多すぎない（zstdFreeLines）ときだけ
// 読む NewZstdReader。そうでなければ ErrZstdTooLarge か ErrZstdTooManyLines を返し、行を 1 つも渡さない。上限まで読んでから知らせると、数百 KB の展開爆弾でも
// 1 GiB 分の行を読んで覚え、何 GiB ものメモリと何十秒もかけたうえ、読めないと言ったファイルの中身を画面に出していた。
// 先に中身を捨てながら最後までほどいて大きさと行の数を確かめる（ほどくのは JSON を読むよりずっと速い。200 MiB で 0.1 秒ほど）。
// ほかの読めなさ（壊れた .zst）は、今までどおり読めたところまでを読む。
func NewZstdFileReader(f *os.File) (*ZstdReader, error) {
	z, err := NewZstdReader(f)
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		z.Close()
		return nil, err
	}
	var lines lineCounter
	_, err = io.Copy(&lines, z)
	z.Close()
	if errors.Is(err, ErrZstdTooLarge) {
		return nil, err
	}
	if int64(lines) > max(zstdFreeLines, fi.Size()) {
		return nil, ErrZstdTooManyLines
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	return NewZstdReader(f)
}

// MaxValues は、.zst の中の 1 行と、文字列に入った JSON（ツールの引数・結果）の、値の数の上限。[{},{},…] のような行は、JSON を読むと元の大きさの何十倍ものメモリを使う
// （62 MiB の 1 行で 3 GB を超える。圧縮すると数 KB）。ほんとうの履歴の大きな行は、長い文や画像（1 つの文字列）で、
// 会話の全体を書き直す Codex の compacted の行でも、値は数十万まで。超えるものは JSON として読まない。圧縮していないファイルの行は、
// 小さなファイルで大きなメモリを使わせられないので数えない（Crew の使用量の記録などを飛ばすと、隠す会話の ID を見落とす）。テストで小さくする。
var MaxValues = 2 << 20

// TooManyValues は、1 行の JSON の値が MaxValues より多いか（文字列の外の , [ { : を数える。JSON として正しいかは見ない）。
// 値 1 つにこのどれかが 1 つ要るので、MaxValues バイトまでの行は数えなくてよい（ふつうの行の読み込みは遅くならない）。
func TooManyValues[T string | []byte](line T) bool {
	if len(line) <= MaxValues {
		return false
	}
	n := 0
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case ',', '[', '{', ':':
			if n++; n > MaxValues {
				return true
			}
		case '"': // 文字列の終わりまで飛ばす
			for i++; i < len(line) && line[i] != '"'; i++ {
				if line[i] == '\\' {
					i++
				}
			}
		}
	}
	return false
}

// MaxLine は 1 行の上限（バイト）。壊れたファイルやわざと作ったファイルで、メモリを使い切らないため。
// これより長い行は、全部をメモリに読まずに飛ばす。テストで小さくする。
var MaxLine = 64 << 20

// zstd をほどくときのメモリの上限と、窓の大きさの上限（ライブラリの既定は 64 GiB と 512 MiB）。
const (
	zstdMaxMemory = 1 << 30
	zstdMaxWindow = 1 << 28
)

// MaxZstd は、圧縮した履歴（.zst）1 つをほどいた大きさの上限（バイト）。数百 KB でも数 GB にふくらむ .zst（展開爆弾）を
// 最後までほどくと、kiroku serve の読み直しのたびに何十秒も止まる（3 GB で 40 秒ほど）。ほんとうの履歴は、長い会話でも
// ほどいて数十〜数百 MiB（Claude Code の会話・Codex の rollout・Crew の記録）なので、1 GiB はその何倍も上にある。
// 超えたらそこで読むのをやめ、ErrZstdTooLarge を返す（黙って切らず、読めないファイルとして知らせる）。テストで小さくする。
var MaxZstd int64 = 1 << 30

// 小さいのに大きくふくらむ .zst（同じ行のくり返しは 9000 倍ほどになる）を、圧縮した大きさと比べて断るための値。
// MaxZstd に収まっていても、読んだものを覚えるので、128 KB のファイルが何 GB ものメモリを使っていた。
// 小さな .zst の話で、使うメモリの合計の上限ではない（大きなファイルやたくさんのファイルなら、読んだ分だけ使う）。
//   - zstdMaxRatio: 圧縮した大きさの何倍までほどくか（zstdFreeSize までは問わない）。ほんとうの履歴はふつう 10〜20 倍、
//     同じ 20 KB の出力を 5000 回くり返した会話で 300〜500 倍（同じ 80 KB を 3000 回だと 2000 倍を超えて読めないが、まずない）
//   - zstdFreeLines: 行の数がこれを超え、圧縮したバイト数よりも多ければ読まない。メモリを多く使うのは短い記録が何百万行も
//     あるとき。ほんとうの履歴は行ごとに時刻や ID が違うので、1 行に何バイトも要る
const (
	zstdMaxRatio  = 1000
	zstdFreeSize  = 16 << 20
	zstdFreeLines = 100_000
)

// zstdLimit は、圧縮した大きさが size のファイルを、何バイトまでほどいてよいか。
func zstdLimit(size int64) int64 {
	if size >= MaxZstd/zstdMaxRatio { // 掛け算であふれないように、先に比べる
		return MaxZstd
	}
	return min(MaxZstd, max(zstdFreeSize, size*zstdMaxRatio))
}

// ErrZstdTooManyLines は、.zst の行の数が、圧縮した大きさの割に多すぎること（zstdFreeLines）。
var ErrZstdTooManyLines = errors.New("too many lines for its compressed size")

// lineCounter は、書かれた中身の行の数だけを数えて捨てる。
type lineCounter int64

func (c *lineCounter) Write(p []byte) (int, error) {
	*c += lineCounter(bytes.Count(p, []byte{'\n'}))
	return len(p), nil
}

// ErrZstdTooLarge は、.zst をほどいた大きさが上限（MaxZstd か、圧縮した大きさの zstdMaxRatio 倍）を超えたこと。
var ErrZstdTooLarge = errors.New("decompressed size exceeds the limit")

// ZstdReader は、使うメモリとほどく大きさに上限をつけた zstd の読み手（NewZstdReader）。
type ZstdReader struct {
	d     *zstd.Decoder
	limit int64 // 何バイトまでほどいてよいか
	left  int64 // あと何バイトほどいてよいか
}

// NewZstdReader は、使うメモリとほどく大きさに上限をつけた zstd の読み手（履歴のコピーや Codex の圧縮した履歴を読む）。
// ほどく大きさの上限は MaxZstd。r がファイルなら、圧縮した大きさの割にふくらみすぎるものも断る（zstdLimit）。
func NewZstdReader(r io.Reader) (*ZstdReader, error) {
	limit := MaxZstd
	if f, ok := r.(*os.File); ok {
		fi, err := f.Stat()
		if err != nil {
			return nil, err
		}
		limit = zstdLimit(fi.Size())
	}
	// WithDecoderConcurrency(1) で、ほどくのを呼んだゴルーチンの中で行う。ほかのゴルーチンで panic すると kiroku serve ごと
	// 止まるが、同じゴルーチンなら Read の recover で「読めないファイル」として知らせられる。
	d, err := zstd.NewReader(r, zstd.WithDecoderMaxMemory(zstdMaxMemory), zstd.WithDecoderMaxWindow(zstdMaxWindow), zstd.WithDecoderConcurrency(1))
	if err != nil {
		return nil, err
	}
	return &ZstdReader{d: d, limit: limit, left: limit}, nil
}

// ErrZstdPanic は、壊れた .zst をほどく途中でライブラリが panic したこと（GHSA-fpmh-frq8-7rj8 のような不具合）。
var ErrZstdPanic = errors.New("zstd decoder failed")

// Read はほどいた中身を読む。上限を超えるところまで来たら、上限までを返したあと ErrZstdTooLarge を返す。
// ほどく途中の panic は ErrZstdPanic にする（1 つの壊れたファイルで kiroku を止めない）。
func (z *ZstdReader) Read(p []byte) (n int, err error) {
	defer func() {
		if r := recover(); r != nil {
			n, err = 0, fmt.Errorf("%w: %v", ErrZstdPanic, r)
		}
	}()
	return z.read(p)
}

func (z *ZstdReader) read(p []byte) (int, error) {
	if z.left <= 0 {
		// 上限ちょうどで終わるファイルは読めるように、もう 1 バイトあるかだけ確かめる
		var one [1]byte
		for {
			n, err := z.d.Read(one[:])
			if n > 0 {
				if z.limit < MaxZstd {
					return 0, fmt.Errorf("%w of %d MiB for a compressed file of its size", ErrZstdTooLarge, z.limit>>20)
				}
				return 0, fmt.Errorf("%w of %s", ErrZstdTooLarge, sizeLimit64(MaxZstd))
			}
			if err != nil {
				return 0, err
			}
		}
	}
	if int64(len(p)) > z.left {
		p = p[:z.left]
	}
	n, err := z.d.Read(p)
	z.left -= int64(n)
	return n, err
}

// Close は読み手を閉じる（ほどくのに使ったゴルーチンとメモリを返す）。
func (z *ZstdReader) Close() { z.d.Close() }

// ReadLine は改行までの 1 行を読む（改行もふくむ）。max より長い行は long を true にして、中身は持たずに読み飛ばす。
// err は bufio.Reader.ReadBytes と同じ（最後の行に改行がなければ io.EOF といっしょに返す）。
func ReadLine(r *bufio.Reader, max int) (line []byte, long bool, err error) {
	return readLine(r, max, nil)
}

// readLine は ReadLine と同じ。line の後ろに足していく（使い回す入れ物を渡せる）。
func readLine(r *bufio.Reader, max int, line []byte) ([]byte, bool, error) {
	long := false
	for {
		frag, err := r.ReadSlice('\n')
		if !long {
			if len(line)+len(frag) > max {
				long, line = true, nil // ここから先は捨てる
			} else {
				line = append(line, frag...) // frag は次に読むと書きかわるので写す
			}
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		return line, long, err
	}
}

func lineLimit() string { return sizeLimit(MaxLine) }

// sizeLimit は大きさの上限を読みやすく書く（64 MiB など）。
func sizeLimit(n int) string { return sizeLimit64(int64(n)) }

// SizeLimit は sizeLimit の int64 版（1 GiB など。ほかのパッケージのメッセージ用）。
func SizeLimit(n int64) string { return sizeLimit64(n) }

func sizeLimit64(n int64) string {
	if n >= 1<<30 && n%(1<<30) == 0 {
		return fmt.Sprintf("%d GiB", n>>30)
	}
	if n >= 1<<20 && n%(1<<20) == 0 {
		return fmt.Sprintf("%d MiB", n>>20)
	}
	return fmt.Sprintf("%d bytes", n)
}

// lineReaders は ReadJSONLFrom の読み手（1 MiB の入れ物）を使い回す。
// 履歴は小さなファイル（サブエージェントなど）がとても多いので、ファイルごとに作ると、
// 入れ物を 0 で埋めるのとゴミ集めに読み込みの時間の多くを取られてしまう。
var lineReaders = sync.Pool{New: func() any { return bufio.NewReaderSize(nil, 1<<20) }}

// ReadJSONLFrom は ReadJSONL の io.Reader 版（圧縮されたファイルなど）。
// zst は、ほどいた .zst を読むとき。値が MaxValues より多い行を飛ばす（MaxLine より長い行と同じく、最後にエラーで知らせる）。
func ReadJSONLFrom(src io.Reader, fn func(Obj), zst bool) error {
	return readJSONLFrom(src, fn, nil, zst)
}

func readJSONLFrom(src io.Reader, fn func(Obj), bad *int, zst bool) error {
	r := lineReaders.Get().(*bufio.Reader)
	r.Reset(src)
	defer func() {
		r.Reset(nil) // src をつかんだままにしない
		lineReaders.Put(r)
	}()
	skipped, dense := 0, 0
	var buf []byte // 1 行の入れ物。json.Unmarshal は中身を写すので、次の行で使い回せる
	for {
		line, long, err := readLine(r, MaxLine, buf[:0])
		if !long && cap(line) <= 1<<20 { // 大きすぎる行の入れ物は持ち続けない
			buf = line
		}
		if long {
			skipped++
		} else if zst && TooManyValues(line) {
			dense++
		} else if len(line) > 0 {
			var v any
			m := Obj(nil)
			if json.Unmarshal(line, &v) == nil {
				m = Map(v)
			}
			if m != nil {
				fn(m)
			} else if bad != nil && line[len(line)-1] == '\n' && len(bytes.TrimSpace(line)) > 0 {
				*bad++
			}
		}
		if err == io.EOF {
			var errs []string
			if skipped > 0 {
				errs = append(errs, fmt.Sprintf("skipped %d line(s) longer than %s", skipped, lineLimit()))
			}
			if dense > 0 {
				errs = append(errs, fmt.Sprintf("skipped %d line(s) with more than %d JSON values", dense, MaxValues))
			}
			if len(errs) > 0 {
				return errors.New(strings.Join(errs, "; "))
			}
			return nil
		}
		if err != nil { // 読めた行までは fn に渡したうえで、途中で読めなくなったこと（壊れた .zst など）を返す
			return err
		}
	}
}

// MaxJSONFile は ReadJSONFile で読むファイルの大きさの上限（バイト）。ファイル全体が 1 つの JSON なので、MaxLine と同じにする。
// テストで小さくする。
var MaxJSONFile = 64 << 20

// ReadJSONFile は JSON ファイルを読み、読めなかったわけ（開けない・JSON として壊れている）も返す。
// ふつうのファイルでないもの（名前つきパイプなど）は開かず、MaxJSONFile より大きいファイルは全部を読まずにエラーを返す。
func ReadJSONFile(path string) (any, error) {
	f, err := OpenRegular(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, int64(MaxJSONFile)+1))
	if err != nil {
		return nil, err
	}
	if len(b) > MaxJSONFile {
		return nil, fmt.Errorf("file larger than %s", sizeLimit(MaxJSONFile)) // ファイル名は呼ぶ側がつける（fileErr）
	}
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		return nil, err
	}
	return v, nil
}

// Round は Python の round(x, n) と同じく、偶数への丸めを使う。
func Round(x float64, n int) float64 {
	p := math.Pow(10, float64(n))
	return math.RoundToEven(x*p) / p
}

// Runes は先頭 n 文字（コードポイント）までに切る。
func Runes(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

// limitText は、エージェントが返した利用上限（使用量の上限・レート制限）のエラー文。
// 例: "Claude AI usage limit reached|1750000000"、"5-hour limit reached ∙ resets 3pm"、"API Error: 429 …rate_limit_error…"、
// "You've hit your session limit · resets 3:45pm"（weekly・Opus・Sonnet も同じ形）、"You've hit your org's monthly spend limit"、
// "You've hit your team's shared budget"、"API Error: Request rejected (429)"（API キーのレート制限）、
// "Credit balance is too low"・"Credit balance too low · Add funds: https://platform.claude.com/settings/billing"・"Your credit balance is too low to access the Anthropic API."（Console の前払いクレジットが尽きた）、
// "Usage credits ran out before the response was finished."（サブスクリプションの使用量クレジットが応答の途中で尽きた。Claude Code 2.1.328 から）、
// "spend limit reached · resets Dec 1"・"This request exceeds your group's budget. … resets on November 1 at 00:00 UTC."（ゲートウェイの上限）。
// 429 は HTTP の状態コードとして書かれたとき（"API Error: 429"・"(429)"・"status 429"・文の先頭の "429 "）だけ数え、
// "~1,429 tokens" のような数の一部は数えない。
// 出典: https://code.claude.com/docs/en/errors （Usage limits・Credit balance is too low）
var limitText = regexp.MustCompile(`(?i)usage limit|limit reached|limit will reset|hit your [^.\n]{0,40}?(limit|budget)|exceeds your [^.\n]{0,20}?budget|reached your .{0,20}limit|rate[_ ]limit|credit balance (?:is )?too low|usage credits ran out|` +
	`api error:?\s*429\b|\(429\)|\bstatus(?:\s+code)?:?\s*429\b|^\s*429\b|\b429 too many requests`)

// notLimitText は、limitText に当たるが利用上限ではないエラー文。
// "API Error: Server is temporarily limiting requests (not your usage limit)" はサーバー側の一時的な絞り込み、
// "Context limit reached · /compact or /clear to continue" は会話が長すぎるだけで、どちらも使用量の上限ではない。
// "Usage limit reset · continuing automatically"・"Your usage limit has reset" は、上限が解除されて続きを始めた知らせ。
// 出典: https://code.claude.com/docs/en/interactive-mode （Wait for a usage limit to reset）
var notLimitText = regexp.MustCompile(`(?i)not your usage limit|temporarily limiting requests|context limit reached|usage limit (?:has )?reset\b`)

// creditText は、利用上限のエラーのうち、Console の前払いクレジットが尽きたもの（"Credit balance is too low"・"Credit balance too low · Add funds: …"）。
// 時間がたっても解除されず、クレジットを足すまで続く。サブスクリプションの "Usage credits ran out" は含めない。
// 出典: https://code.claude.com/docs/en/errors （Credit balance is too low）
var creditText = regexp.MustCompile(`(?i)credit balance (?:is )?too low`)

// IsCreditLimit は、利用上限のエラー文が、前払いのクレジットが尽きたものかどうか。
func IsCreditLimit(text string) bool { return IsLimitError(text) && creditText.MatchString(text) }

// IsLimitError は、文が利用上限のエラーかどうか。
func IsLimitError(text string) bool {
	return limitText.MatchString(text) && !notLimitText.MatchString(text)
}

// resetText は、利用上限のエラー文にある解除の時刻（"resets " のあと）。
// 例: "You've hit your session limit · resets 3:45pm"、"You've hit your weekly limit · resets Mon 12:00am"、
// "5-hour limit reached ∙ resets 3pm"、"spend limit reached (daily; resets 2026-08-09 00:00 UTC)"、"spend limit reached · resets Dec 1"、
// "… try again after it resets on November 1 at 00:00 UTC."。
// 解除を待って自動で続けるときの "Usage limit reached · continuing automatically at 3:45pm" は、続ける時刻（= 解除の時刻）を拾う。
// 時間帯の名前が括弧で付くこと（"resets 3pm (Asia/Tokyo)"）も考えて読む。曜日・月日・日付・時刻・時間帯の形の文字だけを拾う。
// 出典: https://code.claude.com/docs/en/errors （Usage limits・Spend limit reached）、
// https://code.claude.com/docs/en/interactive-mode （Wait for a usage limit to reset）
var resetText = regexp.MustCompile(`(?i)\b(?:resets|continuing automatically)\s+(?:at\s+|on\s+)?((?:[a-z]{3,9},?\s+)?(?:\d{1,2},?\s+(?:at\s+)?)?(?:\d{4}-\d{2}-\d{2}\s+)?\d{1,2}(?::\d{2})?(?:\s?[ap]m)?(?:\s+UTC)?(?:\s+\([a-z_]+(?:/[a-z_+-]+){0,2}\))?)`)

// LimitReset は、利用上限のエラー文にある解除の時刻の文（"3:45pm"、"Mon 12:00am" など）。なければ空。
// 日付や時間帯がないことが多いので、時刻には直さず、書いてあるとおりの文を返す。
func LimitReset(text string) string {
	m := resetText.FindStringSubmatch(text)
	if m == nil {
		return ""
	}
	return strings.Join(strings.Fields(m[1]), " ")
}

// privateDirSwap はテストだけが使う（確かめたあと、権限を変える前にフォルダを入れかえる）。
var privateDirSwap func(dir string)

// PrivateDir は、履歴を入れるフォルダ dir を作り、ほかの人が開けないようにする（0700）。
// MkdirAll はもうあるフォルダの権限を変えないので、ほかの人が開けるときは 0700 に直す
// （中のファイルは 0600 でも、ファイル名に会話の id やプロジェクトの場所が出るため）。
// シンボリックリンクはたどらない（リンクの先の権限は変えない）。確かめたあとでリンクに入れかえられても、
// 権限は開いたフォルダ（OpenDirNoLink）に対して変えるので、リンクの先は変えない。Windows では権限を使わないので作るだけ。
func PrivateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		return nil
	}
	r, fi, err := OpenDirNoLink(dir)
	if errors.Is(err, ErrLink) {
		return nil // リンクの先は変えない（使う側がリンクかを確かめる）
	}
	if err != nil {
		return err
	}
	defer r.Close()
	if privateDirSwap != nil {
		privateDirSwap(dir)
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return r.Chmod(".", 0o700)
	}
	return nil
}
