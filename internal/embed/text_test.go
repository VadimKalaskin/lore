package embed_test

import (
	"strings"
	"testing"

	"github.com/VadimKalaskin/lore/internal/embed"
)

func TestText(t *testing.T) {
	got := embed.Text("Use Jira prefix", "Body text.", []byte(`{
		"category":"commit_style","enforcement":"must","rule":"Use Jira prefix",
		"rationale":"traceability","alternatives":[{"option":"free form","why_not":"no links"}],
		"steps":[{"text":"step one","done":false}],"stack":["go","php"]}`))
	want := "Use Jira prefix\ntraceability\ngo, php\nfree form no links\nstep one\n\nBody text."
	if got != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}
	if got := embed.Text(" T ", "", nil); got != "T" {
		t.Fatalf("bare = %q", got)
	}
	long := embed.Text("t", strings.Repeat("я", embed.MaxTextRunes*2), nil)
	if n := len([]rune(long)); n != embed.MaxTextRunes {
		t.Fatalf("len = %d", n)
	}
}
