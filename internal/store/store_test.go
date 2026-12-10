package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/store"
	"github.com/VadimKalaskin/lore/internal/store/dbq"
)

func newStore(t *testing.T) *store.Store {
	t.Helper()
	pool, _ := env.Fresh(t)
	return store.New(pool)
}

func mustCreate(t *testing.T, st *store.Store, n store.NewNode) domain.Node {
	t.Helper()
	if n.CreatedBy == "" {
		n.CreatedBy = "test"
	}
	if n.Attrs == nil {
		attrs, err := domain.NormalizeAttrs(n.Kind, n.Title, nil)
		if err != nil {
			t.Fatal(err)
		}
		n.Attrs = attrs
	}
	got, err := st.CreateNode(context.Background(), n)
	if err != nil {
		t.Fatalf("create %s: %v", n.Title, err)
	}
	return got
}

func project(t *testing.T, st *store.Store, slug string) domain.Node {
	t.Helper()
	attrs, _ := json.Marshal(domain.ProjectAttrs{Slug: slug, Paths: []string{"/repos/" + slug}})
	return mustCreate(t, st, store.NewNode{Kind: domain.KindProject, Title: slug, Attrs: attrs})
}

func TestCreateNodeWritesVersionAndLinks(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	p := project(t, st, "mobile")

	d := mustCreate(t, st, store.NewNode{
		Kind: domain.KindDecision, Title: "WS actions are a contract", Body: "body",
		Links: []domain.Link{{Type: domain.EdgeAffects, ToID: p.ID}},
		Tags:  []string{"ws"},
	})
	if d.Version != 1 || d.Status != domain.StatusActive || d.EmbeddingStatus != "pending" {
		t.Fatalf("node = %+v", d)
	}
	if d.ID.Version() != 7 {
		t.Fatalf("id must be UUIDv7, got v%d", d.ID.Version())
	}
	hist, err := st.History(ctx, d.ID)
	if err != nil || len(hist) != 1 || hist[0].Reason != "create" {
		t.Fatalf("history = %+v, %v", hist, err)
	}
	var snap map[string]any
	if err := json.Unmarshal(hist[0].Snapshot, &snap); err != nil {
		t.Fatal(err)
	}
	if snap["title"] != "WS actions are a contract" || snap["embedding"] != nil {
		t.Fatalf("snapshot = %v", snap)
	}
	edges, err := st.Edges(ctx, d)
	if err != nil || len(edges) != 1 || edges[0].Type != domain.EdgeAffects {
		t.Fatalf("edges = %+v, %v", edges, err)
	}

	// Invalid link kinds are rejected and nothing is written.
	_, err = st.CreateNode(ctx, store.NewNode{
		Kind: domain.KindNote, Title: "bad link", Attrs: json.RawMessage(`{"note_type":"fact"}`), CreatedBy: "test",
		Links: []domain.Link{{Type: domain.EdgeAffects, ToID: p.ID}},
	})
	if err == nil || !strings.Contains(err.Error(), "affects links decision/change") {
		t.Fatalf("err = %v", err)
	}
	_, err = st.CreateNode(ctx, store.NewNode{
		Kind: domain.KindNote, Title: "dangling", Attrs: json.RawMessage(`{"note_type":"fact"}`), CreatedBy: "test",
		Links: []domain.Link{{Type: domain.EdgeRelatesTo, ToID: uuid.New()}},
	})
	if !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("dangling link err = %v", err)
	}
}

func TestUpdateNodeBumpsVersion(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	n := mustCreate(t, st, store.NewNode{Kind: domain.KindNote, Title: "gotcha", Body: "v1"})

	got, err := st.UpdateNode(ctx, n.ID, func(cur domain.Node) (domain.Node, error) {
		cur.Body = "v2"
		return cur, nil
	}, "fix typo", "user")
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != 2 || got.Body != "v2" || !got.UpdatedAt.After(n.UpdatedAt) {
		t.Fatalf("updated = %+v", got)
	}
	hist, _ := st.History(ctx, n.ID)
	if len(hist) != 2 || hist[1].Reason != "fix typo" || hist[1].ChangedBy != "user" || hist[1].Version != 2 {
		t.Fatalf("history = %+v", hist)
	}

	// A failing mutator leaves the node untouched.
	_, err = st.UpdateNode(ctx, n.ID, func(cur domain.Node) (domain.Node, error) {
		return cur, errors.New("nope")
	}, "x", "user")
	if err == nil {
		t.Fatal("want error")
	}
	again, _ := st.GetNode(ctx, n.ID)
	if again.Version != 2 {
		t.Fatalf("version = %d", again.Version)
	}

	if _, err := st.UpdateNode(ctx, uuid.New(), func(c domain.Node) (domain.Node, error) { return c, nil }, "x", "u"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing node err = %v", err)
	}
}

func TestNodeVersionsAppendOnly(t *testing.T) {
	pool, _ := env.Fresh(t)
	st := store.New(pool)
	n := mustCreate(t, st, store.NewNode{Kind: domain.KindNote, Title: "x"})
	_, err := pool.Exec(context.Background(), "UPDATE node_versions SET reason = 'tampered' WHERE node_id = $1", n.ID)
	if err == nil || !strings.Contains(err.Error(), "append-only") {
		t.Fatalf("err = %v", err)
	}
}

func TestSupersede(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	a := mustCreate(t, st, store.NewNode{Kind: domain.KindDecision, Title: "Use REST"})

	b, err := st.Supersede(ctx, a.ID, store.NewNode{
		Kind: domain.KindDecision, Title: "Use WebSocket", Attrs: json.RawMessage(`{}`), CreatedBy: "user",
	}, "latency")
	if err != nil {
		t.Fatal(err)
	}
	if b.Status != domain.StatusActive {
		t.Fatalf("new = %+v", b)
	}
	old, _ := st.GetNode(ctx, a.ID)
	if old.Status != domain.StatusSuperseded || old.ValidTo == nil || old.Version != 2 {
		t.Fatalf("old = %+v", old)
	}
	hist, _ := st.History(ctx, a.ID)
	if !strings.Contains(hist[len(hist)-1].Reason, "superseded by "+b.ID.String()) {
		t.Fatalf("history = %+v", hist)
	}
	edges, _ := st.Edges(ctx, b)
	if len(edges) != 1 || edges[0].Type != domain.EdgeSupersedes || edges[0].FromID != b.ID || edges[0].ToID != a.ID {
		t.Fatalf("edges = %+v", edges)
	}

	// The old node cannot be superseded twice; kinds must match.
	if _, err := st.Supersede(ctx, a.ID, store.NewNode{Kind: domain.KindDecision, Title: "again", CreatedBy: "u"}, "x"); !errors.Is(err, store.ErrNotActive) {
		t.Fatalf("double supersede err = %v", err)
	}
	if _, err := st.Supersede(ctx, b.ID, store.NewNode{Kind: domain.KindNote, Title: "note", CreatedBy: "u"}, "x"); err == nil {
		t.Fatal("kind change must fail")
	}
	// A failed supersede must not leave a half-created node behind.
	var n int
	if err := st.Pool().QueryRow(ctx, "SELECT count(*) FROM nodes WHERE title IN ('again','note')").Scan(&n); err != nil || n != 0 {
		t.Fatalf("leftover nodes: %d, %v", n, err)
	}
}

func TestNeighborsWithVirtualBelongsTo(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	p := project(t, st, "be")
	pid := p.ID
	comp := mustCreate(t, st, store.NewNode{Kind: domain.KindComponent, Title: "src/bridge", ProjectID: &pid,
		Attrs: json.RawMessage(`{"path":"src/bridge"}`)})
	cid := comp.ID
	d := mustCreate(t, st, store.NewNode{Kind: domain.KindDecision, Title: "d", ProjectID: &pid, ComponentID: &cid})
	other := project(t, st, "mobile")
	_ = mustCreate(t, st, store.NewNode{Kind: domain.KindChange, Title: "c", ProjectID: &pid,
		Attrs: json.RawMessage(`{"change_type":"api_contract","breaking":true}`),
		Links: []domain.Link{{Type: domain.EdgeAffects, ToID: other.ID}}})

	g, err := st.Neighbors(ctx, d.ID, nil, 1, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Nodes) != 2 || g.Nodes[0].ID != d.ID || len(g.Edges) != 1 || g.Edges[0].Type != domain.EdgeBelongsTo {
		t.Fatalf("depth 1 = %+v", g)
	}
	g, err = st.Neighbors(ctx, d.ID, nil, 3, 100)
	if err != nil {
		t.Fatal(err)
	}
	// d -> component -> project -> change -> mobile (4 hops) so mobile is out.
	if len(g.Nodes) != 4 {
		t.Fatalf("depth 3 nodes = %d: %+v", len(g.Nodes), g.Nodes)
	}
	g, err = st.Neighbors(ctx, other.ID, []domain.EdgeType{domain.EdgeAffects}, 1, 100)
	if err != nil || len(g.Nodes) != 2 || len(g.Edges) != 1 {
		t.Fatalf("affects only = %+v, %v", g, err)
	}
}

func TestSearchFTSRussianAndEnglish(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	_ = mustCreate(t, st, store.NewNode{Kind: domain.KindDecision, Title: "WS-экшены assistant-gateway — контракт мобильного ассистента",
		Body: "The assistant depends on exact WS action names."})
	_ = mustCreate(t, st, store.NewNode{Kind: domain.KindNote, Title: "Postgres runs on port 5433"})

	_ = mustCreate(t, st, store.NewNode{Kind: domain.KindNote, Title: "Ветки создаются в staging"})

	rows, err := st.Q().SearchFTS(ctx, dbq.SearchFTSParams{
		RuText: "какие or у or ассистента", EnText: "ws or actions", Statuses: []string{"active"}, Kinds: []string{}, Lim: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || !strings.HasPrefix(rows[0].Title, "WS-экшены") {
		t.Fatalf("rows = %+v", rows)
	}
	if !rows[0].BodyMatch {
		t.Fatal("body match not reported")
	}
	rows, _ = st.Q().SearchFTS(ctx, dbq.SearchFTSParams{
		RuText: "", EnText: "postgres", Statuses: []string{"active"}, Kinds: []string{}, Lim: 10,
	})
	if len(rows) != 1 || rows[0].BodyMatch {
		t.Fatalf("title-only match = %+v", rows)
	}
	// Russian stopwords go through the russian config only, so "в" matches
	// nothing (parsed as english it used to match every Russian text).
	rows, err = st.Q().SearchFTS(ctx, dbq.SearchFTSParams{
		RuText: "в", EnText: "", Statuses: []string{"active"}, Kinds: []string{}, Lim: 10,
	})
	if err != nil || len(rows) != 0 {
		t.Fatalf("stopword rows = %+v, %v", rows, err)
	}
}

func TestPurge(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	a := mustCreate(t, st, store.NewNode{Kind: domain.KindNote, Title: "secret leaked"})
	b := mustCreate(t, st, store.NewNode{Kind: domain.KindNote, Title: "other",
		Links: []domain.Link{{Type: domain.EdgeRelatesTo, ToID: a.ID}}})
	if err := st.Purge(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetNode(ctx, a.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
	if h, _ := st.History(ctx, a.ID); len(h) != 0 {
		t.Fatalf("versions survived: %d", len(h))
	}
	if e, _ := st.Edges(ctx, b); len(e) != 0 {
		t.Fatalf("edges survived: %+v", e)
	}
}
