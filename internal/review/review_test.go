package review

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/service"
	"github.com/VadimKalaskin/lore/internal/store"
	"github.com/VadimKalaskin/lore/internal/store/storetest"
)

var env *storetest.Env

func TestMain(m *testing.M) { storetest.Main(m, &env) }

func TestEditBufferRoundTrip(t *testing.T) {
	n := domain.Node{Title: "Use pgx", Summary: "Access PostgreSQL through pgx.", Body: "Line 1\n---\nLine 3", Tags: []string{"db"},
		Attrs: json.RawMessage(`{"decision":"pgx"}`)}
	buf, err := EditBuffer(n)
	if err != nil {
		t.Fatal(err)
	}
	p, ok, err := ParseEditBuffer(buf)
	if err != nil || !ok {
		t.Fatalf("parse: %v %v", ok, err)
	}
	if *p.Title != "Use pgx" || *p.Summary != n.Summary || *p.Body != n.Body || (*p.Tags)[0] != "db" || string(p.Attrs) != `{"decision":"pgx"}` {
		t.Fatalf("patch = %q %q %v %s", *p.Title, *p.Body, *p.Tags, p.Attrs)
	}
	if _, ok, _ := ParseEditBuffer([]byte(editHeader + "\n  \n")); ok {
		t.Fatal("an empty buffer cancels")
	}
	if _, _, err := ParseEditBuffer([]byte("title: x\n")); err == nil {
		t.Fatal("missing separator must fail")
	}
}

func TestReviewerSession(t *testing.T) {
	pool, _ := env.Fresh(t)
	svc := service.New(store.New(pool))
	ctx := context.Background()
	mk := func(kind, title, ev string, attrs string, force bool) string {
		res, err := svc.Propose(ctx, service.WriteInput{Kind: kind, Title: title, Body: "body of " + title,
			Attrs: json.RawMessage(attrs), Evidence: ev, Force: force}, "ingest:test")
		if err != nil {
			t.Fatal(err)
		}
		return res.ID.String()
	}
	target, err := svc.Remember(ctx, service.WriteInput{Kind: "note", Title: "Redis is a cache"}, service.ActorUser)
	if err != nil {
		t.Fatal(err)
	}
	approveID := mk("note", "approve me", "quote one", `{}`, false)
	editID := mk("convention", "edit me", "quote two", `{"category":"testing","rationale":"drop me"}`, false)
	rejectID := mk("note", "reject me", "quote three", `{}`, false)
	mergeID := mk("note", "Redis is a cache!", "quote four", `{}`, false) // update_of → merge default
	skipID := mk("note", "skip me", "quote five", `{}`, false)

	editor := func(_ context.Context, buf []byte) ([]byte, error) {
		s := strings.Replace(string(buf), "title: edit me", "title: Edited rule", 1)
		s = strings.Replace(s, "    rationale: drop me\n", "", 1)
		s = strings.Replace(s, "enforcement: should", "enforcement: must", 1)
		return []byte(s), nil
	}
	in := strings.NewReader("a\nx\ne\nr\nnoise\nm\n\ns\n")
	var out bytes.Buffer
	r := &Reviewer{Svc: svc, In: in, Out: &out, Edit: editor}
	st, err := r.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st.Approved != 2 || st.Edited != 1 || st.Rejected != 1 || st.Merged != 1 || st.Skipped != 1 {
		t.Fatalf("stats = %s\n%s", st, out.String())
	}
	text := out.String()
	for _, want := range []string{"[1/5]", "Evidence: > quote one", "unknown choice", "Updates:  " + target.ID.String(), "merge into id [" + target.ID.String() + "]"} {
		if !strings.Contains(text, want) {
			t.Errorf("output misses %q:\n%s", want, text)
		}
	}
	status := func(id string) domain.Status {
		v, err := svc.Get(ctx, uuid.MustParse(id), false, false)
		if err != nil {
			t.Fatal(err)
		}
		return v.Node.Status
	}
	if status(approveID) != domain.StatusActive || status(rejectID) != domain.StatusRejected ||
		status(mergeID) != domain.StatusRejected || status(skipID) != domain.StatusDraft {
		t.Fatal("unexpected statuses after review")
	}
	ed, _ := svc.Get(ctx, uuid.MustParse(editID), false, false)
	a, _ := domain.DecodeConvention(ed.Node.Attrs)
	if ed.Node.Title != "Edited rule" || a.Enforcement != "must" || a.Rationale != "" || ed.Node.Status != domain.StatusActive {
		t.Fatalf("edited = %+v %+v", ed.Node, a)
	}

	// Empty queue and EOF are handled.
	out.Reset()
	r = &Reviewer{Svc: svc, In: strings.NewReader(""), Out: &out}
	if _, err := r.Run(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestReviewerAcceptsSuggestion(t *testing.T) {
	pool, _ := env.Fresh(t)
	svc := service.New(store.New(pool))
	ctx := context.Background()
	res, err := svc.Propose(ctx, service.WriteInput{Kind: "note", Title: "Session chatter", Body: "fixed the build",
		Evidence: "I fixed the build"}, "ingest:test")
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.SaveSuggestion(ctx, service.NewSuggestion{DraftID: *res.ID, Verdict: "reject", Confidence: 0.94,
		Reason: "one-off session chatter", Model: "opus", PromptVersion: "t"}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	r := &Reviewer{Svc: svc, In: strings.NewReader("y\n"), Out: &out}
	st, err := r.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Reviewer: reject · 94% · one-off session chatter (opus)") ||
		!strings.Contains(out.String(), "[y] accept suggestion") || st.Rejected != 1 {
		t.Fatalf("stats %+v, output:\n%s", st, out.String())
	}
	n, _ := svc.Store().GetNode(ctx, *res.ID)
	hist, _ := svc.Store().History(ctx, *res.ID)
	if n.Status != domain.StatusRejected || hist[len(hist)-1].ChangedBy != "user" {
		t.Fatalf("draft = %s by %s", n.Status, hist[len(hist)-1].ChangedBy)
	}
}
