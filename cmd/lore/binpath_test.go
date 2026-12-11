package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStableBinary(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mk := func(p string) string {
		p = filepath.Join(root, p)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	link := func(target, p string) string {
		p = filepath.Join(root, p)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, p); err != nil {
			t.Fatal(err)
		}
		return p
	}

	// Homebrew cask: the stable link wins, whichever path we started from.
	cask := mk("brew/Caskroom/lore/0.1.0/lore")
	caskLink := link(cask, "brew/bin/lore")
	if got := stableBinary(caskLink); got != caskLink {
		t.Errorf("cask via link = %s, want %s", got, caskLink)
	}
	if got := stableBinary(cask); got != caskLink {
		t.Errorf("cask direct = %s, want %s", got, caskLink)
	}

	// Homebrew formula layout.
	cellar := mk("brew2/Cellar/lore/0.1.0/bin/lore")
	cellarLink := link(cellar, "brew2/bin/lore")
	if got := stableBinary(cellar); got != cellarLink {
		t.Errorf("cellar = %s, want %s", got, cellarLink)
	}

	// A Caskroom path without a matching link stays as is.
	orphan := mk("brew3/Caskroom/lore/0.2.0/lore")
	if got := stableBinary(orphan); got != orphan {
		t.Errorf("orphan = %s, want %s", got, orphan)
	}

	// Anything else resolves symlinks as before (e.g. ~/bin/lore -> repo build).
	built := mk("repo/bin/lore")
	userLink := link(built, "home/bin/lore")
	if got := stableBinary(userLink); got != built {
		t.Errorf("plain link = %s, want %s", got, built)
	}
}
