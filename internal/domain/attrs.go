package domain

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"
)

// Category of a convention.
type Category string

// Categories in display order.
var Categories = []Category{
	"code_style", "commit_style", "branching", "naming", "api_contract",
	"testing", "security", "review", "deploy", "docs", "tooling", "other",
}

// Enforcement levels of a convention.
const (
	EnforcementMust   = "must"
	EnforcementShould = "should"
)

// ProjectAttrs: kind=project.
type ProjectAttrs struct {
	Slug          string   `json:"slug"`
	Paths         []string `json:"paths,omitempty"`
	GitRemote     string   `json:"git_remote,omitempty"`
	Stack         []string `json:"stack,omitempty"`
	DefaultBranch string   `json:"default_branch,omitempty"`
}

// ComponentAttrs: kind=component. Path is relative to the repository root.
type ComponentAttrs struct {
	Path  string   `json:"path"`
	Stack []string `json:"stack,omitempty"`
}

// Alternative considered in a decision.
type Alternative struct {
	Option string `json:"option"`
	WhyNot string `json:"why_not,omitempty"`
}

// DecisionAttrs: kind=decision (ADR).
type DecisionAttrs struct {
	Context      string        `json:"context,omitempty"`
	Decision     string        `json:"decision,omitempty"`
	Alternatives []Alternative `json:"alternatives,omitempty"`
	Consequences string        `json:"consequences,omitempty"`
	DecidedAt    string        `json:"decided_at,omitempty"`
}

// ConventionAttrs: kind=convention. Key is the optional machine key used for
// overrides, e.g. "commit.prefix".
type ConventionAttrs struct {
	Category       Category `json:"category"`
	Rule           string   `json:"rule"`
	Rationale      string   `json:"rationale,omitempty"`
	Enforcement    string   `json:"enforcement"`
	AppliesToPaths []string `json:"applies_to_paths,omitempty"`
	ExamplesGood   []string `json:"examples_good,omitempty"`
	ExamplesBad    []string `json:"examples_bad,omitempty"`
	Key            string   `json:"key,omitempty"`
}

// PlanStep is one checklist item of a plan.
type PlanStep struct {
	Text string `json:"text"`
	Done bool   `json:"done"`
}

// PlanAttrs: kind=plan.
type PlanAttrs struct {
	Goal       string     `json:"goal,omitempty"`
	Steps      []PlanStep `json:"steps,omitempty"`
	PlanStatus string     `json:"plan_status"`
	Due        string     `json:"due,omitempty"`
}

// Commitment directions and statuses (ADR-0006).
const (
	DirectionIOwe      = "i_owe"
	DirectionOwedToMe  = "owed_to_me"
	CommitmentOpen     = "open"
	CommitmentDone     = "done"
	CommitmentCanceled = "cancelled"
)

// CommitmentAttrs: kind=commitment, a promise made by or to the user.
// Overdue is computed (open and due before today), never stored.
type CommitmentAttrs struct {
	Direction        string `json:"direction"`
	Counterparty     string `json:"counterparty"`
	Due              string `json:"due,omitempty"`
	CommitmentStatus string `json:"commitment_status"`
	DoneAt           string `json:"done_at,omitempty"`
	Origin           string `json:"origin"`
}

// Overdue reports whether an open commitment's due date is before today
// (the date of now in its location).
func (a CommitmentAttrs) Overdue(now time.Time) bool {
	if a.CommitmentStatus != CommitmentOpen || a.Due == "" {
		return false
	}
	due, ok := DueDate(a.Due, now.Location())
	return ok && due.Before(Today(now))
}

// Today is midnight of now's date in now's location.
func Today(now time.Time) time.Time {
	y, m, d := now.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, now.Location())
}

// DueDate parses a due attribute (YYYY-MM-DD or RFC 3339) to midnight of
// its date in loc.
func DueDate(s string, loc *time.Location) (time.Time, bool) {
	if t, err := time.ParseInLocation(time.DateOnly, s, loc); err == nil {
		return t, true
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return Today(t.In(loc)), true
	}
	return time.Time{}, false
}

// StampCommitment keeps done_at consistent with commitment_status in
// normalized commitment attrs: a done commitment without done_at gets now,
// a reopened one loses it. Other kinds pass through unchanged.
func StampCommitment(kind Kind, attrs json.RawMessage, now time.Time) (json.RawMessage, error) {
	if kind != KindCommitment {
		return attrs, nil
	}
	a, err := DecodeCommitment(attrs)
	if err != nil {
		return nil, err
	}
	switch {
	case a.CommitmentStatus == CommitmentDone && a.DoneAt == "":
		a.DoneAt = now.Format(time.RFC3339)
	case a.CommitmentStatus == CommitmentOpen && a.DoneAt != "":
		a.DoneAt = ""
	default:
		return attrs, nil
	}
	out, err := json.Marshal(a)
	if err != nil {
		return nil, fmt.Errorf("encode commitment attrs: %w", err)
	}
	return out, nil
}

// DecodeCommitment parses already-normalized commitment attrs.
func DecodeCommitment(raw json.RawMessage) (CommitmentAttrs, error) {
	var a CommitmentAttrs
	if err := json.Unmarshal(raw, &a); err != nil {
		return a, fmt.Errorf("decode commitment attrs: %w", err)
	}
	return a, nil
}

// ChangeAttrs: kind=change.
type ChangeAttrs struct {
	ChangeType string   `json:"change_type"`
	Breaking   bool     `json:"breaking"`
	Affected   []string `json:"affected,omitempty"`
}

// NoteAttrs: kind=note.
type NoteAttrs struct {
	NoteType string `json:"note_type"`
}

// TermAttrs: kind=term.
type TermAttrs struct {
	Aliases []string `json:"aliases,omitempty"`
}

// TicketAttrs: kind=ticket.
type TicketAttrs struct {
	Key string `json:"key"`
}

// CommitAttrs: kind=commit.
type CommitAttrs struct {
	Hash        string   `json:"hash"`
	Author      string   `json:"author,omitempty"`
	CommittedAt string   `json:"committed_at,omitempty"`
	Files       []string `json:"files,omitempty"`
	Branch      string   `json:"branch,omitempty"`
	TicketKeys  []string `json:"ticket_keys,omitempty"`
	Merge       bool     `json:"merge,omitempty"`
}

// SourceAttrs: kind=source.
type SourceAttrs struct {
	URI         string `json:"uri"`
	ContentHash string `json:"content_hash"`
	SourceType  string `json:"source_type"`
}

var (
	planStatuses = []string{"idea", "active", "paused", "done", "dropped"}
	changeTypes  = []string{"api_contract", "schema", "dependency", "infra", "behavior"}
	noteTypes    = []string{"gotcha", "fact", "howto"}
	sourceTypes  = []string{"file", "session", "claude_mem", "manual"}

	directions         = []string{DirectionIOwe, DirectionOwedToMe}
	commitmentStatuses = []string{CommitmentOpen, CommitmentDone, CommitmentCanceled}
	origins            = []string{"manual", "session", "call", "chat"}
)

// Directions lists commitment direction values.
func Directions() []string { return slices.Clone(directions) }

// CommitmentStatuses lists commitment_status values.
func CommitmentStatuses() []string { return slices.Clone(commitmentStatuses) }

// Origins lists commitment origin values.
func Origins() []string { return slices.Clone(origins) }

// PlanStatuses lists plan_status values in kanban order.
func PlanStatuses() []string { return slices.Clone(planStatuses) }

// ChangeTypes lists change_type values.
func ChangeTypes() []string { return slices.Clone(changeTypes) }

// NoteTypes lists note_type values.
func NoteTypes() []string { return slices.Clone(noteTypes) }

// SourceTypes lists source_type values.
func SourceTypes() []string { return slices.Clone(sourceTypes) }

// NormalizeAttrs decodes raw attrs strictly into the Go struct of the kind,
// validates enums, applies defaults and re-encodes them. title is used as a
// fallback for convention.rule.
func NormalizeAttrs(kind Kind, title string, raw json.RawMessage) (json.RawMessage, error) {
	if len(bytes.TrimSpace(raw)) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		raw = json.RawMessage("{}")
	}
	var v any
	var check func() error
	switch kind {
	case KindProject:
		a := &ProjectAttrs{}
		v, check = a, func() error { return required("slug", a.Slug) }
	case KindComponent:
		a := &ComponentAttrs{}
		v, check = a, func() error { return required("path", a.Path) }
	case KindDecision:
		a := &DecisionAttrs{}
		v, check = a, func() error {
			for i, alt := range a.Alternatives {
				if strings.TrimSpace(alt.Option) == "" {
					return fmt.Errorf("alternatives[%d].option is required", i)
				}
			}
			return validDate("decided_at", a.DecidedAt)
		}
	case KindConvention:
		a := &ConventionAttrs{}
		v, check = a, func() error {
			if a.Category == "" {
				return fmt.Errorf("category is required; one of: %s", joinCategories())
			}
			if !slices.Contains(Categories, a.Category) {
				return fmt.Errorf("category %q is invalid; one of: %s", a.Category, joinCategories())
			}
			if a.Enforcement == "" {
				a.Enforcement = EnforcementShould
			}
			if err := oneOfStr("enforcement", a.Enforcement, []string{EnforcementMust, EnforcementShould}); err != nil {
				return err
			}
			if strings.TrimSpace(a.Rule) == "" {
				a.Rule = strings.TrimSpace(title)
			}
			for _, p := range a.AppliesToPaths {
				if strings.TrimSpace(p) == "" {
					return errors.New("applies_to_paths must not contain empty globs")
				}
			}
			return nil
		}
	case KindPlan:
		a := &PlanAttrs{}
		v, check = a, func() error {
			if a.PlanStatus == "" {
				a.PlanStatus = "active"
			}
			if err := oneOfStr("plan_status", a.PlanStatus, planStatuses); err != nil {
				return err
			}
			return validDate("due", a.Due)
		}
	case KindCommitment:
		a := &CommitmentAttrs{}
		v, check = a, func() error {
			a.Counterparty = strings.TrimSpace(a.Counterparty)
			if err := required("counterparty", a.Counterparty); err != nil {
				return err
			}
			if a.Direction == "" {
				a.Direction = DirectionIOwe
			}
			if a.CommitmentStatus == "" {
				a.CommitmentStatus = CommitmentOpen
			}
			if a.Origin == "" {
				a.Origin = "manual"
			}
			if err := oneOfStr("direction", a.Direction, directions); err != nil {
				return err
			}
			if err := oneOfStr("commitment_status", a.CommitmentStatus, commitmentStatuses); err != nil {
				return err
			}
			if err := oneOfStr("origin", a.Origin, origins); err != nil {
				return err
			}
			if a.Due != "" {
				if _, err := time.Parse(time.DateOnly, a.Due); err != nil {
					return fmt.Errorf("due %q must be YYYY-MM-DD", a.Due)
				}
			}
			return validDate("done_at", a.DoneAt)
		}
	case KindChange:
		a := &ChangeAttrs{}
		v, check = a, func() error {
			if a.ChangeType == "" {
				a.ChangeType = "behavior"
			}
			return oneOfStr("change_type", a.ChangeType, changeTypes)
		}
	case KindNote:
		a := &NoteAttrs{}
		v, check = a, func() error {
			if a.NoteType == "" {
				a.NoteType = "fact"
			}
			return oneOfStr("note_type", a.NoteType, noteTypes)
		}
	case KindTerm:
		v, check = &TermAttrs{}, func() error { return nil }
	case KindTicket:
		a := &TicketAttrs{}
		v, check = a, func() error { return required("key", a.Key) }
	case KindCommit:
		a := &CommitAttrs{}
		v, check = a, func() error { return required("hash", a.Hash) }
	case KindSource:
		a := &SourceAttrs{}
		v, check = a, func() error {
			if err := required("uri", a.URI); err != nil {
				return err
			}
			if err := required("content_hash", a.ContentHash); err != nil {
				return err
			}
			return oneOfStr("source_type", a.SourceType, sourceTypes)
		}
	default:
		return nil, fmt.Errorf("unknown kind %q", kind)
	}

	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return nil, fmt.Errorf("attrs for kind %s: %w (allowed fields: %s)", kind, err, strings.Join(fieldNames(v), ", "))
	}
	if err := check(); err != nil {
		return nil, fmt.Errorf("attrs for kind %s: %w", kind, err)
	}
	out, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("encode attrs: %w", err)
	}
	return out, nil
}

// DecodeConvention parses already-normalized convention attrs.
func DecodeConvention(raw json.RawMessage) (ConventionAttrs, error) {
	var a ConventionAttrs
	if err := json.Unmarshal(raw, &a); err != nil {
		return a, fmt.Errorf("decode convention attrs: %w", err)
	}
	return a, nil
}

func required(name, v string) error {
	if strings.TrimSpace(v) == "" {
		return fmt.Errorf("%s is required", name)
	}
	return nil
}

func oneOfStr(name, v string, allowed []string) error {
	if slices.Contains(allowed, v) {
		return nil
	}
	return fmt.Errorf("%s %q is invalid; one of: %s", name, v, strings.Join(allowed, ", "))
}

func validDate(name, v string) error {
	if v == "" {
		return nil
	}
	if _, err := time.Parse(time.DateOnly, v); err == nil {
		return nil
	}
	if _, err := time.Parse(time.RFC3339, v); err == nil {
		return nil
	}
	return fmt.Errorf("%s %q must be YYYY-MM-DD or RFC 3339", name, v)
}

func joinCategories() string {
	s := make([]string, len(Categories))
	for i, c := range Categories {
		s[i] = string(c)
	}
	return strings.Join(s, ", ")
}

func fieldNames(v any) []string {
	t := reflect.TypeOf(v).Elem()
	names := make([]string, 0, t.NumField())
	for i := range t.NumField() {
		tag := t.Field(i).Tag.Get("json")
		names = append(names, strings.Split(tag, ",")[0])
	}
	return names
}
