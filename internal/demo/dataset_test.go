package demo

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/VadimKalaskin/lore/internal/domain"
)

// TestDatasetValidates checks the dataset without a database: attrs pass
// domain validation, refs resolve to earlier items, links are allowed
// between the kinds they connect and the content covers every screen.
func TestDatasetValidates(t *testing.T) {
	kinds := map[string]domain.Kind{}
	scopes := map[string]bool{"": true}
	for _, p := range Projects() {
		kinds["project:"+p.Slug] = domain.KindProject
		scopes[p.Slug] = true
		for _, c := range p.Components {
			kinds["component:"+p.Slug+"/"+c.Path] = domain.KindComponent
			scopes[p.Slug+"/"+c.Path] = true
		}
	}
	for _, p := range Projects() {
		for _, d := range p.DependsOn {
			if kinds["project:"+d] == "" && kinds["component:"+d] == "" {
				t.Errorf("project %s depends on unknown %s", p.Slug, d)
			}
		}
		for _, c := range p.Components {
			for _, d := range c.DependsOn {
				if kinds["component:"+d] == "" {
					t.Errorf("component %s depends on unknown %s", c.Path, d)
				}
			}
		}
	}

	count := map[domain.Kind]int{}
	drafts, superseded := 0, 0
	breakingAffects := 0
	directions := map[string]bool{}
	ru := 0
	now := time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC)
	for _, it := range Items() {
		if it.Ref == "" || kinds[it.Ref] != "" {
			t.Errorf("item %q: empty or duplicate ref", it.Ref)
		}
		if it.Kind.IsServiceKind() {
			t.Errorf("%s: kind %s cannot be written", it.Ref, it.Kind)
		}
		if !scopes[it.Scope] {
			t.Errorf("%s: unknown scope %q", it.Ref, it.Scope)
		}
		if strings.TrimSpace(it.Title) == "" || strings.TrimSpace(it.Body) == "" {
			t.Errorf("%s: title and body are required", it.Ref)
		}
		if n := utf8.RuneCountInString(it.Summary); n > domain.MaxSummaryRunes || strings.ContainsAny(it.Summary, "\n\r") {
			t.Errorf("%s: summary must be one line of at most %d runes", it.Ref, domain.MaxSummaryRunes)
		}
		raw, err := encodeAttrs(it, now)
		if err != nil {
			t.Fatalf("%s: %v", it.Ref, err)
		}
		norm, err := domain.NormalizeAttrs(it.Kind, it.Title, raw)
		if err != nil {
			t.Errorf("%s: %v", it.Ref, err)
		}
		if it.DueInDays != nil && !strings.Contains(string(norm), `"due":"`) {
			t.Errorf("%s: due was not applied: %s", it.Ref, norm)
		}
		for _, l := range it.Links {
			to, ok := kinds[l.To]
			if !ok {
				t.Errorf("%s: link %s to %q, which is not defined earlier", it.Ref, l.Type, l.To)
				continue
			}
			if err := domain.ValidateLink(l.Type, it.Kind, to); err != nil {
				t.Errorf("%s: %v", it.Ref, err)
			}
			if c, ok := it.Attrs.(domain.ChangeAttrs); ok && c.Breaking && l.Type == domain.EdgeAffects {
				breakingAffects++
			}
		}
		if it.Draft != (it.Evidence != "") {
			t.Errorf("%s: drafts need evidence and only drafts carry it", it.Ref)
		}
		if it.UpdateOf != "" && (!it.Draft || kinds[it.UpdateOf] != it.Kind) {
			t.Errorf("%s: update_of must be a draft of the same kind as %s", it.Ref, it.UpdateOf)
		}
		if it.Supersedes != "" {
			if kinds[it.Supersedes] != it.Kind || it.Reason == "" || it.Draft {
				t.Errorf("%s: supersedes needs an earlier active item of the same kind and a reason", it.Ref)
			}
			superseded++
		}
		if it.Draft {
			drafts++
		} else {
			count[it.Kind]++
		}
		if c, ok := it.Attrs.(domain.CommitmentAttrs); ok {
			directions[c.Direction] = true
		}
		if strings.ContainsFunc(it.Title, func(r rune) bool { return r >= 'а' && r <= 'я' }) {
			ru++
		}
		kinds[it.Ref] = it.Kind
	}

	want := map[domain.Kind]int{
		domain.KindConvention: 10, domain.KindDecision: 8, domain.KindChange: 2, domain.KindPlan: 2,
		domain.KindCommitment: 3, domain.KindNote: 3, domain.KindTerm: 3,
	}
	for k, n := range want {
		if count[k] < n {
			t.Errorf("%d active %s items, want at least %d", count[k], k, n)
		}
	}
	if drafts < 2 || superseded < 1 || breakingAffects < 2 || !directions[domain.DirectionIOwe] || !directions[domain.DirectionOwedToMe] || ru < 3 {
		t.Errorf("drafts %d, superseded %d, breaking affects %d, directions %v, russian titles %d",
			drafts, superseded, breakingAffects, directions, ru)
	}
}
