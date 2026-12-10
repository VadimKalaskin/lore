package main

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/VadimKalaskin/lore/internal/demo"
)

// runDemo executes `lore demo <args>` against a and returns stdout.
func runDemo(t *testing.T, a *app, args ...string) (string, error) {
	t.Helper()
	root := newRootCmd()
	root.ResetCommands()
	root.AddCommand(newDemoCmd(a))
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(append([]string{"demo"}, args...))
	err := root.ExecuteContext(context.Background())
	return out.String(), err
}

func TestDemoCLI(t *testing.T) {
	a := cliApp(t) // already holds the non-demo project "be"
	total := len(demo.Items())
	for _, p := range demo.Projects() {
		total += 1 + len(p.Components)
	}
	if _, err := runDemo(t, a, "seed"); err == nil || !strings.Contains(err.Error(), "non-demo nodes") {
		t.Fatalf("seed into a used database: %v", err)
	}
	out, err := runDemo(t, a, "seed", "--force", "--root", "/srv/demo")
	if err != nil || !strings.Contains(out, fmt.Sprintf("seeded %d demo nodes", total)) || !strings.Contains(out, "3 drafts") || !strings.Contains(out, "/srv/demo") {
		t.Fatalf("seed --force: %q %v", out, err)
	}
	if _, err := runDemo(t, a, "seed", "--force"); err != nil {
		t.Fatalf("reseed: %v", err)
	}
	out, err = runDemo(t, a, "reset")
	if err != nil || out != fmt.Sprintf("deleted %d demo nodes\n", total) {
		t.Fatalf("reset: %q %v", out, err)
	}
	if _, err := a.svc.ResolveScope(context.Background(), "be"); err != nil {
		t.Fatalf("user project be is gone: %v", err)
	}
	if _, err := runDemo(t, a, "seed", "--root", "relative/dir", "--force"); err == nil {
		t.Fatal("relative --root must fail")
	}
}
