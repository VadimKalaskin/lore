package domain

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestNormalizeCommitmentAttrs(t *testing.T) {
	cases := []struct {
		name, in, want, wantErr string
	}{
		{name: "defaults", in: `{"counterparty":"  Aidos "}`,
			want: `{"direction":"i_owe","counterparty":"Aidos","commitment_status":"open","origin":"manual"}`},
		{name: "full", in: `{"direction":"owed_to_me","counterparty":"Marat","due":"2026-10-23","commitment_status":"done","done_at":"2026-10-20T10:00:00+05:00","origin":"call"}`,
			want: `{"direction":"owed_to_me","counterparty":"Marat","due":"2026-10-23","commitment_status":"done","done_at":"2026-10-20T10:00:00+05:00","origin":"call"}`},
		{name: "missing counterparty", in: `{}`, wantErr: "counterparty is required"},
		{name: "blank counterparty", in: `{"counterparty":"  "}`, wantErr: "counterparty is required"},
		{name: "bad direction", in: `{"counterparty":"A","direction":"mine"}`, wantErr: "direction"},
		{name: "bad status", in: `{"counterparty":"A","commitment_status":"closed"}`, wantErr: "commitment_status"},
		{name: "bad origin", in: `{"counterparty":"A","origin":"email"}`, wantErr: "origin"},
		{name: "due must be a date", in: `{"counterparty":"A","due":"2026-10-23T10:00:00Z"}`, wantErr: "due"},
		{name: "due garbage", in: `{"counterparty":"A","due":"friday"}`, wantErr: "due"},
		{name: "bad done_at", in: `{"counterparty":"A","done_at":"yesterday"}`, wantErr: "done_at"},
		{name: "unknown field", in: `{"counterparty":"A","person":"x"}`, wantErr: "allowed fields"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := NormalizeAttrs(KindCommitment, "Send the report", json.RawMessage(c.in))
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
	if KindCommitment.IsServiceKind() {
		t.Fatal("commitment must be writable")
	}
}

func TestCommitmentOverdue(t *testing.T) {
	almaty := time.FixedZone("Asia/Almaty", 5*3600)
	// 00:30 local on the 19th is still the 18th in UTC: the local date counts.
	now := time.Date(2026, 10, 19, 0, 30, 0, 0, almaty)
	cases := []struct {
		name string
		a    CommitmentAttrs
		want bool
	}{
		{"yesterday open", CommitmentAttrs{CommitmentStatus: CommitmentOpen, Due: "2026-10-18"}, true},
		{"today open", CommitmentAttrs{CommitmentStatus: CommitmentOpen, Due: "2026-10-19"}, false},
		{"tomorrow open", CommitmentAttrs{CommitmentStatus: CommitmentOpen, Due: "2026-10-20"}, false},
		{"no due", CommitmentAttrs{CommitmentStatus: CommitmentOpen}, false},
		{"done late", CommitmentAttrs{CommitmentStatus: CommitmentDone, Due: "2026-01-01"}, false},
		{"cancelled late", CommitmentAttrs{CommitmentStatus: CommitmentCanceled, Due: "2026-01-01"}, false},
		{"unparsable due", CommitmentAttrs{CommitmentStatus: CommitmentOpen, Due: "soon"}, false},
	}
	for _, c := range cases {
		if got := c.a.Overdue(now); got != c.want {
			t.Errorf("%s: overdue = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestStampCommitment(t *testing.T) {
	now := time.Date(2026, 10, 19, 12, 0, 0, 0, time.UTC)
	done, err := StampCommitment(KindCommitment, json.RawMessage(`{"direction":"i_owe","counterparty":"A","commitment_status":"done","origin":"manual"}`), now)
	if err != nil || !strings.Contains(string(done), `"done_at":"2026-10-19T12:00:00Z"`) {
		t.Fatalf("done without done_at = %s %v", done, err)
	}
	kept, _ := StampCommitment(KindCommitment, json.RawMessage(`{"direction":"i_owe","counterparty":"A","commitment_status":"done","done_at":"2026-10-01","origin":"manual"}`), now)
	if !strings.Contains(string(kept), `"done_at":"2026-10-01"`) {
		t.Fatalf("explicit done_at replaced: %s", kept)
	}
	reopened, _ := StampCommitment(KindCommitment, json.RawMessage(`{"direction":"i_owe","counterparty":"A","commitment_status":"open","done_at":"2026-10-01","origin":"manual"}`), now)
	if strings.Contains(string(reopened), "done_at") {
		t.Fatalf("reopened keeps done_at: %s", reopened)
	}
	plan := json.RawMessage(`{"plan_status":"done"}`)
	if got, _ := StampCommitment(KindPlan, plan, now); string(got) != string(plan) {
		t.Fatalf("plan attrs changed: %s", got)
	}
}

func TestCommitmentSummary(t *testing.T) {
	attrs := json.RawMessage(`{"counterparty":"Aidos","due":"2026-10-23"}`)
	if got := DeriveSummary(KindCommitment, "Send the Q3 report", "Body first sentence.", attrs); got != "Aidos — Send the Q3 report — 2026-10-23" {
		t.Fatalf("summary = %q", got)
	}
	if got := DeriveSummary(KindCommitment, "Review PR", "", json.RawMessage(`{"counterparty":"Marat"}`)); got != "Marat — Review PR" {
		t.Fatalf("summary without due = %q", got)
	}
	long := CommitmentSummary("Aidos", strings.Repeat("очень длинное обещание ", 10), "2026-10-23")
	if utf8.RuneCountInString(long) > MaxSummaryRunes || !strings.HasPrefix(long, "Aidos — ") || !strings.HasSuffix(long, " — 2026-10-23") {
		t.Fatalf("long summary = %q (%d runes)", long, utf8.RuneCountInString(long))
	}
}
