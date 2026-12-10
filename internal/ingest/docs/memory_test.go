package docs

import (
	"path/filepath"
	"testing"
)

func TestFindClaudeMemory(t *testing.T) {
	home := t.TempDir()
	write(t, home, "projects/-Users-v-code-be/memory/MEMORY.md", "index")
	write(t, home, "projects/-Users-v-code-be/memory/commit-style.md", "x")
	write(t, home, "projects/-Users-v-code-be/memory/.env.md", "denied")
	write(t, home, "projects/-Users-v-code-be/session.jsonl", "not memory")
	write(t, home, "projects/-Users-v-other/memory/a.md", "y")

	got, err := FindClaudeMemory(home, []string{".env*"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Dir != "-Users-v-code-be" || filepath.Base(got[0].Path) != "commit-style.md" || got[1].Dir != "-Users-v-other" {
		t.Fatalf("got %+v", got)
	}
}

func TestMatchProject(t *testing.T) {
	paths := map[string][]string{
		"lore":   {"/Users/v/code/lore"},
		"be":     {"/Users/v/code/acme-api"},
		"mobile": {"/Users/v/work/acme-mobile"},
	}
	cases := map[string]string{
		"-Users-v-code-lore": "lore",
		"-Users-v-code-lore--claude-worktrees-relaxed-36373a": "lore",
		"-Users-v-code-acme-api-src-assistant-gateway":        "be",
		"-Users-v-work-acme-mobile":                           "mobile",
		"-Users-v-code-acme":                                  "",
		"-Users-v-Downloads":                                  "",
	}
	for dir, want := range cases {
		if got := MatchProject(dir, paths); got != want {
			t.Errorf("%s -> %q, want %q", dir, got, want)
		}
	}
	if EncodeProjectDir("/Users/v/code/lore/.claude/x_y") != "-Users-v-code-lore--claude-x-y" {
		t.Fatal(EncodeProjectDir("/Users/v/code/lore/.claude/x_y"))
	}
}
