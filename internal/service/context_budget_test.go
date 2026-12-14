package service_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/VadimKalaskin/lore/internal/service"
)

// A project with many must-rules still shows its decisions: rules take at
// most their share of the budget, the most specific and the most
// consequential first, and the bundle says how to get the rest (ADR-0010).
func TestContextBindingRulesShare(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	for i := range 40 {
		remember(t, w.svc, service.WriteInput{Kind: "convention", Title: fmt.Sprintf("Style rule %02d keeps the code base consistent everywhere", i),
			Project: "be", Attrs: json.RawMessage(`{"category":"code_style","enforcement":"must"}`), Force: true})
	}
	remember(t, w.svc, service.WriteInput{Kind: "convention", Title: "Never push to master without the owner's approval",
		Project: "be", Attrs: json.RawMessage(`{"category":"review","enforcement":"must"}`)})
	remember(t, w.svc, service.WriteInput{Kind: "convention", Title: "Bridge handlers return typed WS errors",
		Project: w.beDir + "/src/bridge", Attrs: json.RawMessage(`{"category":"api_contract","enforcement":"must"}`)})
	remember(t, w.svc, service.WriteInput{Kind: "decision", Title: "Use cursor pagination for invoices",
		Body: "Offsets broke on concurrent inserts.", Project: "be"})

	res, err := w.svc.Context(ctx, service.ContextInput{Project: w.beDir + "/src/bridge", MaxTokens: 1200})
	if err != nil {
		t.Fatal(err)
	}
	md := res.Markdown
	if res.Tokens > 1200 || !res.Truncated {
		t.Fatalf("tokens %d, truncated %v:\n%s", res.Tokens, res.Truncated, md)
	}
	if !strings.Contains(md, "Use cursor pagination for invoices") {
		t.Fatalf("decision crowded out by must-rules:\n%s", md)
	}
	if !strings.Contains(md, "more binding rule(s) did not fit the budget and still apply: call lore_conventions") {
		t.Fatalf("no pointer to the cut rules:\n%s", md)
	}
	// Component rule first, then the approval rule, then style.
	comp, review, style := strings.Index(md, "Bridge handlers"), strings.Index(md, "Never push to master"), strings.Index(md, "Style rule")
	if comp < 0 || review < 0 || style < 0 || comp > review || review > style {
		t.Fatalf("binding order component %d, review %d, style %d:\n%s", comp, review, style, md)
	}

	// The hint quotes the caller's path verbatim, even with a percent sign.
	odd, err := w.svc.Context(ctx, service.ContextInput{Project: w.beDir + "/src/bridge/50%off", MaxTokens: 1200})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(odd.Markdown, "%!") || !strings.Contains(odd.Markdown, "50%off") {
		t.Fatalf("hint with %% in the path:\n%s", odd.Markdown)
	}

	// The SessionStart bundle obeys its budget too.
	sess, err := w.svc.SessionContext(ctx, w.beDir)
	if err != nil {
		t.Fatal(err)
	}
	if sess.Tokens > service.SessionStartTokens || !strings.Contains(sess.Markdown, "Never push to master") {
		t.Fatalf("session bundle %d tokens:\n%s", sess.Tokens, sess.Markdown)
	}
}
