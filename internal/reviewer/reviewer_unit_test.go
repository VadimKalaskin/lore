package reviewer

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/VadimKalaskin/lore/internal/config"
	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/service"
)

func testContext() service.ReviewContext {
	conf := float32(0.8)
	d := domain.Node{ID: uuid.MustParse("01900000-0000-7000-8000-000000000001"), Kind: domain.KindConvention,
		Title: "Run pint before commit", Body: "pint --test on changed files", Evidence: "always run pint",
		CreatedBy: "ingest:session", Confidence: &conf, Attrs: json.RawMessage(`{"category":"code_style"}`)}
	return service.ReviewContext{
		Draft: d, Project: "global",
		Similar: []service.ContextNode{
			{ID: uuid.MustParse("01900000-0000-7000-8000-00000000000a"), Kind: domain.KindConvention, Title: "Run pint on changed PHP files", Project: "be"},
			{ID: uuid.MustParse("01900000-0000-7000-8000-00000000000b"), Kind: domain.KindDecision, Title: "Use Laravel", Project: "be"},
		},
		Conventions: []string{"[must, testing, global] Write tests"},
		Projects:    []string{"be", "mobile"},
		Examples: []service.ReviewExample{{Outcome: "reject", Reason: "session chatter",
			Draft: service.ContextNode{Kind: domain.KindNote, Title: "Fixed the build", Project: "global"}}},
	}
}

func TestPromptFile(t *testing.T) {
	if v := PromptVersion(); v == "unknown" || v == "" {
		t.Fatalf("prompt_version = %q", v)
	}
	var schema map[string]any
	if err := json.Unmarshal([]byte(Schema()), &schema); err != nil {
		t.Fatalf("schema is not JSON: %v", err)
	}
	ins := Instructions()
	for _, want := range []string{"never", "needs_human", "rescope", "merge_into", "language of the draft"} {
		if !strings.Contains(ins, want) {
			t.Errorf("instructions lack %q", want)
		}
	}
}

func TestInputHasEveryContextPart(t *testing.T) {
	in := Input(testContext())
	for _, want := range []string{
		"<draft>", "kind: convention", "scope: global", "Run pint before commit", "always run pint", "extractor_confidence: 0.80",
		"<similar_active_nodes", "01900000-0000-7000-8000-00000000000a", "<conventions_in_effect", "Write tests",
		"<projects", "be, mobile", "<past_decisions", "owner decision: reject — session chatter", "Fixed the build",
	} {
		if !strings.Contains(in, want) {
			t.Errorf("input lacks %q:\n%s", want, in)
		}
	}
}

func TestParseValidates(t *testing.T) {
	c := testContext()
	cases := []struct {
		name, raw, verdict string
		wantHuman          bool
	}{
		{"approve with patch", `{"verdict":"approve","confidence":0.8,"reason":"ok","patch":{"title":"Run pint"}}`, "approve", false},
		{"reject", `{"verdict":"reject","confidence":0.95,"reason":"chatter"}`, "reject", false},
		{"merge into same kind", `{"verdict":"merge","confidence":0.9,"reason":"same","merge_into":"01900000-0000-7000-8000-00000000000a"}`, "merge", false},
		{"merge into other kind", `{"verdict":"merge","confidence":0.9,"reason":"x","merge_into":"01900000-0000-7000-8000-00000000000b"}`, "", true},
		{"merge into unknown", `{"verdict":"merge","confidence":0.9,"reason":"x","merge_into":"01900000-0000-7000-8000-0000000000ff"}`, "", true},
		{"rescope", `{"verdict":"rescope","confidence":0.9,"reason":"be only","rescope_to":"be"}`, "rescope", false},
		{"rescope unknown", `{"verdict":"rescope","confidence":0.9,"reason":"x","rescope_to":"nope"}`, "", true},
		{"rescope to same", `{"verdict":"rescope","confidence":0.9,"reason":"x","rescope_to":"global"}`, "", true},
		{"bad verdict", `{"verdict":"maybe","confidence":0.5,"reason":"x"}`, "", true},
		{"confidence out of range", `{"verdict":"reject","confidence":1.5,"reason":"x"}`, "", true},
		{"missing confidence", `{"verdict":"reject","reason":"x"}`, "", true},
		{"empty reason", `{"verdict":"reject","confidence":0.5,"reason":" "}`, "", true},
		{"unknown field", `{"verdict":"reject","confidence":0.5,"reason":"x","extra":1}`, "", true},
		{"patch with status", `{"verdict":"approve","confidence":0.5,"reason":"x","patch":{"status":"active"}}`, "", true},
		{"not json", `I think reject`, "", true},
		{"fenced", "```json\n{\"verdict\":\"needs_human\",\"confidence\":0.3,\"reason\":\"unclear\"}\n```", "needs_human", false},
	}
	for _, tc := range cases {
		got := Parse([]byte(tc.raw), c)
		if tc.wantHuman {
			if got.Verdict != service.VerdictNeedsHuman || !strings.HasPrefix(got.Reason, "invalid reviewer output") || got.Confidence != 0 {
				t.Errorf("%s: %+v, want needs_human with the error", tc.name, got)
			}
			continue
		}
		if got.Verdict != tc.verdict || got.DraftID != c.Draft.ID || got.PromptVersion != PromptVersion() {
			t.Errorf("%s: %+v", tc.name, got)
		}
	}
	got := Parse([]byte(`{"verdict":"reject","confidence":0.9,"reason":"x","patch":{"title":"y"},"merge_into":"01900000-0000-7000-8000-00000000000a"}`), c)
	if got.Patch != nil || got.MergeInto != nil {
		t.Fatalf("patch/merge_into must be dropped from a reject: %+v", got)
	}
}

func TestEligibleNeverApproves(t *testing.T) {
	cfg := config.DefaultReviewer()
	cfg.Mode = config.ReviewerAuto
	cfg.AutoActions = []string{"reject", "merge", "rescope"}
	if ok, _ := Eligible(cfg, service.VerdictApprove, 1); ok {
		t.Fatal("approve must never be eligible")
	}
	if ok, _ := Eligible(cfg, service.VerdictNeedsHuman, 1); ok {
		t.Fatal("needs_human must not be eligible")
	}
	if ok, _ := Eligible(cfg, service.VerdictReject, 0.89); ok {
		t.Fatal("below threshold must not be eligible")
	}
	if ok, _ := Eligible(cfg, service.VerdictReject, 0.9); !ok {
		t.Fatal("reject at the threshold is eligible")
	}
	cfg.AutoActions = []string{"reject"}
	if ok, why := Eligible(cfg, service.VerdictMerge, 0.99); ok || !strings.Contains(why, "auto_actions") {
		t.Fatalf("merge outside auto_actions: %v %s", ok, why)
	}
}

func TestSampleIsBalancedAndStable(t *testing.T) {
	var h []service.ClosedDraft
	add := func(outcome string, n int) {
		for range n {
			id, _ := uuid.NewV7()
			h = append(h, service.ClosedDraft{Draft: domain.Node{ID: id, CreatedAt: time.Now()}, Outcome: outcome})
		}
	}
	add("approve", 50)
	add("reject", 40)
	add("merge", 3)
	s := Sample(h, 30, time.Time{}, 7)
	count := map[string]int{}
	for _, c := range s {
		count[c.Outcome]++
	}
	if len(s) != 30 || count["merge"] != 3 || count["approve"] < 13 || count["reject"] < 13 {
		t.Fatalf("sample = %v", count)
	}
	again := Sample(h, 30, time.Time{}, 7)
	for i := range s {
		if s[i].Draft.ID != again[i].Draft.ID {
			t.Fatal("same seed must give the same sample")
		}
	}
}

func TestScore(t *testing.T) {
	cases := []EvalCase{
		{Human: "reject", Predicted: "reject", Confidence: 0.95},
		{Human: "reject", Predicted: "reject", Confidence: 0.75},
		{Human: "approve", Predicted: "reject", Confidence: 0.85},
		{Human: "approve", Predicted: "approve", Confidence: 0.9},
		{Human: "merge", Predicted: "reject", Confidence: 0.92},
		{Human: "merge", Predicted: "merge", Confidence: 0.96},
		{Human: "approve", Predicted: "needs_human", Confidence: 0.2},
		{Human: "reject", Predicted: "error"},
	}
	r := Score(cases)
	if r.Matrix["approve"]["reject"] != 1 || r.Matrix["reject"]["reject"] != 2 || r.Errors != 1 {
		t.Fatalf("matrix = %v", r.Matrix)
	}
	if r.Accuracy != 0.5 || r.Coverage != 0.75 {
		t.Fatalf("accuracy %v coverage %v", r.Accuracy, r.Coverage)
	}
	find := func(th float64, v string) ThresholdStat {
		for _, s := range r.Thresholds {
			if s.Threshold == th && s.Verdict == v {
				return s
			}
		}
		t.Fatalf("no stat %v %s", th, v)
		return ThresholdStat{}
	}
	if s := find(0.8, "reject"); s.Predicted != 3 || s.Correct != 1 || s.WrongApproved != 1 {
		t.Fatalf("reject@0.8 = %+v", s)
	}
	if s := find(0.9, "reject+merge"); s.Predicted != 3 || s.Correct != 3 || s.WrongApproved != 0 || s.Precision != 1 {
		t.Fatalf("reject+merge@0.9 = %+v", s)
	}
	if s := find(0.95, "merge"); s.Predicted != 1 || s.Correct != 1 {
		t.Fatalf("merge@0.95 = %+v", s)
	}
}
