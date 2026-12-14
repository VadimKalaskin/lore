package gitpath

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMainCheckout(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(base, "be")
	must(t, os.MkdirAll(filepath.Join(repo, ".git", "worktrees", "be-ACME-7"), 0o755))
	// A sibling worktree made by `git worktree add ../be-ACME-7`.
	sib := filepath.Join(base, "be-ACME-7")
	must(t, os.MkdirAll(filepath.Join(sib, "src", "bridge"), 0o755))
	must(t, os.WriteFile(filepath.Join(sib, ".git"), []byte("gitdir: "+filepath.Join(repo, ".git", "worktrees", "be-ACME-7")+"\n"), 0o644))
	// A submodule also has a .git file, but it points into .git/modules.
	sub := filepath.Join(repo, "vendor", "lib")
	must(t, os.MkdirAll(sub, 0o755))
	must(t, os.WriteFile(filepath.Join(sub, ".git"), []byte("gitdir: ../../.git/modules/lib\n"), 0o644))
	// A full clone that merely lives under .claude/worktrees/ is its own repository.
	clone := filepath.Join(repo, ".claude", "worktrees", "clone")
	must(t, os.MkdirAll(filepath.Join(clone, ".git"), 0o755))

	for _, tc := range []struct {
		in, want string
		ok       bool
	}{
		{sib, repo, true},
		{filepath.Join(sib, "src", "bridge"), filepath.Join(repo, "src", "bridge"), true},
		{filepath.Join(repo, "src"), filepath.Join(repo, "src"), false},
		{sub, sub, false},
		// Claude Code worktree that was already removed.
		{filepath.Join(repo, ".claude", "worktrees", "orb-33df94", "web"), filepath.Join(repo, "web"), true},
		{filepath.Join(base, "elsewhere"), filepath.Join(base, "elsewhere"), false},
		{filepath.Join(clone, "src"), filepath.Join(clone, "src"), false},
	} {
		got, ok := MainCheckout(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("MainCheckout(%s) = %s, %v; want %s, %v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
	if !IsLinkedWorktree(sib) || IsLinkedWorktree(repo) || IsLinkedWorktree(sub) {
		t.Error("IsLinkedWorktree")
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
