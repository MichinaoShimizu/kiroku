package core

import (
	"encoding/json"
	"strings"
	"testing"
)

// 前払いのクレジットが尽きた上限（"Credit balance is too low"）は、ほかの上限と同じく数えたうえで、
// その時刻を limitCredit に残す（画面が「解除を待つ」上限と分けて言えるように）。続けて出たもの（1 分以内）は 1 回にまとめ、
// サブスクリプションの "Usage credits ran out" や、上限でない残高の知らせは含めない。どれもなければ JSON に出さない。
func TestBuilderCreditLimit(t *testing.T) {
	for _, s := range []string{"Credit balance is too low", "Credit balance too low · Add funds: https://platform.claude.com/settings/billing",
		`API Error: 400 {"type":"error","error":{"type":"invalid_request_error","message":"Your credit balance is too low to access the Anthropic API."}}`} {
		if !IsCreditLimit(s) {
			t.Errorf("IsCreditLimit(%q) = false, want true", s)
		}
	}
	for _, s := range []string{"Usage credits ran out before the response was finished.", "You've hit your session limit · resets 3:45pm", "Credit balance is low · consider enabling auto-reload"} {
		if IsCreditLimit(s) {
			t.Errorf("IsCreditLimit(%q) = true, want false", s)
		}
	}

	at := func(v float64) *float64 { return &v }
	b := NewBuilder("Claude Code", "s1")
	b.Tick(at(1000))
	b.LimitError(at(2000), "You've hit your session limit · resets 3:45pm")
	b.LimitError(at(5000), "Credit balance is too low")
	b.LimitError(at(5030), "Credit balance too low · Add funds: https://platform.claude.com/settings/billing") // 同じ 1 回
	b.LimitError(at(9000), "Credit balance is too low")
	b.LimitError(nil, "Credit balance is too low")
	s := b.Finish(15)
	if got := s.Limits; len(got) != 3 || got[0] != 2000 || got[1] != 5000 || got[2] != 9000 {
		t.Errorf("limits = %v, want [2000 5000 9000]", got)
	}
	if got := s.LimitCredit; len(got) != 2 || got[0] != 5000 || got[1] != 9000 {
		t.Errorf("limitCredit = %v, want [5000 9000]", got)
	}
	if got := strings.Join(s.LimitResets, "|"); got != "3:45pm||" {
		t.Errorf("limitResets = %q, want %q", got, "3:45pm||")
	}
	raw, _ := json.Marshal(s)
	if !strings.Contains(string(raw), `"limitCredit":[5000,9000]`) {
		t.Errorf("limitCredit が JSON にない: %s", raw)
	}

	b = NewBuilder("Claude Code", "s2")
	b.Tick(at(1000))
	b.LimitError(at(2000), "Usage credits ran out before the response was finished.")
	raw, _ = json.Marshal(b.Finish(15))
	if !strings.Contains(string(raw), `"limits":[2000]`) || strings.Contains(string(raw), "limitCredit") {
		t.Errorf("クレジットが尽きた上限がなければ limitCredit を出さない: %s", raw)
	}
}
