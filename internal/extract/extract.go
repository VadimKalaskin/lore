// Package extract turns a redacted source (document or condensed session
// transcript) into knowledge drafts with confidence and verbatim evidence.
// The default implementation runs `claude -p`; OpenAI-compatible and
// Anthropic HTTP APIs are supported as well (see New).
package extract

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/VadimKalaskin/lore/internal/domain"
)

// Source types of an Input.
const (
	SourceFile    = "file"
	SourceSession = "session"
)

// Input is what an extractor sees. Text must already be redacted.
type Input struct {
	SourceType string
	URI        string
	Project    string // slug or "" (informational, for the prompt)
	Text       string
	Kinds      []domain.Kind // allowed kinds; empty = DefaultKinds(SourceType)
}

// Draft is one extracted knowledge item before review.
type Draft struct {
	Kind       domain.Kind     `json:"kind"`
	Title      string          `json:"title"`
	Summary    string          `json:"summary,omitempty"` // L0 line, ≤ domain.MaxSummaryRunes
	Body       string          `json:"body"`
	Attrs      json.RawMessage `json:"attrs,omitempty"`
	Tags       []string        `json:"tags,omitempty"`
	Confidence float32         `json:"confidence"`
	Evidence   string          `json:"evidence"`
}

// Extractor is the interface.
type Extractor interface {
	Name() string
	Extract(ctx context.Context, in Input) ([]Draft, error)
}

// MinConfidence drops drafts the model itself is unsure about.
const MinConfidence = 0.5

// DefaultKinds lists what each source type may yield.
func DefaultKinds(sourceType string) []domain.Kind {
	if sourceType == SourceSession {
		return []domain.Kind{domain.KindDecision, domain.KindConvention, domain.KindChange, domain.KindNote, domain.KindCommitment}
	}
	return []domain.Kind{domain.KindConvention, domain.KindDecision, domain.KindTerm, domain.KindNote}
}

// Noop extracts nothing; it keeps ingestion working without an LLM.
type Noop struct{}

// Name implements Extractor.
func (Noop) Name() string { return "noop" }

// Extract implements Extractor.
func (Noop) Extract(context.Context, Input) ([]Draft, error) { return nil, nil }

//go:embed prompt.md
var promptFile string

// Prompt returns the instructions for in (without the source text).
func Prompt(in Input) string {
	body := between(promptFile, "<!-- prompt:begin -->", "<!-- prompt:end -->")
	project := in.Project
	if project == "" {
		project = "(none: global)"
	}
	kinds := make([]string, 0, len(in.Kinds))
	for _, k := range kindsOf(in) {
		kinds = append(kinds, string(k))
	}
	r := strings.NewReplacer("{{source_type}}", in.SourceType, "{{uri}}", in.URI,
		"{{project}}", project, "{{kinds}}", strings.Join(kinds, ", "))
	return strings.TrimSpace(r.Replace(body))
}

// Schema returns the JSON schema of the model response.
func Schema() string {
	rest := promptFile[strings.Index(promptFile, "<!-- schema -->"):]
	return strings.TrimSpace(between(rest, "```json", "```"))
}

// SystemPrompt is Prompt(in) plus an explicit JSON-output instruction with
// the schema, for API providers that cannot enforce the schema themselves.
// The source text goes into the user message (see sourceBlock).
func SystemPrompt(in Input) string {
	return Prompt(in) + "\n\nRespond with a single JSON object only: no prose, no markdown code fences. " +
		"It must validate against this JSON Schema:\n" + Schema()
}

func between(s, start, end string) string {
	i := strings.Index(s, start)
	if i < 0 {
		return ""
	}
	s = s[i+len(start):]
	if j := strings.Index(s, end); j >= 0 {
		s = s[:j]
	}
	return s
}

func kindsOf(in Input) []domain.Kind {
	if len(in.Kinds) > 0 {
		return in.Kinds
	}
	return DefaultKinds(in.SourceType)
}

// response is the model output (schema in prompt.md).
type response struct {
	Drafts []rawDraft `json:"drafts"`
}

type rawDraft struct {
	Kind       string          `json:"kind"`
	Title      string          `json:"title"`
	Summary    string          `json:"summary"`
	Body       string          `json:"body"`
	Evidence   string          `json:"evidence"`
	Confidence float32         `json:"confidence"`
	Tags       []string        `json:"tags"`
	Convention json.RawMessage `json:"convention"`
	Decision   json.RawMessage `json:"decision"`
	Change     json.RawMessage `json:"change"`
	Note       json.RawMessage `json:"note"`
	Term       json.RawMessage `json:"term"`
	Commitment json.RawMessage `json:"commitment"`
}

// Parse decodes a model response and keeps only drafts that pass Filter.
func Parse(raw []byte, in Input) ([]Draft, error) {
	var r response
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, fmt.Errorf("decode extractor response: %w", err)
	}
	out := make([]Draft, 0, len(r.Drafts))
	for _, d := range r.Drafts {
		k := domain.Kind(d.Kind)
		attrs := map[domain.Kind]json.RawMessage{
			domain.KindConvention: d.Convention, domain.KindDecision: d.Decision, domain.KindChange: d.Change,
			domain.KindNote: d.Note, domain.KindTerm: d.Term, domain.KindCommitment: commitmentAttrs(d.Commitment, in.SourceType),
		}[k]
		out = append(out, Draft{Kind: k, Title: d.Title, Summary: d.Summary, Body: d.Body, Attrs: attrs, Tags: d.Tags,
			Confidence: d.Confidence, Evidence: d.Evidence})
	}
	return Filter(out, in), nil
}

// commitmentAttrs marks an extracted commitment with its origin: a promise
// found in a Claude Code session is origin=session, anything else chat.
func commitmentAttrs(raw json.RawMessage, sourceType string) json.RawMessage {
	var a map[string]any
	if json.Unmarshal(raw, &a) != nil || a == nil {
		a = map[string]any{}
	}
	a["origin"] = "chat"
	if sourceType == SourceSession {
		a["origin"] = "session"
	}
	out, _ := json.Marshal(a)
	return out
}

// Filter enforces the prompt rules mechanically: allowed kinds only, a
// title, a one-line summary clipped to the L0 limit, confidence ≥
// MinConfidence, and evidence that occurs verbatim
// (modulo whitespace) in the source and contains no redaction marker.
// Duplicate quotes within one response are dropped.
func Filter(drafts []Draft, in Input) []Draft {
	allowed := kindsOf(in)
	source := NormalizeQuote(in.Text)
	seen := map[string]bool{}
	out := drafts[:0:0]
	for _, d := range drafts {
		d.Title = strings.TrimSpace(d.Title)
		d.Evidence = strings.TrimSpace(d.Evidence)
		q := NormalizeQuote(d.Evidence)
		switch {
		case !slices.Contains(allowed, d.Kind), d.Title == "", d.Confidence < MinConfidence,
			len([]rune(q)) < 8, strings.Contains(d.Evidence, "[REDACTED"),
			!strings.Contains(source, q), seen[q]:
			continue
		}
		seen[q] = true
		// One line within the L0 limit; an empty summary is derived on write.
		d.Summary = domain.Clip(strings.Join(strings.Fields(d.Summary), " "), domain.MaxSummaryRunes)
		if d.Confidence > 1 {
			d.Confidence = 1
		}
		out = append(out, d)
	}
	return out
}

// NormalizeQuote lower-cases s, unifies quotes, drops markdown emphasis and
// code marks and collapses whitespace so that quotes compare equal
// regardless of line wrapping and formatting.
func NormalizeQuote(s string) string {
	var b strings.Builder
	space := false
	for _, r := range strings.ToLower(s) {
		switch r {
		case '«', '»', '“', '”', '„':
			r = '"'
		case '‘', '’':
			r = '\''
		case '*', '`':
			continue
		}
		if unicode.IsSpace(r) {
			space = b.Len() > 0
			continue
		}
		if space {
			b.WriteByte(' ')
			space = false
		}
		b.WriteRune(r)
	}
	return b.String()
}
