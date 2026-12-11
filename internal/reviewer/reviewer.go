// Package reviewer is the LLM inbox reviewer (ADR-0009): for each draft in
// the review queue it gathers context (similar active nodes, conventions in
// effect, the owner's past decisions on similar drafts), asks a strong
// model for a verdict and stores it as a suggestion. Suggestions never
// change nodes by themselves; auto mode applies only confident reject,
// merge and rescope verdicts, never approve.
package reviewer

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/llm"
	"github.com/VadimKalaskin/lore/internal/service"
)

//go:embed prompt.md
var promptFile string

var versionRe = regexp.MustCompile(`<!-- prompt_version: ([^ ]+) -->`)

// PromptVersion identifies the instructions and schema in prompt.md; it is
// stored with every suggestion.
func PromptVersion() string {
	if m := versionRe.FindStringSubmatch(promptFile); m != nil {
		return m[1]
	}
	return "unknown"
}

// Instructions returns the instruction block of prompt.md.
func Instructions() string {
	return strings.TrimSpace(between(promptFile, "<!-- prompt:begin -->", "<!-- prompt:end -->"))
}

// Schema returns the JSON Schema of the model answer.
func Schema() string {
	rest := promptFile[strings.Index(promptFile, "<!-- schema -->"):]
	return strings.TrimSpace(between(rest, "```json", "```"))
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

// Input renders the review context as the user message.
func Input(c service.ReviewContext) string {
	var b strings.Builder
	d := c.Draft
	w := func(format string, args ...any) { fmt.Fprintf(&b, format, args...) }
	w("<draft>\n")
	w("kind: %s\nscope: %s\nproposed_by: %s\n", d.Kind, c.Project, d.CreatedBy)
	if d.Confidence != nil {
		w("extractor_confidence: %.2f\n", *d.Confidence)
	}
	for _, s := range c.Sources {
		w("source: %s (%s)\n", s.URI, s.SourceType)
	}
	w("title: %s\n", d.Title)
	if d.Summary != "" && d.Summary != d.Title {
		w("summary: %s\n", d.Summary)
	}
	if a := compactAttrs(d.Attrs); a != "" {
		w("attrs: %s\n", a)
	}
	if t := len(d.Tags); t > 0 {
		w("tags: %s\n", strings.Join(d.Tags, ", "))
	}
	w("body:\n%s\n", indent(domain.Clip(strings.TrimSpace(d.Body), 4000)))
	w("evidence (verbatim quote from the source):\n%s\n", indent(domain.Clip(strings.TrimSpace(d.Evidence), 2000)))
	w("</draft>\n\n")
	if c.UpdateOf != nil {
		w("<update_of note=\"approving the draft replaces this node's title, body and attrs\">\n")
		node(&b, *c.UpdateOf)
		w("</update_of>\n\n")
	}
	w("<similar_active_nodes note=\"merge_into must be one of these ids with kind %s\">\n", d.Kind)
	if len(c.Similar) == 0 {
		w("(none found)\n")
	}
	for _, n := range c.Similar {
		node(&b, n)
	}
	w("</similar_active_nodes>\n\n")
	w("<conventions_in_effect scope=%q>\n", c.Project)
	if len(c.Conventions) == 0 {
		w("(none)\n")
	}
	for _, l := range c.Conventions {
		w("- %s\n", l)
	}
	w("</conventions_in_effect>\n\n")
	w("<projects note=\"valid rescope_to values besides global\">\n%s\n</projects>\n\n", strings.Join(c.Projects, ", "))
	w("<past_decisions note=\"the owner's decisions on similar drafts\">\n")
	if len(c.Examples) == 0 {
		w("(none yet)\n")
	}
	for i, e := range c.Examples {
		w("%d. owner decision: %s", i+1, e.Outcome)
		if e.Target != "" {
			w(" (into/onto %q)", e.Target)
		}
		if e.Reason != "" {
			w(" — %s", e.Reason)
		}
		w("\n   draft: %s · %s · %s\n", e.Draft.Kind, e.Draft.Project, e.Draft.Title)
		if e.Draft.Summary != "" && e.Draft.Summary != e.Draft.Title {
			w("   summary: %s\n", e.Draft.Summary)
		}
		if e.Draft.Body != "" {
			w("   body: %s\n", oneLine(e.Draft.Body))
		}
	}
	w("</past_decisions>\n")
	return b.String()
}

func node(b *strings.Builder, n service.ContextNode) {
	fmt.Fprintf(b, "- id: %s\n  kind: %s · scope: %s\n  title: %s\n", n.ID, n.Kind, n.Project, n.Title)
	if n.Summary != "" && n.Summary != n.Title {
		fmt.Fprintf(b, "  summary: %s\n", n.Summary)
	}
	if n.Body != "" {
		fmt.Fprintf(b, "  body: %s\n", oneLine(n.Body))
	}
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func indent(s string) string {
	if s == "" {
		return "  (empty)"
	}
	return "  " + strings.ReplaceAll(s, "\n", "\n  ")
}

func compactAttrs(raw json.RawMessage) string {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil || len(m) == 0 {
		return ""
	}
	out, _ := json.Marshal(m)
	return string(out)
}

// answer is the model output (schema in prompt.md).
type answer struct {
	Verdict    string          `json:"verdict"`
	Confidence *float64        `json:"confidence"`
	Reason     string          `json:"reason"`
	Patch      json.RawMessage `json:"patch"`
	MergeInto  string          `json:"merge_into"`
	RescopeTo  string          `json:"rescope_to"`
}

// approvePatch is the part of service.Patch the reviewer may suggest.
type approvePatch struct {
	Title   *string         `json:"title,omitempty"`
	Summary *string         `json:"summary,omitempty"`
	Body    *string         `json:"body,omitempty"`
	Attrs   json.RawMessage `json:"attrs,omitempty"`
}

const maxReasonRunes = 600

// Parse validates a model answer against the context it was given. Any
// problem turns the answer into needs_human with the problem as the
// reason, so a broken answer can never be applied.
func Parse(raw []byte, c service.ReviewContext) service.NewSuggestion {
	out := service.NewSuggestion{DraftID: c.Draft.ID, PromptVersion: PromptVersion()}
	human := func(format string, args ...any) service.NewSuggestion {
		out.Verdict, out.Confidence, out.Patch, out.MergeInto, out.RescopeTo = service.VerdictNeedsHuman, 0, nil, nil, nil
		out.Reason = "invalid reviewer output: " + fmt.Sprintf(format, args...)
		return out
	}
	dec := json.NewDecoder(bytes.NewReader(bytes.TrimSpace([]byte(llm.StripFence(string(raw))))))
	dec.DisallowUnknownFields()
	var a answer
	if err := dec.Decode(&a); err != nil {
		return human("%v", err)
	}
	if !slices.Contains(service.Verdicts, a.Verdict) {
		return human("verdict %q is not one of %s", a.Verdict, strings.Join(service.Verdicts, ", "))
	}
	if a.Confidence == nil || *a.Confidence < 0 || *a.Confidence > 1 {
		return human("confidence must be a number in 0..1")
	}
	reason := strings.TrimSpace(a.Reason)
	if reason == "" {
		return human("reason is empty")
	}
	out.Verdict, out.Confidence, out.Reason = a.Verdict, *a.Confidence, domain.Clip(reason, maxReasonRunes)
	switch a.Verdict {
	case service.VerdictApprove:
		if p := bytes.TrimSpace(a.Patch); len(p) > 0 && string(p) != "null" && string(p) != "{}" {
			pd := json.NewDecoder(bytes.NewReader(p))
			pd.DisallowUnknownFields()
			var ap approvePatch
			if err := pd.Decode(&ap); err != nil {
				return human("patch: %v", err)
			}
			if ap.Title != nil && strings.TrimSpace(*ap.Title) == "" {
				return human("patch.title is empty")
			}
			out.Patch = &service.Patch{Title: ap.Title, Summary: ap.Summary, Body: ap.Body, Attrs: ap.Attrs}
		}
	case service.VerdictMerge:
		id, err := uuid.Parse(strings.TrimSpace(a.MergeInto))
		if err != nil {
			return human("merge_into %q is not a node id", a.MergeInto)
		}
		if !slices.Contains(c.MergeCandidates(), id) {
			return human("merge_into %s is not one of the shown %s candidates", id, c.Draft.Kind)
		}
		out.MergeInto = &id
	case service.VerdictRescope:
		to := strings.TrimSpace(a.RescopeTo)
		if to != service.ScopeGlobal && !slices.Contains(c.Projects, to) {
			return human("rescope_to %q is not a known project slug or global", a.RescopeTo)
		}
		if to == c.Project {
			return human("rescope_to %q is the draft's current scope", to)
		}
		out.RescopeTo = &to
	}
	return out
}

// Reviewer judges drafts with a model.
type Reviewer struct {
	Svc *service.Service
	LLM llm.Client
	// Model is recorded with suggestions and names the auto actor.
	Model string
	// Similar and Examples cap the context lists (defaults 8 and 12).
	Similar, Examples int
}

// Judgement is one model verdict with the context it was based on.
type Judgement struct {
	Suggestion service.NewSuggestion
	Context    service.ReviewContext
	Elapsed    time.Duration
}

// ErrNoModel is returned when the reviewer has no model client.
var ErrNoModel = errors.New("reviewer is disabled (reviewer.type: noop)")

// Judge asks the model for a verdict on draft d. history is the pool of
// past decisions (service.ClosedDrafts); asOf replays the state before
// that moment (eval) and is zero for live drafts. A model or transport
// error is returned as is; an invalid answer becomes needs_human.
func (r *Reviewer) Judge(ctx context.Context, d domain.Node, history []service.ClosedDraft, asOf time.Time) (Judgement, error) {
	if r.LLM == nil {
		return Judgement{}, ErrNoModel
	}
	start := time.Now()
	rc, err := r.Svc.ReviewContextFor(ctx, d, service.ReviewContextOptions{
		Similar: r.Similar, Examples: r.Examples, History: history, AsOf: asOf,
	})
	if err != nil {
		return Judgement{}, fmt.Errorf("review context: %w", err)
	}
	raw, err := r.LLM.Complete(ctx, llm.Request{Instructions: Instructions(), Input: Input(rc), Schema: Schema()})
	if err != nil {
		return Judgement{Context: rc}, err
	}
	sg := Parse(raw, rc)
	sg.Model = r.Model
	return Judgement{Suggestion: sg, Context: rc, Elapsed: time.Since(start)}, nil
}
