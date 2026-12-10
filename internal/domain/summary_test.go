package domain

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestDeriveSummary(t *testing.T) {
	cases := []struct {
		name  string
		kind  Kind
		body  string
		attrs string
		want  string
	}{
		{"convention rule", KindConvention, "Long body.", `{"rule":"Use ACME-xxx prefixes"}`, "Use ACME-xxx prefixes"},
		{"first sentence", KindDecision, "# ADR\n\nWe use pgvector. Because it is local.", `{}`, "We use pgvector."},
		{"list body", KindNote, "- port is 5433\n- user lore", `{}`, "port is 5433 user lore"},
		{"no sentence end", KindNote, "just words", `{}`, "just words"},
		{"version dot", KindNote, "Go 1.26 is required. Really.", `{}`, "Go 1.26 is required."},
		{"empty body → decision", KindDecision, "", `{"decision":"Pick X. Not Y."}`, "Pick X."},
		{"empty body → goal", KindPlan, "  ", `{"goal":"Ship P3"}`, "Ship P3"},
		{"nothing", KindProject, "", `{"slug":"x"}`, ""},
		{"russian", KindDecision, "AI-ассистент ходит по WebSocket. Дальше детали.", `{}`, "AI-ассистент ходит по WebSocket."},
	}
	for _, c := range cases {
		if got := DeriveSummary(c.kind, "", c.body, []byte(c.attrs)); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestClip(t *testing.T) {
	long := strings.Repeat("слово ", 40)
	got := Clip(long, MaxSummaryRunes)
	if utf8.RuneCountInString(got) > MaxSummaryRunes || !strings.HasSuffix(got, "слово…") {
		t.Fatalf("got %q (%d runes)", got, utf8.RuneCountInString(got))
	}
	if Clip("short", 10) != "short" {
		t.Fatal("short changed")
	}
	if got := Clip(strings.Repeat("x", 200), 10); got != "xxxxxxxxx…" {
		t.Fatalf("no spaces: %q", got)
	}
}
