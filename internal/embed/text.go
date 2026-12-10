package embed

import (
	"encoding/json"
	"strings"
)

// MaxTextRunes caps the embedded text. bge-m3 takes 8192 tokens; long
// imported documents are cut so one request stays fast, and their opening
// (title, summary, rules) is what search needs most.
const MaxTextRunes = 8000

// textAttrs are attrs keys whose values carry meaning worth embedding, in
// output order. Machine fields (hashes, enums, dates) are left out.
var textAttrs = []string{
	"rule", "rationale", "context", "decision", "consequences", "goal",
	"aliases", "affected", "slug", "path", "stack",
}

// Text builds the text embedded for a node: title, meaningful attrs, body.
func Text(title, body string, attrs json.RawMessage) string {
	var b strings.Builder
	b.WriteString(strings.TrimSpace(title))
	var m map[string]json.RawMessage
	if len(attrs) > 0 && json.Unmarshal(attrs, &m) == nil {
		for _, k := range textAttrs {
			for _, s := range strs(m[k]) {
				// A convention's rule defaults to its title: skip repeats.
				if s != "" && s != strings.TrimSpace(title) {
					b.WriteString("\n")
					b.WriteString(s)
				}
			}
		}
		var alts []struct {
			Option string `json:"option"`
			WhyNot string `json:"why_not"`
		}
		if json.Unmarshal(m["alternatives"], &alts) == nil {
			for _, a := range alts {
				b.WriteString("\n" + strings.TrimSpace(a.Option+" "+a.WhyNot))
			}
		}
		var steps []struct {
			Text string `json:"text"`
		}
		if json.Unmarshal(m["steps"], &steps) == nil {
			for _, s := range steps {
				b.WriteString("\n" + s.Text)
			}
		}
	}
	if body = strings.TrimSpace(body); body != "" {
		b.WriteString("\n\n")
		b.WriteString(body)
	}
	out := b.String()
	if r := []rune(out); len(r) > MaxTextRunes {
		out = string(r[:MaxTextRunes])
	}
	return out
}

// strs decodes a JSON string or array of strings; anything else is empty.
func strs(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return []string{strings.TrimSpace(s)}
	}
	var ss []string
	if json.Unmarshal(raw, &ss) == nil {
		return []string{strings.Join(ss, ", ")}
	}
	return nil
}
