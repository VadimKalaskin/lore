package service_test

import (
	"testing"

	"github.com/VadimKalaskin/lore/internal/service"
)

func TestParseReviewReason(t *testing.T) {
	id := "01900000-0000-7000-8000-000000000001"
	cases := []struct {
		in, outcome, reason string
		target, ok          bool
	}{
		{"review: approve", "approve", "", false, true},
		{"review: approve: auto-triage: ok", "approve", "auto-triage: ok", false, true},
		{"review: edit+approve: edited in inbox", "approve", "edited in inbox", false, true},
		{"review: applied to " + id, "approve", "", true, true},
		{"review: merged into " + id, "merge", "", true, true},
		{"review: reject", "reject", "", false, true},
		{"review: reject: дубль active", "reject", "дубль active", false, true},
		{"review: merge draft " + id, "", "", false, false},
		{"review: rescope to be", "", "", false, false},
		{"review: reopen", "", "", false, false},
		{"update", "", "", false, false},
	}
	for _, c := range cases {
		o, r, tg, ok := service.ParseReviewReason(c.in)
		if o != c.outcome || r != c.reason || (tg != nil) != c.target || ok != c.ok {
			t.Errorf("%q = %q %q %v %v", c.in, o, r, tg, ok)
		}
	}
}
