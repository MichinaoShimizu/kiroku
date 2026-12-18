package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"
)

// Lean で証明したモデル（proofs/Kiroku/Replies.lean・Segments.lean）と、Go のコードが同じ答えを返すか。
// testdata/proofs/ の JSON はモデルが書いたもの（proofs/Vectors.lean）。ここが落ちたら、Go に合わせてモデルと証明を直し、
// 書き出し直す（docs/development.md の「Proofs」）。

func readVectors(t *testing.T, name string, v any) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "proofs", name))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, v); err != nil {
		t.Fatal(err)
	}
}

// withReplies が、依頼ごとに「その依頼に属する応答のうち最後のもの」を割り当てるか（proofs/Kiroku/Replies.lean）。
// 応答の文には、読んだ順の番号を入れておき、どの応答が残ったかを見分ける。
func TestWithRepliesMatchesModel(t *testing.T) {
	var cases []struct {
		Prompts []*float64
		Replies []float64
		Want    []*int
	}
	readVectors(t, "replies.json", &cases)
	if len(cases) < 1000 {
		t.Fatalf("only %d cases in testdata/proofs/replies.json", len(cases))
	}
	for _, c := range cases {
		s := NewBuilder("test", "id")
		for _, p := range c.Prompts {
			s.Prompts = append(s.Prompts, Prompt{T: p, Text: "prompt"})
		}
		for k, r := range c.Replies {
			s.replies = append(s.replies, pendingReply{t: &r, turn: k + 1, text: strconv.Itoa(k)})
		}
		out := s.withReplies(s.Prompts)
		got := make([]*int, len(out))
		for i, p := range out {
			if p.Reply != nil {
				k, err := strconv.Atoi(p.Reply.Text)
				if err != nil {
					t.Fatalf("reply text %q", p.Reply.Text)
				}
				got[i] = &k
			}
		}
		if !reflect.DeepEqual(got, c.Want) {
			t.Errorf("prompts %s, replies %v: got %s, the model says %s", times(c.Prompts), c.Replies, ints(got), ints(c.Want))
		}
	}
}

// Segments が、gap より長くあいたところで、そしてそこだけで帯を切るか（proofs/Kiroku/Segments.lean）。
func TestSegmentsMatchesModel(t *testing.T) {
	var cases []struct {
		Times []float64
		Gap   float64
		Want  [][3]float64
	}
	readVectors(t, "segments.json", &cases)
	if len(cases) < 1000 {
		t.Fatalf("only %d cases in testdata/proofs/segments.json", len(cases))
	}
	for _, c := range cases {
		if got := Segments(c.Times, c.Gap); !reflect.DeepEqual(got, c.Want) {
			t.Errorf("Segments(%v, %v) = %v, the model says %v", c.Times, c.Gap, got, c.Want)
		}
	}
}

func times(ts []*float64) string {
	s := "["
	for i, t := range ts {
		if i > 0 {
			s += " "
		}
		if t == nil {
			s += "nil"
		} else {
			s += strconv.FormatFloat(*t, 'f', -1, 64)
		}
	}
	return s + "]"
}

func ints(ks []*int) string {
	s := "["
	for i, k := range ks {
		if i > 0 {
			s += " "
		}
		if k == nil {
			s += "nil"
		} else {
			s += strconv.Itoa(*k)
		}
	}
	return s + "]"
}

// Lean で証明した withReplies の性質を、任意の時刻（小数も）で確かめる: 応答は、その時刻以前の依頼のうち
// (時刻, 順番) でいちばん後のものに属し、依頼に残るのは、属する応答のうち (時刻, 読んだ順) でいちばん後のもの。
// data の 1 バイトが 1 つの時刻（下の 7 ビットを 0.5 秒刻みに。0 は時刻なし）、split で依頼と応答に分ける。
func FuzzWithReplies(f *testing.F) {
	f.Add([]byte{3, 0, 3, 5, 9, 1, 3, 3, 7}, uint8(4))
	f.Add([]byte{1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 2, 2, 2, 2, 2, 2, 2, 2, 2, 2, 2, 2, 2, 2}, uint8(14))
	f.Fuzz(func(t *testing.T, data []byte, split uint8) {
		if len(data) > 64 {
			data = data[:64]
		}
		n := min(int(split), len(data))
		at := func(b byte) float64 { return float64(b&0x7f) / 2 }
		s := NewBuilder("test", "id")
		for _, b := range data[:n] {
			var p *float64
			if b&0x80 == 0 {
				v := at(b)
				p = &v
			}
			s.Prompts = append(s.Prompts, Prompt{T: p})
		}
		var rs []float64
		for k, b := range data[n:] {
			v := at(b) + 0.25
			rs = append(rs, v)
			s.replies = append(s.replies, pendingReply{t: &v, turn: k + 1, text: strconv.Itoa(k)})
		}
		owner := func(r float64) int {
			o := -1
			for i, p := range s.Prompts {
				if p.T != nil && *p.T != 0 && *p.T <= r && (o < 0 || *p.T >= *s.Prompts[o].T) {
					o = i
				}
			}
			return o
		}
		want := make([]int, len(s.Prompts))
		for i := range want {
			want[i] = -1
		}
		for k, r := range rs {
			if o := owner(r); o >= 0 && (want[o] < 0 || r >= rs[want[o]]) {
				want[o] = k
			}
		}
		for i, p := range s.withReplies(s.Prompts) {
			got := -1
			if p.Reply != nil {
				got, _ = strconv.Atoi(p.Reply.Text)
			}
			if got != want[i] {
				t.Fatalf("prompts %s, replies %v: prompt %d shows reply %d, want %d", times(promptTimes(s.Prompts)), rs, i, got, want[i])
			}
		}
	})
}

func promptTimes(ps []Prompt) []*float64 {
	out := make([]*float64, len(ps))
	for i, p := range ps {
		out[i] = p.T
	}
	return out
}

// Lean で証明した Segments の性質を、任意の（並んだ）時刻で確かめる: 帯の数を足すと時刻の数になり、帯の頭は
// その帯の最初の時刻、帯の中の間は gap 以下、帯と帯の間は gap より長く、帯は 1 分以上ある。
func FuzzSegments(f *testing.F) {
	f.Add([]byte{0, 60, 61, 0, 255, 1}, uint16(60))
	f.Fuzz(func(t *testing.T, steps []byte, gapSec uint16) {
		gap := float64(gapSec % 4000)
		ts := []float64{1765000000}
		for i, b := range steps {
			if i >= 64 {
				break
			}
			ts = append(ts, ts[len(ts)-1]+float64(b)*7.5)
		}
		segs := Segments(ts, gap)
		i := 0
		for k, sg := range segs {
			n := int(sg[2])
			if n < 1 || i+n > len(ts) || sg[0] != ts[i] || sg[1] < sg[0]+60 {
				t.Fatalf("Segments(%v, %v) = %v: band %d", ts, gap, segs, k)
			}
			for j := i + 1; j < i+n; j++ {
				if ts[j]-ts[j-1] > gap {
					t.Fatalf("Segments(%v, %v) = %v: band %d has a step over the gap", ts, gap, segs, k)
				}
			}
			if i > 0 && !(ts[i]-ts[i-1] > gap) {
				t.Fatalf("Segments(%v, %v) = %v: band %d starts without a gap", ts, gap, segs, k)
			}
			i += n
		}
		if i != len(ts) {
			t.Fatalf("Segments(%v, %v) = %v: covers %d of %d times", ts, gap, segs, i, len(ts))
		}
	})
}

// promptTimes が、依頼ごとに「次の、より遅い依頼の前に AI が最後に動いた時刻」までを Work、そこから次の依頼までを Wait に
// するか（proofs/Kiroku/PromptTimes.lean）。AI が動いた時刻は、AgentTimes とサブエージェントの終わり（End）に分けて入れる。
// End がないものと 0 のものは数えない。
func TestPromptTimesMatchesModel(t *testing.T) {
	var cases []struct {
		Prompts []*float64
		Agent   []float64
		Want    [][2]float64
	}
	readVectors(t, "prompttimes.json", &cases)
	if len(cases) < 1000 {
		t.Fatalf("only %d cases in testdata/proofs/prompttimes.json", len(cases))
	}
	zero := 0.0
	for _, c := range cases {
		s := NewBuilder("test", "id")
		for _, p := range c.Prompts {
			s.Prompts = append(s.Prompts, Prompt{T: p, Text: "prompt"})
		}
		s.Subagents = append(s.Subagents, Subagent{}, Subagent{End: &zero})
		for k, a := range c.Agent {
			if k%2 == 0 {
				s.AgentTimes = append(s.AgentTimes, a)
			} else {
				s.Subagents = append(s.Subagents, Subagent{End: &a})
			}
		}
		out := s.promptTimes(s.Prompts)
		got := make([][2]float64, len(out))
		for i, p := range out {
			got[i] = [2]float64{p.Work, p.Wait}
		}
		if !reflect.DeepEqual(got, c.Want) {
			t.Errorf("prompts %s, agent %v: got %v, the model says %v", times(c.Prompts), c.Agent, got, c.Want)
		}
	}
}

// Lean で証明した promptTimes の性質を、任意の時刻（小数も）で確かめる。答えは、後ろを 1 つずつ見て次の遅い依頼を探し、
// その前の AI の時刻のいちばん遅いものを探す、まっすぐな書き方と同じになる。
func FuzzPromptTimes(f *testing.F) {
	f.Add([]byte{3, 2, 7, 0x80, 3, 3, 5, 2}, uint8(4))
	f.Fuzz(func(t *testing.T, data []byte, split uint8) {
		if len(data) > 64 {
			data = data[:64]
		}
		n := min(int(split), len(data))
		at := func(b byte) float64 { return float64(b&0x7f) / 2 }
		s := NewBuilder("test", "id")
		for _, b := range data[:n] {
			var p *float64
			if b&0x80 == 0 {
				v := at(b)
				p = &v
			}
			s.Prompts = append(s.Prompts, Prompt{T: p})
		}
		for _, b := range data[n:] {
			s.AgentTimes = append(s.AgentTimes, at(b)+0.25)
		}
		out := s.promptTimes(s.Prompts)
		for i, p := range s.Prompts {
			var work, wait float64
			if p.T != nil && *p.T != 0 {
				next, hasNext := 0.0, false
				for _, q := range s.Prompts[i+1:] {
					if q.T != nil && *q.T != 0 && *q.T > *p.T {
						next, hasNext = *q.T, true
						break
					}
				}
				last, found := 0.0, false
				for _, a := range s.AgentTimes {
					if a > *p.T && (!hasNext || a < next) && (!found || a > last) {
						last, found = a, true
					}
				}
				if found {
					work = Round(last-*p.T, 0)
					if hasNext {
						wait = Round(next-last, 0)
					}
				}
			}
			if out[i].Work != work || out[i].Wait != wait {
				t.Fatalf("prompts %s, agent %v: prompt %d has work %v wait %v, want %v %v",
					times(promptTimes(s.Prompts)), s.AgentTimes, i, out[i].Work, out[i].Wait, work, wait)
			}
		}
	})
}
