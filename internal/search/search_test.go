package search

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/store/dbq"
)

func TestFTSQuery(t *testing.T) {
	cases := map[string][2]string{
		"какие WS actions у ассистента": {"какие or у or ассистента", "ws or actions"},
		`"exact phrase" -minus OR x`:    {"", "exact or phrase or minus or x"},
		"assistant-gateway":             {"", "assistant or gateway"},
		"ACME-306 миграции":             {"миграции", "acme or 306"},
		"   ":                           {"", ""},
	}
	for in, want := range cases {
		ru, en := ftsQuery(in)
		if ru != want[0] || en != want[1] {
			t.Errorf("ftsQuery(%q) = %q, %q; want %q, %q", in, ru, en, want[0], want[1])
		}
	}
}

func TestSnippet(t *testing.T) {
	if got := snippet("", "line one\n\nline   two"); got != "line one line two" {
		t.Fatalf("got %q", got)
	}
	long := strings.Repeat("я", 500)
	if got := []rune(snippet(long, "")); len(got) != 241 {
		t.Fatalf("len = %d", len(got))
	}
}

func TestFuseRRF(t *testing.T) {
	a, b, c := uuid.New(), uuid.New(), uuid.New()
	fts := []dbq.SearchFTSRow{{ID: a, Title: "A", Snippet: "hl"}, {ID: b, Title: "B"}}
	vec := []dbq.SearchVectorRow{{ID: c, Title: "C", Body: "c body"}, {ID: a, Title: "A"}}
	got := fuse(fts, vec)
	if len(got) != 3 {
		t.Fatalf("len = %d", len(got))
	}
	want := map[uuid.UUID]float64{
		a: 1.0/61 + 1.0/62, // rank 1 in FTS, rank 2 in vectors
		b: 1.0 / 62,
		c: 1.0 / 61,
	}
	for _, cand := range got {
		if math.Abs(cand.rrf-want[cand.id]) > 1e-12 {
			t.Errorf("%s rrf = %v, want %v", cand.title, cand.rrf, want[cand.id])
		}
	}
	// FTS fields (headline snippet) win for nodes found by both.
	if got[0].id != a || got[0].snippet != "hl" {
		t.Fatalf("first = %+v", got[0])
	}
	if got[2].id != c || got[2].body != "c body" {
		t.Fatalf("vector-only = %+v", got[2])
	}
}

func TestSnippetText(t *testing.T) {
	cases := []struct {
		c    candidate
		want string
	}{
		{candidate{summary: "Sum", body: "Body text", snippet: "hl", titleOnly: true}, "Sum"},
		{candidate{summary: "Sum", body: "Body text", snippet: "hl"}, "hl"},
		{candidate{summary: "Sum", body: ""}, "Sum"},
		{candidate{summary: "", body: "Body text", titleOnly: true}, "Body text"},
		{candidate{summary: "Sum", body: "Body text"}, "Body text"}, // vector-only hit
	}
	for i, c := range cases {
		if got := c.c.snippetText(); got != c.want {
			t.Errorf("#%d: got %q, want %q", i, got, c.want)
		}
	}
}

func TestBoost(t *testing.T) {
	now := time.Date(2026, 10, 19, 0, 0, 0, 0, time.UTC)
	s := &Searcher{now: func() time.Time { return now }}
	p, other := uuid.New(), uuid.New()
	cases := []struct {
		name string
		c    candidate
		aff  bool
		want float64
	}{
		{"own project", candidate{kind: domain.KindDecision, projectID: &p}, false, 1.3},
		{"other project", candidate{kind: domain.KindDecision, projectID: &other}, false, 1},
		{"affects project", candidate{kind: domain.KindDecision, projectID: &other}, true, 1.3},
		{"fresh change", candidate{kind: domain.KindChange, updatedAt: now}, false, 1},
		{"30-day-old plan", candidate{kind: domain.KindPlan, updatedAt: now.Add(-30 * 24 * time.Hour)}, false, 0.5},
		{"source", candidate{kind: domain.KindSource}, false, 0.5},
	}
	for _, c := range cases {
		c.c.id = uuid.New()
		got := s.boost(&c.c, &p, map[uuid.UUID]bool{c.c.id: c.aff}, now)
		if math.Abs(got-c.want) > 1e-9 {
			t.Errorf("%s: boost = %v, want %v", c.name, got, c.want)
		}
	}
}
