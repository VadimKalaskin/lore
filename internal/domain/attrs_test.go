package domain

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestNormalizeAttrs(t *testing.T) {
	cases := []struct {
		name    string
		kind    Kind
		title   string
		in      string
		want    string
		wantErr string
	}{
		{name: "convention defaults", kind: KindConvention, title: "Use pint", in: `{"category":"code_style"}`,
			want: `{"category":"code_style","rule":"Use pint","enforcement":"should"}`},
		{name: "convention missing category", kind: KindConvention, in: `{}`, wantErr: "category is required"},
		{name: "convention bad enforcement", kind: KindConvention, in: `{"category":"testing","enforcement":"always"}`, wantErr: "enforcement"},
		{name: "unknown field", kind: KindConvention, in: `{"category":"testing","colour":"red"}`, wantErr: "allowed fields"},
		{name: "empty attrs for decision", kind: KindDecision, in: ``, want: `{}`},
		{name: "decision bad date", kind: KindDecision, in: `{"decided_at":"yesterday"}`, wantErr: "decided_at"},
		{name: "decision alternative without option", kind: KindDecision, in: `{"alternatives":[{"why_not":"x"}]}`, wantErr: "option"},
		{name: "plan default status", kind: KindPlan, in: `{}`, want: `{"plan_status":"active"}`},
		{name: "change default", kind: KindChange, in: `{"breaking":true}`, want: `{"change_type":"behavior","breaking":true}`},
		{name: "change bad type", kind: KindChange, in: `{"change_type":"vibes"}`, wantErr: "change_type"},
		{name: "note default", kind: KindNote, in: `null`, want: `{"note_type":"fact"}`},
		{name: "source requires uri", kind: KindSource, in: `{"content_hash":"x","source_type":"file"}`, wantErr: "uri"},
		{name: "project requires slug", kind: KindProject, in: `{}`, wantErr: "slug"},
		{name: "wrong type", kind: KindChange, in: `{"breaking":"yes"}`, wantErr: "attrs for kind change"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := NormalizeAttrs(c.kind, c.title, json.RawMessage(c.in))
			if c.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), c.wantErr) {
					t.Fatalf("err = %v, want containing %q", err, c.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != c.want {
				t.Fatalf("got %s, want %s", got, c.want)
			}
		})
	}
}

func TestValidateLink(t *testing.T) {
	ok := []struct {
		t        EdgeType
		from, to Kind
	}{
		{EdgeAffects, KindDecision, KindProject},
		{EdgeAffects, KindChange, KindComponent},
		{EdgeDependsOn, KindComponent, KindProject},
		{EdgeDependsOn, KindPlan, KindPlan},
		{EdgeImplements, KindCommit, KindTicket},
		{EdgeDerivedFrom, KindConvention, KindSource},
		{EdgeRelatesTo, KindNote, KindTerm},
	}
	for _, c := range ok {
		if err := ValidateLink(c.t, c.from, c.to); err != nil {
			t.Errorf("%s %s->%s: %v", c.t, c.from, c.to, err)
		}
	}
	bad := []struct {
		t        EdgeType
		from, to Kind
	}{
		{EdgeAffects, KindNote, KindProject},
		{EdgeDependsOn, KindPlan, KindProject},
		{EdgeDerivedFrom, KindNote, KindDecision},
		{EdgeBelongsTo, KindNote, KindProject},
		{EdgeSupersedes, KindDecision, KindDecision},
	}
	for _, c := range bad {
		if err := ValidateLink(c.t, c.from, c.to); err == nil {
			t.Errorf("%s %s->%s must be rejected", c.t, c.from, c.to)
		}
	}
}

func TestEstimateTokens(t *testing.T) {
	if got := EstimateTokens("абв"); got != 1 {
		t.Fatalf("got %d", got)
	}
	if got := EstimateTokens("abcd"); got != 2 {
		t.Fatalf("got %d", got)
	}
	if got := EstimateTokens(""); got != 0 {
		t.Fatalf("got %d", got)
	}
}
