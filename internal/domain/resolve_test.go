package domain

import (
	"testing"

	"github.com/google/uuid"
)

type fixture struct {
	projA, projB, compA1, compA2 uuid.UUID
}

func newFixture() fixture {
	return fixture{projA: uuid.New(), projB: uuid.New(), compA1: uuid.New(), compA2: uuid.New()}
}

func conv(title string, project, component *uuid.UUID, a ConventionAttrs) Convention {
	if a.Enforcement == "" {
		a.Enforcement = EnforcementShould
	}
	if a.Category == "" {
		a.Category = "other"
	}
	return Convention{
		Node:  Node{ID: uuid.New(), Kind: KindConvention, Title: title, Status: StatusActive, ProjectID: project, ComponentID: component},
		Attrs: a,
	}
}

func ptr(u uuid.UUID) *uuid.UUID { return &u }

func titles(r Resolution) []string {
	out := make([]string, len(r.Conventions))
	for i, c := range r.Conventions {
		out[i] = c.Node.Title
	}
	return out
}

func find(t *testing.T, r Resolution, title string) ResolvedConvention {
	t.Helper()
	for _, c := range r.Conventions {
		if c.Node.Title == title {
			return c
		}
	}
	t.Fatalf("%q not in resolution %v", title, titles(r))
	return ResolvedConvention{}
}

func absent(t *testing.T, r Resolution, title string) {
	t.Helper()
	for _, c := range r.Conventions {
		if c.Node.Title == title {
			t.Fatalf("%q must not be in resolution", title)
		}
	}
}

func TestResolveInheritance(t *testing.T) {
	f := newFixture()
	convs := []Convention{
		conv("global", nil, nil, ConventionAttrs{}),
		conv("projA", ptr(f.projA), nil, ConventionAttrs{}),
		conv("projB", ptr(f.projB), nil, ConventionAttrs{}),
		conv("compA1", ptr(f.projA), ptr(f.compA1), ConventionAttrs{}),
		conv("compA2", ptr(f.projA), ptr(f.compA2), ConventionAttrs{}),
	}

	t.Run("component inherits project and global", func(t *testing.T) {
		r := ResolveConventions(convs, Scope{ProjectID: ptr(f.projA), ComponentID: ptr(f.compA1)})
		if got := len(r.Conventions); got != 3 {
			t.Fatalf("got %v", titles(r))
		}
		if find(t, r, "global").Level != LevelGlobal || find(t, r, "projA").Level != LevelProject ||
			find(t, r, "compA1").Level != LevelComponent {
			t.Fatal("wrong levels")
		}
		absent(t, r, "projB")
		absent(t, r, "compA2")
	})

	t.Run("project root sees no component rules", func(t *testing.T) {
		r := ResolveConventions(convs, Scope{ProjectID: ptr(f.projA)})
		absent(t, r, "compA1")
		find(t, r, "projA")
	})

	t.Run("other project sees only its own and global", func(t *testing.T) {
		r := ResolveConventions(convs, Scope{ProjectID: ptr(f.projB)})
		if got := titles(r); len(got) != 2 {
			t.Fatalf("got %v", got)
		}
		absent(t, r, "projA")
	})

	t.Run("unknown project gets global only", func(t *testing.T) {
		r := ResolveConventions(convs, Scope{})
		if got := titles(r); len(got) != 1 || got[0] != "global" {
			t.Fatalf("got %v", got)
		}
	})
}

func TestResolveOverride(t *testing.T) {
	f := newFixture()
	key := ConventionAttrs{Category: "commit_style", Key: "commit.prefix"}
	g := conv("global prefix", nil, nil, key)
	p := conv("project prefix", ptr(f.projA), nil, key)
	c := conv("component prefix", ptr(f.projA), ptr(f.compA1), key)
	otherCat := conv("same key other category", ptr(f.projA), nil, ConventionAttrs{Category: "naming", Key: "commit.prefix"})
	noKey := conv("global no key", nil, nil, ConventionAttrs{Category: "commit_style"})
	noKey2 := conv("project no key", ptr(f.projA), nil, ConventionAttrs{Category: "commit_style"})
	convs := []Convention{g, p, c, otherCat, noKey, noKey2}

	r := ResolveConventions(convs, Scope{ProjectID: ptr(f.projA)})
	absent(t, r, "global prefix")
	got := find(t, r, "project prefix")
	if len(got.Overrides) != 1 || got.Overrides[0] != g.Node.ID {
		t.Fatalf("overrides = %v", got.Overrides)
	}
	find(t, r, "same key other category")
	find(t, r, "global no key")
	find(t, r, "project no key")
	if len(r.Conflicts) != 0 {
		t.Fatalf("unexpected conflicts %v", r.Conflicts)
	}

	r = ResolveConventions(convs, Scope{ProjectID: ptr(f.projA), ComponentID: ptr(f.compA1)})
	absent(t, r, "global prefix")
	absent(t, r, "project prefix")
	if got := find(t, r, "component prefix"); len(got.Overrides) != 2 {
		t.Fatalf("component must override global and project, got %v", got.Overrides)
	}

	// Other project keeps the global rule.
	r = ResolveConventions(convs, Scope{ProjectID: ptr(f.projB)})
	find(t, r, "global prefix")
}

func TestResolveConflict(t *testing.T) {
	f := newFixture()
	key := ConventionAttrs{Category: "branching", Key: "branch.default"}
	g := conv("global default", nil, nil, key)
	p1 := conv("staging", ptr(f.projA), nil, key)
	p2 := conv("main", ptr(f.projA), nil, key)

	r := ResolveConventions([]Convention{g, p1, p2}, Scope{ProjectID: ptr(f.projA)})
	if len(r.Conflicts) != 1 {
		t.Fatalf("conflicts = %v", r.Conflicts)
	}
	cf := r.Conflicts[0]
	if cf.Level != LevelProject || cf.Key != "branch.default" || len(cf.IDs) != 2 {
		t.Fatalf("conflict = %+v", cf)
	}
	// Both conflicting rules stay visible; the overridden global does not.
	find(t, r, "staging")
	find(t, r, "main")
	absent(t, r, "global default")

	all := FindConflicts([]Convention{g, p1, p2})
	if len(all) != 1 || len(all[0].IDs) != 2 {
		t.Fatalf("FindConflicts = %v", all)
	}
}

func TestResolveGlobs(t *testing.T) {
	f := newFixture()
	key := ConventionAttrs{Category: "code_style", Key: "style.check"}
	proj := conv("project style", ptr(f.projA), nil, key)
	php := conv("pint for php", ptr(f.projA), nil, ConventionAttrs{Category: "code_style", Key: "style.check", AppliesToPaths: []string{"*.php"}})
	goSrc := conv("vet go services", ptr(f.projA), nil, ConventionAttrs{Category: "tooling", AppliesToPaths: []string{"src/**/*.go"}})
	dir := conv("bridge dir", ptr(f.projA), nil, ConventionAttrs{Category: "api_contract", AppliesToPaths: []string{"src/assistant-gateway"}})
	convs := []Convention{proj, php, goSrc, dir}

	t.Run("matching path overrides project level", func(t *testing.T) {
		r := ResolveConventions(convs, Scope{ProjectID: ptr(f.projA), Path: "app/Models/User.php"})
		got := find(t, r, "pint for php")
		if got.Level != LevelPath || got.Conditional || len(got.Overrides) != 1 {
			t.Fatalf("got %+v", got)
		}
		absent(t, r, "project style")
		absent(t, r, "vet go services")
	})

	t.Run("doublestar and directory prefix", func(t *testing.T) {
		r := ResolveConventions(convs, Scope{ProjectID: ptr(f.projA), Path: "src/assistant-gateway/routes/ws.go"})
		find(t, r, "vet go services")
		find(t, r, "bridge dir")
		find(t, r, "project style")
		absent(t, r, "pint for php")
	})

	t.Run("no path lists path rules as conditional without override", func(t *testing.T) {
		r := ResolveConventions(convs, Scope{ProjectID: ptr(f.projA)})
		find(t, r, "project style")
		if got := find(t, r, "pint for php"); !got.Conditional {
			t.Fatal("must be conditional")
		}
		if len(r.Conflicts) != 0 {
			t.Fatalf("conditional rules must not conflict: %v", r.Conflicts)
		}
	})

	cases := []struct {
		globs []string
		path  string
		want  bool
	}{
		{[]string{"*.php"}, "a/b/c.php", true},
		{[]string{"*.php"}, "a/b/c.go", false},
		{[]string{"app/**"}, "app/x/y.php", true},
		{[]string{"app/*.php"}, "app/x/y.php", false},
		{[]string{"./routes/*.go"}, "routes/ws.go", true},
		{[]string{"src/be/"}, "src/be/main.go", true},
		{[]string{"src/be"}, "src/bex/main.go", false},
		{[]string{"lib/**/*_test.dart"}, "lib/a/b/c_test.dart", true},
		{[]string{"x", "*.md"}, "docs/README.md", true},
	}
	for _, c := range cases {
		if got := MatchAnyGlob(c.globs, c.path); got != c.want {
			t.Errorf("MatchAnyGlob(%v, %q) = %v, want %v", c.globs, c.path, got, c.want)
		}
	}
}

func TestResolveOrderMustFirst(t *testing.T) {
	f := newFixture()
	convs := []Convention{
		conv("b should", nil, nil, ConventionAttrs{Category: "code_style"}),
		conv("a must project", ptr(f.projA), nil, ConventionAttrs{Category: "testing", Enforcement: EnforcementMust}),
		conv("c must global", nil, nil, ConventionAttrs{Category: "commit_style", Enforcement: EnforcementMust}),
	}
	r := ResolveConventions(convs, Scope{ProjectID: ptr(f.projA)})
	got := titles(r)
	want := []string{"c must global", "a must project", "b should"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("order = %v, want %v", got, want)
		}
	}
}
