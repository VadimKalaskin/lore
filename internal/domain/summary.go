package domain

import (
	"encoding/json"
	"strings"
	"unicode"
	"unicode/utf8"
)

// MaxSummaryRunes is the length limit of Node.Summary and of an L0 line.
const MaxSummaryRunes = 120

// DeriveSummary returns the summary a node gets when its author gave none
// (ADR-0003): a convention's rule; otherwise the first sentence of the body;
// for an empty body the decision or goal attribute. A commitment's summary
// is "counterparty — title — due" (ADR-0006). The result fits
// MaxSummaryRunes.
func DeriveSummary(kind Kind, title, body string, attrs json.RawMessage) string {
	var a struct {
		Rule         string `json:"rule"`
		Decision     string `json:"decision"`
		Goal         string `json:"goal"`
		Counterparty string `json:"counterparty"`
		Due          string `json:"due"`
	}
	_ = json.Unmarshal(attrs, &a)
	if kind == KindConvention && strings.TrimSpace(a.Rule) != "" {
		return Clip(a.Rule, MaxSummaryRunes)
	}
	if kind == KindCommitment && strings.TrimSpace(a.Counterparty) != "" {
		return CommitmentSummary(a.Counterparty, title, a.Due)
	}
	for _, s := range []string{body, a.Decision, a.Goal} {
		if sent := FirstSentence(s); sent != "" {
			return Clip(sent, MaxSummaryRunes)
		}
	}
	return ""
}

// CommitmentSummary renders "counterparty — what — due" within
// MaxSummaryRunes; the title is shortened first so the counterparty and the
// date survive.
func CommitmentSummary(counterparty, title, due string) string {
	head := strings.Join(strings.Fields(counterparty), " ") + " — "
	tail := ""
	if due != "" {
		tail = " — " + due
	}
	room := MaxSummaryRunes - utf8.RuneCountInString(head) - utf8.RuneCountInString(tail)
	if room < 16 {
		return Clip(head+title+tail, MaxSummaryRunes)
	}
	return head + Clip(title, room) + tail
}

// FirstSentence returns the first sentence of markdown text: headings, list
// markers and quotes are skipped, whitespace is collapsed.
func FirstSentence(s string) string {
	var para []string
	for _, line := range strings.Split(s, "\n") {
		t := strings.TrimSpace(line)
		switch {
		case t == "" || strings.HasPrefix(t, "```") || strings.HasPrefix(t, "<"):
			if len(para) > 0 {
				return sentence(strings.Join(para, " "))
			}
			continue
		case strings.HasPrefix(t, "#"):
			if len(para) > 0 {
				return sentence(strings.Join(para, " "))
			}
			continue
		}
		t = strings.TrimSpace(strings.TrimLeft(t, ">-*+ "))
		if t != "" {
			para = append(para, t)
		}
	}
	return sentence(strings.Join(para, " "))
}

// sentence cuts text after the first ". ", "! " or "? " (or at the end).
func sentence(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	for i, r := range text {
		if r != '.' && r != '!' && r != '?' {
			continue
		}
		next := i + utf8.RuneLen(r)
		if next == len(text) || text[next] == ' ' {
			return text[:next]
		}
	}
	return text
}

// Clip shortens s to at most n runes, cutting at a word boundary and adding
// "…" when something was dropped. Whitespace is collapsed.
func Clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	cut := r[:n-1]
	if i := lastSpace(cut); i > n/2 {
		cut = cut[:i]
	}
	return strings.TrimRightFunc(string(cut), func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsPunct(r) && r != ')' && r != '`'
	}) + "…"
}

func lastSpace(r []rune) int {
	for i := len(r) - 1; i >= 0; i-- {
		if r[i] == ' ' {
			return i
		}
	}
	return -1
}
