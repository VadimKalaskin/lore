package docs

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func write(t *testing.T, root, rel, body string) {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestFind(t *testing.T) {
	root := t.TempDir()
	if r, err := filepath.EvalSymlinks(root); err == nil {
		root = r
	}
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	write(t, root, "CLAUDE.md", "root")
	write(t, root, "src/svc/CLAUDE.md", "svc")
	write(t, root, "apps/web/AGENTS.md", "agents")
	write(t, root, "node_modules/pkg/CLAUDE.md", "dep")
	write(t, root, "ignored/CLAUDE.md", "ignored")
	write(t, root, ".gitignore", "ignored/\n")
	write(t, root, "docs/README.md", "not an agent doc")
	write(t, root, "a/b/c/d/e/f/g/CLAUDE.md", "too deep")
	write(t, root, "excluded/CLAUDE.md", "excluded")

	got, err := Find(context.Background(), root, Options{Exclude: []string{"**/excluded/**"}})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		filepath.Join(root, "CLAUDE.md"),
		filepath.Join(root, "apps/web/AGENTS.md"),
		filepath.Join(root, "src/svc/CLAUDE.md"),
	}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}

	// With DocsDirs, markdown under docs/ directories joins the agent files.
	write(t, root, "docs/adr/0001-x.md", "adr")
	write(t, root, "src/svc/docs/api.md", "svc api")
	write(t, root, "docs/diagram.png", "png")
	write(t, root, "notes/todo.md", "not under docs")
	write(t, root, "docs/.env.md", "denied")
	got, err = Find(context.Background(), root, Options{DocsDirs: true, Denylist: []string{".env*"}, Exclude: []string{"**/excluded/**"}})
	if err != nil {
		t.Fatal(err)
	}
	want = []string{
		filepath.Join(root, "CLAUDE.md"),
		filepath.Join(root, "apps/web/AGENTS.md"),
		filepath.Join(root, "docs/README.md"),
		filepath.Join(root, "docs/adr/0001-x.md"),
		filepath.Join(root, "src/svc/CLAUDE.md"),
		filepath.Join(root, "src/svc/docs/api.md"),
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("docs dirs: got %v\nwant %v", got, want)
	}

	// Denylisted names are never returned even if requested.
	write(t, root, ".env", "SECRET=1")
	got, _ = Find(context.Background(), root, Options{Names: []string{".env"}, Denylist: []string{".env*"}})
	if len(got) != 0 {
		t.Fatalf("denylisted file returned: %v", got)
	}
}
