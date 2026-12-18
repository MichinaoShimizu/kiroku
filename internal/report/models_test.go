package report

import (
	"testing"
	"time"

	"github.com/MichinaoShimizu/kiroku/internal/core"
)

// いちばん新しい記録の日から days 日前までの応答とクレジットを、日と応答ごとのモデルで数える。料金表のキーも付ける。
func TestModelDays(t *testing.T) {
	day := func(d int, h int) float64 { return float64(time.Date(2026, 12, d, h, 0, 0, 0, time.Local).Unix()) }
	t1, t2, t3, old := day(18, 10), day(18, 15), day(17, 9), day(10, 12)
	c1, c2 := 1.5, 0.5
	a := &core.Session{ID: "a", Start: t3, UEv: []core.Event{
		{T: &t1, Model: "claude-opus-5-5-20261101", U: core.Tokens{In: 10, Out: 20, CW: 30, CW1h: 5, CR: 400}, Cost: &c1},
		{T: &t2, Model: "claude-opus-5-5-20261101", U: core.Tokens{Out: 1}},
		{T: &t3, Model: "claude-sonnet-5-5", U: core.Tokens{In: 1, Out: 2}, Cost: &c2},
		{T: &old, Model: "claude-opus-5-5", U: core.Tokens{In: 999}, Cost: &c1}}}
	b := &core.Session{ID: "b", Start: t3, CEv: []core.Credit{{T: &t3, V: 2, M: "auto"}, {T: &old, V: 9, M: "auto"}}}
	got := ModelDays([]*core.Session{a, b}, 3)
	if len(got) != 3 {
		t.Fatalf("got %d rows: %+v", len(got), got)
	}
	d17, d18 := day(17, 0), day(18, 0)
	if got[0].Day != d17 || got[0].Model != "claude-sonnet-5-5" || got[0].Cost != 0.5 {
		t.Errorf("row 0 = %+v", got[0])
	}
	if got[1].Day != d17 || got[1].Model != "auto" || got[1].Key != "" || got[1].Credits != 2 {
		t.Errorf("row 1 = %+v", got[1])
	}
	o := got[2]
	if o.Day != d18 || o.Model != "claude-opus-5-5-20261101" || o.Key != "claude-opus-5-5" || o.Cost != 1.5 || o.Responses != 2 || o.In != 10 || o.Out != 21 || o.CW != 30 || o.CW1h != 5 || o.CR != 400 {
		t.Errorf("opus = %+v", o)
	}
	if n := len(ModelDays(nil, 3)); n != 0 {
		t.Errorf("no history: %d rows", n)
	}
}
