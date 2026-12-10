package export

import (
	"encoding/json"
	"flag"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/VadimKalaskin/lore/internal/domain"
)

var update = flag.Bool("update", false, "rewrite testdata/vault")

func id(n int) uuid.UUID {
	return uuid.MustParse("01a152b4-0000-7000-8000-0000000000" + string(rune('0'+n/10)) + string(rune('0'+n%10)))
}

// fixture is a small graph with every feature of the export: global and
// project nodes, a component, Cyrillic and awkward titles, attrs, tags, all
// edge kinds the vault shows and edges to nodes that are not exported.
func fixture() Vault {
	t0 := time.Date(2026, 10, 1, 9, 30, 0, 0, time.FixedZone("ALMT", 5*3600))
	node := func(n int, kind domain.Kind, title, body string, project, component *uuid.UUID, attrs string, tags ...string) domain.Node {
		return domain.Node{
			ID: id(n), Kind: kind, Title: title, Summary: domain.DeriveSummary(kind, title, body, json.RawMessage(attrs)),
			Body: body, Status: domain.StatusActive, ProjectID: project, ComponentID: component, Tags: tags,
			Attrs: json.RawMessage(attrs), CreatedBy: "user", Version: 1 + n%3,
			CreatedAt: t0.Add(time.Duration(n) * time.Hour), UpdatedAt: t0.Add(time.Duration(n) * 2 * time.Hour),
		}
	}
	be, app := id(1), id(2)
	bridge := id(3)
	projects := []domain.Node{
		node(1, domain.KindProject, "acme-api", "", nil, nil, `{"slug":"acme-api","paths":["/Users/u/code/acme-api"],"stack":["go","php"]}`),
		node(2, domain.KindProject, "acme-mobile", "Flutter client.", nil, nil, `{"slug":"acme-mobile","stack":["flutter"]}`),
	}
	comps := []domain.Node{
		node(3, domain.KindComponent, "assistant-gateway", "", &be, nil, `{"path":"src/assistant-gateway","stack":["go"]}`),
	}
	nodes := slices.Concat(projects, comps, []domain.Node{
		node(10, domain.KindConvention, "Start every commit message with the Jira key", "Use `ACME-123: text`.\r\n\r\nNo exceptions.",
			nil, nil, `{"category":"commit_style","enforcement":"must","rule":"Start every commit message with the Jira key","key":"commit.prefix"}`, "git", "jira"),
		node(11, domain.KindDecision, "WS-экшены assistant-gateway — контракт мобильного ассистента",
			"Менять только вместе с Flutter-приложением.\n\n## Почему\n\nКлиент парсит экшены строго.", &be, &bridge,
			`{"context":"Мобильный ассистент","decision":"Контракт","alternatives":[{"option":"GraphQL","why_not":"дорого"}],"decided_at":"2026-09-30"}`),
		node(12, domain.KindNote, "  Weird | [title] / with: \"quotes\"  ", "", &app, nil, `{"note_type":"gotcha"}`),
		node(13, domain.KindTicket, "ACME-306", "", &be, nil, `{"key":"ACME-306"}`),
		node(14, domain.KindPlan, "!!!", "Steps below.", &app, nil, `{"goal":"ship","steps":[{"text":"a","done":true},{"text":"b","done":false}],"plan_status":"active"}`),
		node(15, domain.KindTerm, "RRF", "Reciprocal Rank Fusion.", nil, nil, `{"aliases":["reciprocal rank fusion"]}`),
	})
	edges := []domain.Edge{
		{ID: id(50), Type: domain.EdgeAffects, FromID: id(11), ToID: app},
		{ID: id(51), Type: domain.EdgeImplements, FromID: id(11), ToID: id(13)},
		{ID: id(52), Type: domain.EdgeRelatesTo, FromID: id(12), ToID: id(11)},
		{ID: id(53), Type: domain.EdgeDependsOn, FromID: app, ToID: bridge},
		// The other end is not exported (a commit, or a superseded node).
		{ID: id(54), Type: domain.EdgeSupersedes, FromID: id(11), ToID: id(99)},
		{ID: id(55), Type: domain.EdgeImplements, FromID: id(98), ToID: id(13)},
	}
	return Vault{Nodes: nodes, Edges: edges, Projects: projects, Components: comps}
}

func TestRenderGolden(t *testing.T) {
	files, err := Render(fixture())
	if err != nil {
		t.Fatal(err)
	}
	golden := filepath.Join("testdata", "vault")
	if *update {
		if err := os.RemoveAll(golden); err != nil {
			t.Fatal(err)
		}
		if _, err := Write(golden, files); err != nil {
			t.Fatal(err)
		}
	}
	want := map[string]string{}
	err = filepath.WalkDir(golden, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		rel, _ := filepath.Rel(golden, p)
		want[filepath.ToSlash(rel)] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, exp := slices.Sorted(maps.Keys(files)), slices.Sorted(maps.Keys(want)); !slices.Equal(got, exp) {
		t.Fatalf("files = %v\nwant    %v (run with -update to accept)", got, exp)
	}
	for p, w := range want {
		if files[p] != w {
			t.Errorf("%s differs (run with -update to accept):\n--- got\n%s\n--- want\n%s", p, files[p], w)
		}
	}

	// Deterministic: input order does not matter.
	v := fixture()
	slices.Reverse(v.Nodes)
	slices.Reverse(v.Edges)
	again, err := Render(v)
	if err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(files, again) {
		t.Fatal("render depends on input order")
	}
}

func TestSlugify(t *testing.T) {
	for in, want := range map[string]string{
		"Start every commit":          "start-every-commit",
		"WS-экшены — контракт":        "ws-экшены-контракт",
		"  ../../etc/passwd  ":        "etc-passwd",
		"!!!":                         "fallback",
		strings.Repeat("abcdef ", 20): strings.Repeat("abcdef-", 8) + "abcd", // 60 runes
	} {
		if got := slugify(in, "fallback"); got != want {
			t.Errorf("slugify(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestShortIDCollisionFallsBackToFullID(t *testing.T) {
	a := uuid.MustParse("01a152b4-0000-7000-8000-0000aaaaaaaa")
	b := uuid.MustParse("01a152b5-0000-7000-8000-0000aaaaaaaa")
	n := func(id uuid.UUID) domain.Node {
		return domain.Node{ID: id, Kind: domain.KindNote, Title: "Same", Status: domain.StatusActive, Attrs: json.RawMessage(`{}`)}
	}
	files, err := Render(Vault{Nodes: []domain.Node{n(b), n(a)}})
	if err != nil {
		t.Fatal(err)
	}
	got := slices.Sorted(maps.Keys(files))
	want := []string{"_global/note/same-" + b.String() + ".md", "_global/note/same-aaaaaaaa.md"}
	if !slices.Equal(got, want) {
		t.Fatalf("paths = %v, want %v", got, want)
	}
}

func TestWriteSyncsOnlyOwnFiles(t *testing.T) {
	dir := t.TempDir()
	files, err := Render(fixture())
	if err != nil {
		t.Fatal(err)
	}
	st, err := Write(dir, files)
	if err != nil {
		t.Fatal(err)
	}
	if st.Written != len(files) || st.Unchanged != 0 || st.Deleted != 0 {
		t.Fatalf("first write = %+v", st)
	}
	// User files and Obsidian settings in the vault.
	userNote := filepath.Join(dir, "acme-api", "decision", "my-own-note.md")
	mustWrite(t, userNote, "---\ntitle: mine\n---\nlore_export: true\n")
	mustWrite(t, filepath.Join(dir, ".obsidian", "stale.md"), "---\n"+Marker+"\n---\n")
	mustWrite(t, filepath.Join(dir, "README.txt"), "notes")
	info := func(p string) time.Time {
		fi, err := os.Stat(filepath.Join(dir, p))
		if err != nil {
			t.Fatal(err)
		}
		return fi.ModTime()
	}
	keep := "_global/term/rrf-00000015.md"
	before := info(keep)
	time.Sleep(10 * time.Millisecond)

	// Re-export after a node disappears, one changes and a new one appears.
	v := fixture()
	gone := v.Nodes[len(v.Nodes)-3] // the ticket, also the target of an edge
	v.Nodes = slices.DeleteFunc(v.Nodes, func(n domain.Node) bool { return n.ID == gone.ID })
	v.Nodes[3].Body = "Changed."
	v.Nodes = append(v.Nodes, domain.Node{ID: id(16), Kind: domain.KindNote, Title: "New", Status: domain.StatusActive,
		Attrs: json.RawMessage(`{}`), CreatedBy: "user", Version: 1})
	files2, err := Render(v)
	if err != nil {
		t.Fatal(err)
	}
	st, err = Write(dir, files2)
	if err != nil {
		t.Fatal(err)
	}
	// Changed: the edited convention, the new note and the decision that linked to the ticket.
	if st.Written != 3 || st.Deleted != 1 || st.Unchanged != len(files2)-3 {
		t.Fatalf("second write = %+v", st)
	}
	if !info(keep).Equal(before) {
		t.Fatal("unchanged file was rewritten")
	}
	if _, err := os.Stat(filepath.Join(dir, "acme-api", "ticket")); !os.IsNotExist(err) {
		t.Fatalf("emptied folder left behind: %v", err)
	}
	for _, p := range []string{userNote, filepath.Join(dir, ".obsidian", "stale.md"), filepath.Join(dir, "README.txt")} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("foreign file %s touched: %v", p, err)
		}
	}

	// A foreign file in the way of an exported path is never overwritten.
	conflict := filepath.Join(dir, filepath.FromSlash(keep))
	mustWrite(t, conflict, "my notes")
	if _, err := Write(dir, files2); err == nil {
		t.Fatal("foreign file overwritten")
	}
	if b, _ := os.ReadFile(conflict); string(b) != "my notes" {
		t.Fatal("foreign file changed")
	}
}

func mustWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
