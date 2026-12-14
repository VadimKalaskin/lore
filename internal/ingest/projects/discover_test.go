package projects

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func mkRepo(t *testing.T, dir, remote string, files ...string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-q", "-b", "staging")
	if remote != "" {
		run("remote", "add", "origin", remote)
	}
	for _, f := range files {
		p := filepath.Join(dir, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDiscover(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	mkRepo(t, filepath.Join(a, "mono"), "git@x:mono.git", "composer.json", "artisan",
		"src/svc-go/go.mod", "src/notes/readme.md", "lib/other/go.mod")
	mkRepo(t, filepath.Join(a, "dup"), "git@x:dup.git")
	mkRepo(t, filepath.Join(b, "dup"), "git@x:dup.git", "pubspec.yaml")
	mkRepo(t, filepath.Join(b, "mono"), "git@x:other.git")
	if err := os.MkdirAll(filepath.Join(a, "plain-dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	// A linked worktree of mono is not a project of its own.
	wt := filepath.Join(a, "mono-ACME-7")
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+filepath.Join(a, "mono", ".git", "worktrees", "mono-ACME-7")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	repos, err := Discover(context.Background(), Options{
		Roots:      []string{a, b, filepath.Join(a, "missing")},
		Components: map[string][]string{"mono": {"src/notes", "src/absent"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	bySlug := map[string]Repo{}
	for _, r := range repos {
		bySlug[r.Slug] = r
	}
	if len(repos) != 3 {
		t.Fatalf("repos = %+v", repos)
	}
	mono := bySlug["mono"]
	if mono.DefaultBranch != "staging" || mono.GitRemote != "git@x:mono.git" {
		t.Fatalf("mono = %+v", mono)
	}
	if len(mono.Stack) != 2 || mono.Stack[1] != "laravel" {
		t.Fatalf("stack = %v", mono.Stack)
	}
	if len(mono.Components) != 2 || mono.Components[0].Path != "src/notes" || mono.Components[1].Path != "src/svc-go" {
		t.Fatalf("components = %+v", mono.Components)
	}
	if len(bySlug["dup"].Paths) != 2 {
		t.Fatalf("same remote must merge: %+v", bySlug["dup"])
	}
	if _, ok := bySlug["mono-"+filepath.Base(b)]; !ok {
		t.Fatalf("slug clash must get a root suffix: %v", repos)
	}
}
