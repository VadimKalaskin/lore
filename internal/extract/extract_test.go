package extract

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/VadimKalaskin/lore/internal/config"
	"github.com/VadimKalaskin/lore/internal/domain"
)

const source = `# Правила
Коммиты **обязательно** начинаются с Jira-ключа: ACME-306 fix.
We chose PostgreSQL over MongoDB because the team knows it.
DB_PASSWORD=[REDACTED:secret_assignment]`

func TestPromptAndSchema(t *testing.T) {
	p := Prompt(Input{SourceType: SourceSession, URI: "file:///t.jsonl", Project: "be"})
	for _, want := range []string{"Source type: session", "Project: be", "Allowed kinds: decision, convention, change, note", "verbatim"} {
		if !strings.Contains(p, want) {
			t.Errorf("prompt misses %q", want)
		}
	}
	if strings.Contains(p, "{{") || strings.Contains(p, "prompt:end") {
		t.Fatalf("prompt has unfilled markers:\n%s", p)
	}
	var schema map[string]any
	if err := json.Unmarshal([]byte(Schema()), &schema); err != nil {
		t.Fatalf("schema is not JSON: %v", err)
	}
	if schema["required"].([]any)[0] != "drafts" {
		t.Fatalf("schema = %v", schema)
	}
}

func TestParseFiltersDrafts(t *testing.T) {
	in := Input{SourceType: SourceFile, Text: source}
	raw := `{"drafts":[
	 {"kind":"convention","title":"Jira-ключ в коммитах","summary":"Начинать\nкоммит с Jira-ключа","body":"b","confidence":0.9,
	  "evidence":"Коммиты обязательно начинаются\n с Jira-ключа: ACME-306 fix.",
	  "convention":{"category":"commit_style","enforcement":"must"}},
	 {"kind":"decision","title":"PostgreSQL","body":"b","confidence":0.8,
	  "evidence":"We chose PostgreSQL over MongoDB because the team knows it.","decision":{"decision":"PostgreSQL"}},
	 {"kind":"decision","title":"dup quote","body":"b","confidence":0.8,
	  "evidence":"we chose postgresql over mongodb because the team knows it."},
	 {"kind":"note","title":"invented","body":"b","confidence":0.9,"evidence":"The team loves Redis a lot."},
	 {"kind":"note","title":"unsure","body":"b","confidence":0.3,"evidence":"We chose PostgreSQL over MongoDB"},
	 {"kind":"change","title":"not allowed for docs","body":"b","confidence":0.9,"evidence":"We chose PostgreSQL over MongoDB"},
	 {"kind":"note","title":"secret","body":"b","confidence":0.9,"evidence":"DB_PASSWORD=[REDACTED:secret_assignment]"},
	 {"kind":"note","title":"  ","body":"b","confidence":0.9,"evidence":"We chose PostgreSQL over MongoDB"},
	 {"kind":"term","title":"too short","body":"b","confidence":0.9,"evidence":"ACME"}
	]}`
	got, err := Parse([]byte(raw), in)
	if err != nil {
		t.Fatal(err)
	}
	var titles []string
	for _, d := range got {
		titles = append(titles, d.Title)
	}
	if !slices.Equal(titles, []string{"Jira-ключ в коммитах", "PostgreSQL"}) {
		t.Fatalf("kept %q", titles)
	}
	if got[0].Summary != "Начинать коммит с Jira-ключа" {
		t.Fatalf("summary = %q", got[0].Summary)
	}
	if got[0].Kind != domain.KindConvention || string(got[0].Attrs) != `{"category":"commit_style","enforcement":"must"}` {
		t.Fatalf("convention attrs = %s", got[0].Attrs)
	}
}

func TestNormalizeQuote(t *testing.T) {
	if NormalizeQuote("  «Use**  X**»\n\tnow ") != `"use x" now` {
		t.Fatalf("got %q", NormalizeQuote("  «Use**  X**»\n\tnow "))
	}
}

func TestClaudeCLIRun(t *testing.T) {
	var gotEnv []string
	var gotArgs []string
	var gotStdin string
	c := &ClaudeCLI{Model: "sonnet", Run: func(_ context.Context, env []string, stdin []byte, name string, args ...string) ([]byte, error) {
		gotEnv, gotArgs, gotStdin = env, append([]string{name}, args...), string(stdin)
		return []byte(`{"type":"result","subtype":"success","is_error":false,"result":"",
		  "structured_output":{"drafts":[{"kind":"decision","title":"PG","body":"","confidence":0.9,
		  "evidence":"We chose PostgreSQL over MongoDB because the team knows it."}]}}`), nil
	}}
	got, err := c.Extract(context.Background(), Input{SourceType: SourceFile, Text: source})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Title != "PG" {
		t.Fatalf("drafts = %+v", got)
	}
	if !slices.Contains(gotEnv, EnvIngest+"=1") {
		t.Fatal("LORE_INGEST=1 is not set for claude -p")
	}
	for _, want := range []string{"claude", "-p", "--json-schema", "--strict-mcp-config", "--no-session-persistence", "sonnet"} {
		if !slices.Contains(gotArgs, want) {
			t.Errorf("args %v miss %q", gotArgs, want)
		}
	}
	for _, flag := range []string{"--tools", "--setting-sources"} {
		if i := slices.Index(gotArgs, flag); i < 0 || gotArgs[i+1] != "" {
			t.Errorf("%s must be empty: %v", flag, gotArgs)
		}
	}
	if !strings.Contains(gotStdin, "<source>\n"+source) {
		t.Fatal("source text is not in the prompt")
	}
}

func TestClaudeCLIResultFallbacksAndErrors(t *testing.T) {
	run := func(out string, err error) Runner {
		return func(context.Context, []string, []byte, string, ...string) ([]byte, error) { return []byte(out), err }
	}
	in := Input{SourceType: SourceFile, Text: source}
	c := &ClaudeCLI{Run: run(`{"is_error":false,"result":"`+"```json\\n{\\\"drafts\\\":[]}\\n```"+`"}`, nil)}
	if got, err := c.Extract(context.Background(), in); err != nil || len(got) != 0 {
		t.Fatalf("fenced result: %v, %v", got, err)
	}
	c.Run = run(`{"is_error":true,"subtype":"error_max_turns","result":"limit"}`, nil)
	if _, err := c.Extract(context.Background(), in); err == nil {
		t.Fatal("is_error must fail")
	}
	c.Run = run("", errors.New("exit status 1"))
	if _, err := c.Extract(context.Background(), in); err == nil {
		t.Fatal("runner error must fail")
	}
	if got, err := c.Extract(context.Background(), Input{Text: "  "}); err != nil || got != nil {
		t.Fatal("empty input must not call claude")
	}
}

func TestNew(t *testing.T) {
	if e, _ := New(config.ExtractorConfig{Type: "noop"}); e.Name() != "noop" {
		t.Fatal("noop")
	}
	if e, _ := New(config.ExtractorConfig{}); e.Name() != "claude_cli" {
		t.Fatal("default must be claude_cli")
	}
	if e, _ := New(config.ExtractorConfig{Timeout: 15 * time.Minute}); e.(*ClaudeCLI).Timeout != 15*time.Minute {
		t.Fatal("timeout from config must reach the CLI runner")
	}
	if _, err := New(config.ExtractorConfig{Type: "gpt"}); err == nil {
		t.Fatal("unknown type must fail")
	}
}

func TestParseCommitments(t *testing.T) {
	source := "user: Ок, отчёт Айдосу сделаю к пятнице.\nuser: Marat will share the staging keys on 2026-10-23."
	session := Input{SourceType: SourceSession, Text: source}
	raw := `{"drafts":[
	 {"kind":"commitment","title":"Отправить отчёт Айдосу","body":"к пятнице","confidence":0.9,
	  "evidence":"отчёт Айдосу сделаю к пятнице","commitment":{"direction":"i_owe","counterparty":"Айдос"}},
	 {"kind":"commitment","title":"Share the staging keys","body":"","confidence":0.8,
	  "evidence":"Marat will share the staging keys on 2026-10-23.","commitment":{"direction":"owed_to_me","counterparty":"Marat","due":"2026-10-23"}}
	]}`
	got, err := Parse([]byte(raw), session)
	if err != nil || len(got) != 2 {
		t.Fatalf("got %d drafts, %v", len(got), err)
	}
	if got[0].Kind != domain.KindCommitment || string(got[0].Attrs) != `{"counterparty":"Айдос","direction":"i_owe","origin":"session"}` {
		t.Fatalf("attrs = %s", got[0].Attrs)
	}
	if string(got[1].Attrs) != `{"counterparty":"Marat","direction":"owed_to_me","due":"2026-10-23","origin":"session"}` {
		t.Fatalf("attrs = %s", got[1].Attrs)
	}
	// Documents do not yield promises.
	if got, _ := Parse([]byte(raw), Input{SourceType: SourceFile, Text: source}); len(got) != 0 {
		t.Fatalf("file source kept %d commitments", len(got))
	}
	if !strings.Contains(Prompt(session), "commitment — an explicit promise") || !strings.Contains(Schema(), `"counterparty"`) {
		t.Fatal("prompt or schema lacks commitments")
	}
}
