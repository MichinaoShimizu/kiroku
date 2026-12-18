package core

import (
	"math"
	"testing"
)

// 使用量の集計（Usage.AddAdvised・Events・SumUsage）を、素直に書いた参照の集計と比べる。
// 参照は、行を全部メッセージ ID ごとに集めてから項目ごとの最大値をとり、料金表（Prices・LongPrices・OpenAIPrices・
// OpenAILongPrices）を直接引いて目安コストを出す。トークンの数は ReadUsage を通さず、作った数から決める。
// さらに、同じ行をもう一度読んでも合計が変わらないこと（履歴は 1 つの応答を何行にも書く）を確かめる。

// fuzzModels は、料金の引き方が違うモデル: 長いコンテキストの料金があるもの（Anthropic・OpenAI）、日付つきの ID、
// 料金表にないもの、数えないもの（<synthetic>）、なし。
var fuzzModels = []string{"claude-haiku-5-5", "claude-sonnet-4-5", "claude-opus-4-1-20250805", "gpt-5.4", "gpt-5-mini", "no-such-model", "<synthetic>", ""}

// fuzzModelName は fuzzModels の ModelName（参照では表で引く）。
var fuzzModelName = map[string]string{"claude-opus-4-1-20250805": "claude-opus-4-1"}

// fuzzAdvisors は、AddAdvised に渡す advisor のモデル（料金表の引き方そのものは比べないので、決まった中から選ぶ）。
var fuzzAdvisors = []string{"", "claude-sonnet-4-5", "claude-haiku-5-5", "no-such-model"}

type fuzzRow struct {
	mid, model string
	t          *float64
	raw        map[string]any
	// 参照が使う、作った値
	tok      Tokens
	mult     float64
	prompt   float64 // usage.iterations の executor の呼び出しが 2 回以上なら、いちばん大きい入力（なければ 0）
	advisors []fuzzAdvisor
}

type fuzzAdvisor struct {
	model string // 呼び出しの model（なければ AddAdvised の advisor）
	tok   Tokens
	mult  float64
}

type byteReader struct {
	b []byte
	i int
}

func (r *byteReader) next() int {
	if r.i >= len(r.b) {
		return 0
	}
	r.i++
	return int(r.b[r.i-1])
}

// fuzzRows は data から行を作る。1 行に 14 バイトほど使い、足りない分は 0 とみなす。
func fuzzRows(data []byte) []fuzzRow {
	r := &byteReader{b: data}
	var rows []fuzzRow
	for len(rows) < 12 && r.i < len(r.b) {
		row := fuzzRow{mid: []string{"", "a", "b", "c"}[r.next()%4], model: fuzzModels[r.next()%len(fuzzModels)], mult: 1}
		flags := r.next()
		in, out, cw5, cw1h, cr := float64(r.next()*2000), float64(r.next()*100), float64(r.next()*1000), float64(r.next()*1000), float64(r.next()*2000)
		ws := float64(r.next() % 4)
		ts := float64(r.next())
		if flags&1 != 0 {
			row.t = &ts
		}
		raw := map[string]any{"input_tokens": in, "output_tokens": out, "cache_read_input_tokens": cr}
		switch {
		case flags&8 == 0: // 書き込みの内訳なし: 合計はすべて 5 分
			raw["cache_creation_input_tokens"] = cw5
			cw1h = 0
		case flags&16 != 0: // 古い Claude Code: 合計を 0 にして内訳だけ
			raw["cache_creation_input_tokens"] = 0.0
			raw["cache_creation"] = map[string]any{"ephemeral_5m_input_tokens": cw5, "ephemeral_1h_input_tokens": cw1h}
		default:
			raw["cache_creation_input_tokens"] = cw5 + cw1h
			raw["cache_creation"] = map[string]any{"ephemeral_5m_input_tokens": cw5, "ephemeral_1h_input_tokens": cw1h}
		}
		if flags&128 != 0 {
			raw["server_tool_use"] = map[string]any{"web_search_requests": ws}
		} else {
			ws = 0
		}
		if flags&2 != 0 {
			raw["speed"] = "fast"
			row.mult *= 2
		}
		if flags&4 != 0 {
			raw["inference_geo"] = "us"
			row.mult *= 1.1
		}
		row.tok = Tokens{In: in, Out: out, CW: cw5, CW1h: cw1h, CR: cr, WebSearches: ws}
		if flags&32 != 0 { // advisor ツール: executor の呼び出し 2 回と advisor の呼び出し 1 回
			p1, p2 := float64(r.next()*4000), float64(r.next()*4000)
			a := fuzzAdvisor{tok: Tokens{In: float64(r.next() * 100), Out: float64(r.next() * 10)}, mult: 1}
			adv := map[string]any{"type": "advisor_message", "input_tokens": a.tok.In, "output_tokens": a.tok.Out}
			if flags&64 != 0 {
				a.model = "claude-opus-4-1"
				adv["model"] = a.model
			}
			if r.next()%2 == 1 {
				adv["speed"] = "fast"
				a.mult = 2
			}
			raw["iterations"] = []any{
				map[string]any{"type": "message", "input_tokens": p1},
				adv,
				map[string]any{"type": "message", "input_tokens": p2},
			}
			row.prompt = max(p1, p2)
			row.advisors = []fuzzAdvisor{a}
		}
		row.raw = raw
		rows = append(rows, row)
	}
	return rows
}

// refEvent は参照の集計の 1 つの応答。
type refEvent struct {
	model  string
	t      float64 // 0 は時刻なし
	tok    Tokens
	mult   float64
	prompt float64
	cost   float64
	priced bool
}

// refAggregate は rows を素直に集計する: キーごとに行を集め、項目ごとの最大値、最初の時刻とモデル、いちばん大きい倍率と
// プロンプトをとり、料金表で目安コストを出す。キーは最初に出た順。メッセージ ID のない行はそれぞれ別の応答。
func refAggregate(rows []fuzzRow, advisor string) []refEvent {
	type entry struct {
		model  string
		t      *float64
		tok    Tokens
		mult   float64
		prompt float64
	}
	var keys []string
	groups := map[string][]entry{}
	add := func(k string, e entry) {
		if _, ok := groups[k]; !ok {
			keys = append(keys, k)
		}
		groups[k] = append(groups[k], e)
	}
	for i, row := range rows {
		mid := row.mid
		if mid == "" {
			mid = "\x01row" + itoa(i) // ほかのどの行とも重ならない
		}
		name := row.model
		if n, ok := fuzzModelName[name]; ok {
			name = n
		}
		add(mid, entry{name, row.t, row.tok, row.mult, row.prompt})
		for j, a := range row.advisors {
			m := a.model
			if m == "" {
				m = advisor
			}
			add(mid+"\x00advisor"+itoa(j), entry{m, row.t, a.tok, a.mult, 0})
		}
	}
	var out []refEvent
	for _, k := range keys {
		var ev refEvent
		for _, e := range groups[k] {
			if ev.model == "" {
				ev.model = e.model
			}
			if ev.t == 0 && e.t != nil {
				ev.t = *e.t
			}
			ev.tok = Tokens{max(ev.tok.In, e.tok.In), max(ev.tok.Out, e.tok.Out), max(ev.tok.CW, e.tok.CW), max(ev.tok.CW1h, e.tok.CW1h), max(ev.tok.CR, e.tok.CR), max(ev.tok.WebSearches, e.tok.WebSearches)}
			ev.mult = max(ev.mult, e.mult)
			ev.prompt = max(ev.prompt, e.prompt)
		}
		if ev.model == "<synthetic>" {
			continue
		}
		var rates [5]float64
		var long *[5]float64
		var over float64
		if p, ok := Prices[ev.model]; ok {
			rates, ev.priced = p, true
			if l, ok := LongPrices[ev.model]; ok {
				long, over = &l.Rates, l.Over
			}
		} else if p, ok := OpenAIPrices[ev.model]; ok {
			rates, ev.priced = p, true
			if l, ok := OpenAILongPrices[ev.model]; ok {
				long, over = &l, OpenAILongContext
			}
		}
		if ev.priced {
			prompt := ev.prompt
			if prompt == 0 {
				prompt = ev.tok.In + ev.tok.CW + ev.tok.CW1h + ev.tok.CR
			}
			if long != nil && prompt > over {
				rates = *long
			}
			ev.cost = (ev.tok.In*rates[0]+ev.tok.Out*rates[1]+ev.tok.CW*rates[2]+ev.tok.CW1h*rates[3]+ev.tok.CR*rates[4])/1e6*ev.mult + ev.tok.WebSearches*WebSearchPrice
		}
		out = append(out, ev)
	}
	return out
}

func costNear(a, b float64) bool { return math.Abs(a-b) <= 1e-9*math.Max(1, math.Abs(b)) }

func FuzzUsage(f *testing.F) {
	f.Add([]byte{
		1, 0, 0x8b, 60, 10, 5, 3, 1, 2, 9, // a: haiku 5.5、長いコンテキストの境目の上、内訳あり、ウェブ検索
		1, 0, 0x01, 40, 20, 5, 3, 1, 2, 9, // 同じ応答のもう 1 行（項目ごとの最大値）
		2, 3, 0x27, 140, 1, 1, 0, 0, 0, 5, 200, 50, 3, 4, 1, // b: gpt-5.4、fast・us、advisor（model なし）
		0, 6, 0, 1, 1, 0, 0, 0, 0, 0, // <synthetic>
		3, 2, 0x79, 1, 1, 1, 1, 1, 0, 0, 1, 1, 1, 1, 0, // c: 日付つきの ID、古い形の内訳、advisor（model あり）
		0, 5, 0, 1, 1, 0, 0, 0, 0, 0, // 料金表にないモデル
	}, uint8(1))
	f.Add([]byte{1, 7, 1, 0, 0, 0, 0, 0, 0, 0, 1, 1, 0, 1, 1, 1, 1, 1, 1, 7}, uint8(0))
	f.Fuzz(func(t *testing.T, data []byte, adv uint8) {
		advisor := fuzzAdvisors[int(adv)%len(fuzzAdvisors)]
		rows := fuzzRows(data)
		read := func(rows []fuzzRow) []Event {
			u := NewUsage()
			for _, r := range rows {
				u.AddAdvised(r.mid, r.t, r.model, advisor, r.raw)
			}
			return u.Events()
		}
		got := read(rows)
		want := refAggregate(rows, advisor)
		if len(got) != len(want) {
			t.Fatalf("%d responses, the reference has %d", len(got), len(want))
		}
		var tot Tokens
		var cost, unpriced float64
		for i, w := range want {
			g := got[i]
			gt := 0.0
			if g.T != nil {
				gt = *g.T
			}
			if g.Model != w.model || gt != w.t || g.U != w.tok || (g.Cost != nil) != w.priced {
				t.Fatalf("response %d: got %s at %v %+v priced %v, the reference has %s at %v %+v priced %v",
					i, g.Model, gt, g.U, g.Cost != nil, w.model, w.t, w.tok, w.priced)
			}
			if w.priced && !costNear(*g.Cost, w.cost) {
				t.Fatalf("response %d (%s, %+v, ×%v, prompt %v): cost %v, the reference has %v", i, w.model, w.tok, w.mult, w.prompt, *g.Cost, w.cost)
			}
			tot = Tokens{tot.In + w.tok.In, tot.Out + w.tok.Out, tot.CW + w.tok.CW, tot.CW1h + w.tok.CW1h, tot.CR + w.tok.CR, tot.WebSearches + w.tok.WebSearches}
			if w.priced {
				cost += w.cost
			} else {
				unpriced += w.tok.Total()
			}
		}
		sum := SumUsage(got)
		if sum.Tokens != tot || sum.Unpriced != unpriced || math.Abs(sum.Cost-cost) > 0.00005+1e-9*cost {
			t.Fatalf("SumUsage = %+v, the reference has %+v cost %v unpriced %v", sum, tot, cost, unpriced)
		}
		// 同じ行（メッセージ ID のあるもの）をもう一度読んでも、合計は変わらない
		again := append([]fuzzRow(nil), rows...)
		for _, r := range rows {
			if r.mid != "" {
				again = append(again, r)
			}
		}
		if s2 := SumUsage(read(again)); s2 != sum {
			t.Fatalf("reading the lines again changed the totals: %+v, then %+v", sum, s2)
		}
	})
}
