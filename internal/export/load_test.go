package export

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/store"
	"github.com/VadimKalaskin/lore/internal/store/storetest"
)

var env *storetest.Env

func TestMain(m *testing.M) { storetest.Main(m, &env) }

func TestLoadActiveGraph(t *testing.T) {
	pool, _ := env.Fresh(t)
	ctx := context.Background()
	st := store.New(pool)
	create := func(n store.NewNode) domain.Node {
		t.Helper()
		if n.Status == "" {
			n.Status = domain.StatusActive
		}
		if n.Attrs == nil {
			n.Attrs = json.RawMessage(`{}`)
		}
		n.CreatedBy = "test"
		got, err := st.CreateNode(ctx, n)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	p := create(store.NewNode{Kind: domain.KindProject, Title: "be", Attrs: json.RawMessage(`{"slug":"be"}`)})
	ticket := create(store.NewNode{Kind: domain.KindTicket, Title: "ACME-1", ProjectID: &p.ID, Attrs: json.RawMessage(`{"key":"ACME-1"}`)})
	commit := create(store.NewNode{Kind: domain.KindCommit, Title: "ACME-1 fix", ProjectID: &p.ID, Attrs: json.RawMessage(`{"hash":"abc"}`),
		Links: []domain.Link{{Type: domain.EdgeImplements, ToID: ticket.ID}}})
	old := create(store.NewNode{Kind: domain.KindDecision, Title: "Old", ProjectID: &p.ID})
	cur, err := st.Supersede(ctx, old.ID, store.NewNode{Kind: domain.KindDecision, Title: "New", ProjectID: &p.ID,
		Status: domain.StatusActive, Attrs: json.RawMessage(`{}`), CreatedBy: "test",
		Links: []domain.Link{{Type: domain.EdgeRelatesTo, ToID: ticket.ID}}}, "test")
	if err != nil {
		t.Fatal(err)
	}
	create(store.NewNode{Kind: domain.KindNote, Title: "Draft", Status: domain.StatusDraft})

	ids := func(ns []domain.Node) []uuid.UUID {
		out := []uuid.UUID{}
		for _, n := range ns {
			out = append(out, n.ID)
		}
		slices.SortFunc(out, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
		return out
	}
	sorted := func(xs ...uuid.UUID) []uuid.UUID {
		slices.SortFunc(xs, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
		return xs
	}

	v, err := Load(ctx, st, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(v.Nodes); !slices.Equal(got, sorted(p.ID, ticket.ID, cur.ID)) {
		t.Fatalf("nodes without commits = %v", got)
	}
	// supersedes New→Old is gone (Old is not active); implements (commit) and relates_to stay.
	if len(v.Edges) != 2 || len(v.Projects) != 1 {
		t.Fatalf("edges = %+v, projects = %d", v.Edges, len(v.Projects))
	}
	files, err := Render(v)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 3 || !strings.Contains(files["be/decision/new-"+shortID(cur.ID)+".md"], "- relates_to [[be/ticket/acme-1-"+shortID(ticket.ID)+"|ACME-1]]") {
		t.Fatalf("files = %v", files)
	}

	v, err = Load(ctx, st, true)
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(v.Nodes); !slices.Equal(got, sorted(p.ID, ticket.ID, cur.ID, commit.ID)) {
		t.Fatalf("nodes with commits = %v", got)
	}
}
