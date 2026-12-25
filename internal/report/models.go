package report

import (
	"sort"
	"time"

	"github.com/MichinaoShimizu/kiroku/internal/core"
)

// ModelUse は、1 日（Day）の 1 つのモデルの使い方（画面の「モデル」）。
// 応答ごとに、その応答の時刻とモデルで数える（サマリーのモデル別と同じ）。トークンは内訳も持ち、
// 画面が「自分のトークンの配分で、ほかのモデルならいくらか」を計算できるようにする。
// 直近の何日かは画面が自分の時計で決めて足す（デモの時刻ずらし・期間だけのファイル・開いた日に合わせるため。週と月の集計と同じ考え）。
type ModelUse struct {
	Day       float64 `json:"day"`           // その日の 0 時（この PC の時間帯。UNIX 秒）
	Model     string  `json:"model"`         // 履歴のモデル ID
	Key       string  `json:"key,omitempty"` // 当たった料金表のキー（料金表になければ空）
	Cost      float64 `json:"cost"`
	Credits   float64 `json:"credits,omitempty"`
	Responses float64 `json:"responses"`
	In        float64 `json:"in"`
	Out       float64 `json:"out"`
	CW        float64 `json:"cw"`   // キャッシュ書き込み（5 分）
	CW1h      float64 `json:"cw1h"` // キャッシュ書き込み（1 時間）
	CR        float64 `json:"cr"`
}

// ModelDays は、いちばん新しい記録の日から days 日前までの、日とモデルごとの使い方。
// 日の古い順、同じ日は推定費用の多い順（同じならトークン、クレジットの多い順）。
func ModelDays(data []*core.Session, days int) []ModelUse {
	last := 0.0
	for _, d := range data {
		for _, e := range d.UEv {
			if t := evTime(d, e.T); t > last {
				last = t
			}
		}
		for _, c := range d.CEv {
			if t := evTime(d, c.T); t > last {
				last = t
			}
		}
	}
	if last == 0 {
		return []ModelUse{}
	}
	lt := time.Unix(int64(last), 0)
	ws := unix(AddDays(Midnight(lt.Year(), lt.Month(), lt.Day(), time.Local), -days))
	return ModelDaysBetween(data, ws, last+1)
}

// ModelDaysBetween は、from 以上 to 未満（UNIX 秒）の、日とモデルごとの使い方（並びは ModelDays と同じ）。
func ModelDaysBetween(data []*core.Session, from, to float64) []ModelUse {
	return modelUses(data, from, to, func(t float64) float64 {
		x := time.Unix(int64(t), 0)
		return unix(Midnight(x.Year(), x.Month(), x.Day(), time.Local))
	})
}

func evTime(d *core.Session, t *float64) float64 {
	if t != nil && *t != 0 {
		return *t
	}
	return d.Start
}

func modelUses(data []*core.Session, ws, we float64, day func(float64) float64) []ModelUse {
	type k struct {
		day   float64
		model string
	}
	by := map[k]*ModelUse{}
	get := func(m string, t float64) *ModelUse {
		key := k{day(t), m}
		u := by[key]
		if u == nil {
			u = &ModelUse{Day: key.day, Model: m, Key: core.ModelKey(m)}
			by[key] = u
		}
		return u
	}
	for _, d := range data {
		for _, e := range d.UEv {
			t := evTime(d, e.T)
			if !(ws <= t && t < we) || e.Model == "" {
				continue
			}
			u := get(e.Model, t)
			u.Responses++
			u.In += e.U.In
			u.Out += e.U.Out
			u.CW += e.U.CW
			u.CW1h += e.U.CW1h
			u.CR += e.U.CR
			if e.Cost != nil {
				u.Cost += *e.Cost
			}
		}
		for _, c := range d.CEv {
			if t := evTime(d, c.T); ws <= t && t < we && c.M != "" {
				get(c.M, t).Credits += c.V
			}
		}
	}
	out := make([]ModelUse, 0, len(by))
	for _, u := range by {
		u.Cost = core.Round(u.Cost, 4)
		u.Credits = core.Round(u.Credits, 3)
		out = append(out, *u)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Day != b.Day {
			return a.Day < b.Day
		}
		if a.Cost != b.Cost {
			return a.Cost > b.Cost
		}
		ta, tb := a.In+a.Out+a.CW+a.CW1h+a.CR, b.In+b.Out+b.CW+b.CW1h+b.CR
		if ta != tb {
			return ta > tb
		}
		if a.Credits != b.Credits {
			return a.Credits > b.Credits
		}
		return a.Model < b.Model
	})
	return out
}
