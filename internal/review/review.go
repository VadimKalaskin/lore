// Package review is the terminal inbox behind `lore review`: it
// walks the draft queue and applies approve, edit+approve ($EDITOR),
// reject and merge-into through the service layer.
package review

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	"go.yaml.in/yaml/v3"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/service"
)

// Editor edits text and returns the result (default: $VISUAL / $EDITOR).
type Editor func(ctx context.Context, initial []byte) ([]byte, error)

// Reviewer runs one review session.
type Reviewer struct {
	Svc    *service.Service
	In     io.Reader
	Out    io.Writer
	Edit   Editor
	By     service.Actor
	Limit  int
	reader *bufio.Reader
}

// Stats summarises a session.
type Stats struct {
	Approved, Edited, Rejected, Merged, Rescoped, Skipped int
}

func (s Stats) String() string {
	out := fmt.Sprintf("approved %d (edited %d), rejected %d, merged %d, skipped %d",
		s.Approved, s.Edited, s.Rejected, s.Merged, s.Skipped)
	if s.Rescoped > 0 {
		out += fmt.Sprintf(", rescoped %d", s.Rescoped)
	}
	return out
}

const help = "[a]pprove  [e]dit+approve  [r]eject  [m]erge-into  [s]kip  [q]uit"

// helpWithSuggestion adds the key that accepts the reviewer's suggestion.
const helpWithSuggestion = "[y] accept suggestion  " + help

// Run reviews the queue once, oldest first, until it is empty or the user quits.
func (r *Reviewer) Run(ctx context.Context) (Stats, error) {
	var st Stats
	r.reader = bufio.NewReader(r.In)
	if r.By == "" {
		r.By = service.ActorUser
	}
	if r.Edit == nil {
		r.Edit = SystemEditor
	}
	drafts, total, err := r.Svc.ReviewQueue(ctx, r.Limit)
	if err != nil {
		return st, err
	}
	if total == 0 {
		fmt.Fprintln(r.Out, "Review queue is empty.")
		return st, nil
	}
	for i, d := range drafts {
		r.render(i+1, total, d)
		keys := help
		if d.Suggestion != nil && d.Suggestion.Verdict != service.VerdictNeedsHuman {
			keys = helpWithSuggestion
		}
	action:
		for {
			choice, err := r.ask(keys + " > ")
			if errors.Is(err, io.EOF) {
				fmt.Fprintln(r.Out)
				return st, nil
			}
			if err != nil {
				return st, err
			}
			var aerr error
			switch strings.ToLower(choice) {
			case "a":
				if _, aerr = r.Svc.Approve(ctx, d.Node.ID, nil, r.By); aerr == nil {
					st.Approved++
					fmt.Fprintln(r.Out, "✓ approved")
					break action
				}
			case "e":
				var done bool
				if done, aerr = r.edit(ctx, d); aerr == nil {
					if !done {
						fmt.Fprintln(r.Out, "edit cancelled")
						continue
					}
					st.Approved++
					st.Edited++
					fmt.Fprintln(r.Out, "✓ edited and approved")
					break action
				}
			case "r":
				reason, err := r.ask("reason (optional) > ")
				if err != nil && !errors.Is(err, io.EOF) {
					return st, err
				}
				if aerr = r.Svc.Reject(ctx, d.Node.ID, reason, r.By); aerr == nil {
					st.Rejected++
					fmt.Fprintln(r.Out, "✗ rejected")
					break action
				}
			case "m":
				var done bool
				if done, aerr = r.merge(ctx, d); aerr == nil && done {
					st.Merged++
					fmt.Fprintln(r.Out, "⇢ merged")
					break action
				}
			case "y":
				if d.Suggestion == nil || d.Suggestion.Verdict == service.VerdictNeedsHuman {
					fmt.Fprintln(r.Out, "no suggestion to accept; "+keys)
					continue
				}
				var res service.ApplyResult
				// A human accepting the suggestion may approve.
				if res, aerr = r.Svc.ApplySuggestion(ctx, d.Node.ID, service.ApplyOptions{By: r.By, AllowApprove: true}); aerr == nil {
					switch res.Verdict {
					case service.VerdictApprove:
						st.Approved++
						fmt.Fprintln(r.Out, "✓ approved (suggestion)")
					case service.VerdictReject:
						st.Rejected++
						fmt.Fprintln(r.Out, "✗ rejected (suggestion)")
					case service.VerdictMerge:
						st.Merged++
						fmt.Fprintln(r.Out, "⇢ merged (suggestion)")
					case service.VerdictRescope:
						st.Rescoped++
						scope := "global"
						if res.Project != nil {
							scope = *res.Project
						}
						fmt.Fprintf(r.Out, "↷ moved to %s; still a draft\n", scope)
					}
					break action
				}
			case "s", "":
				st.Skipped++
				break action
			case "q":
				return st, nil
			default:
				fmt.Fprintln(r.Out, "unknown choice; "+help)
				continue
			}
			if aerr != nil {
				fmt.Fprintf(r.Out, "error: %v\n", aerr)
			}
		}
	}
	if total > len(drafts) {
		fmt.Fprintf(r.Out, "%d more drafts in the queue; run lore review again.\n", total-len(drafts))
	}
	return st, nil
}

func (r *Reviewer) ask(prompt string) (string, error) {
	fmt.Fprint(r.Out, prompt)
	line, err := r.reader.ReadString('\n')
	if err != nil && (line == "" || !errors.Is(err, io.EOF)) {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

func (r *Reviewer) render(i, total int, d service.DraftView) {
	n := d.Node
	w := r.Out
	scope := d.Project
	if scope == "" {
		scope = "global"
	}
	conf := ""
	if n.Confidence != nil {
		conf = fmt.Sprintf(" · confidence %.2f", *n.Confidence)
	}
	fmt.Fprintf(w, "\n── [%d/%d] %s · %s%s · by %s · %s\n", i, total, n.Kind, scope, conf, n.CreatedBy, n.ID)
	fmt.Fprintf(w, "Title:    %s\n", n.Title)
	if n.Summary != "" && n.Summary != n.Title {
		fmt.Fprintf(w, "Summary:  %s\n", n.Summary)
	}
	if n.Evidence != "" {
		fmt.Fprintf(w, "Evidence: %s\n", indent(quote(n.Evidence), "          "))
	}
	for _, s := range d.Sources {
		fmt.Fprintf(w, "Source:   %s (%s)\n", s.URI, s.SourceType)
	}
	if a := compactAttrs(n.Attrs); a != "" {
		fmt.Fprintf(w, "Attrs:    %s\n", a)
	}
	if strings.TrimSpace(n.Body) != "" {
		fmt.Fprintf(w, "Body:\n%s\n", indent(strings.TrimSpace(n.Body), "  "))
	}
	if d.UpdateOf != nil {
		fmt.Fprintf(w, "Updates:  %s %q (%s) — approving applies this draft to it\n", d.UpdateOf.ID, d.UpdateOf.Title, d.UpdateOf.Status)
	}
	for _, c := range d.Candidates {
		fmt.Fprintf(w, "Similar:  %s %q (%s)\n", c.ID, c.Title, c.Status)
	}
	if sg := d.Suggestion; sg != nil {
		target := ""
		switch {
		case sg.MergeTitle != nil:
			target = fmt.Sprintf(" into %q", *sg.MergeTitle)
		case sg.RescopeTo != nil:
			target = " to " + *sg.RescopeTo
		case len(sg.Patch) > 0:
			target = " with edits " + string(sg.Patch)
		}
		fmt.Fprintf(w, "Reviewer: %s%s · %.0f%% · %s (%s)\n", sg.Verdict, target, sg.Confidence*100, sg.Reason, sg.Model)
	}
}

func quote(s string) string { return "> " + strings.ReplaceAll(strings.TrimSpace(s), "\n", "\n> ") }

func indent(s, pad string) string { return strings.ReplaceAll(s, "\n", "\n"+pad) }

func compactAttrs(raw json.RawMessage) string {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil || len(m) == 0 {
		return ""
	}
	b, _ := json.Marshal(m)
	return string(b)
}

func (r *Reviewer) merge(ctx context.Context, d service.DraftView) (bool, error) {
	def := ""
	switch {
	case d.UpdateOf != nil:
		def = d.UpdateOf.ID.String()
	case len(d.Candidates) > 0:
		def = d.Candidates[0].ID.String()
	}
	prompt := "merge into id > "
	if def != "" {
		prompt = fmt.Sprintf("merge into id [%s] > ", def)
	}
	in, err := r.ask(prompt)
	if err != nil && !errors.Is(err, io.EOF) {
		return false, err
	}
	if in == "" {
		in = def
	}
	if in == "" {
		fmt.Fprintln(r.Out, "no target given")
		return false, nil
	}
	id, err := uuid.Parse(in)
	if err != nil {
		return false, fmt.Errorf("%q is not a node id", in)
	}
	_, err = r.Svc.MergeInto(ctx, d.Node.ID, id, r.By)
	return err == nil, err
}

// editDoc is the YAML header of the edit buffer; the body follows "---".
type editDoc struct {
	Title   string         `yaml:"title"`
	Summary string         `yaml:"summary"`
	Tags    []string       `yaml:"tags"`
	Attrs   map[string]any `yaml:"attrs"`
}

const editHeader = "# Edit the draft; save and quit to approve. Empty the file to cancel.\n" +
	"# The markdown body goes below the --- line.\n"

// EditBuffer renders a draft for the editor.
func EditBuffer(n domain.Node) ([]byte, error) {
	var attrs map[string]any
	_ = json.Unmarshal(n.Attrs, &attrs)
	head, err := yaml.Marshal(editDoc{Title: n.Title, Summary: n.Summary, Tags: n.Tags, Attrs: attrs})
	if err != nil {
		return nil, err
	}
	return []byte(editHeader + string(head) + "---\n" + n.Body), nil
}

// ParseEditBuffer turns an edited buffer into a patch; ok=false means the
// user cancelled (empty buffer).
func ParseEditBuffer(buf []byte) (service.Patch, bool, error) {
	if len(bytes.TrimSpace(stripComments(buf))) == 0 {
		return service.Patch{}, false, nil
	}
	head, body, found := strings.Cut(string(buf), "\n---\n")
	if !found {
		head, body, found = strings.Cut(string(buf), "\n---")
	}
	if !found {
		return service.Patch{}, false, errors.New("missing --- line between header and body")
	}
	var doc editDoc
	if err := yaml.Unmarshal([]byte(head), &doc); err != nil {
		return service.Patch{}, false, fmt.Errorf("header: %w", err)
	}
	attrs, err := json.Marshal(doc.Attrs)
	if err != nil {
		return service.Patch{}, false, err
	}
	if doc.Attrs == nil {
		attrs = nil
	}
	tags := doc.Tags
	if tags == nil {
		tags = []string{}
	}
	return service.Patch{Title: &doc.Title, Summary: &doc.Summary, Body: &body, Tags: &tags, Attrs: attrs}, true, nil
}

func stripComments(b []byte) []byte {
	var out [][]byte
	for _, l := range bytes.Split(b, []byte("\n")) {
		if !bytes.HasPrefix(bytes.TrimSpace(l), []byte("#")) {
			out = append(out, l)
		}
	}
	return bytes.Join(out, []byte("\n"))
}

func (r *Reviewer) edit(ctx context.Context, d service.DraftView) (bool, error) {
	buf, err := EditBuffer(d.Node)
	if err != nil {
		return false, err
	}
	out, err := r.Edit(ctx, buf)
	if err != nil {
		return false, err
	}
	p, ok, err := ParseEditBuffer(out)
	if err != nil || !ok {
		return false, err
	}
	// Attrs are replaced as a whole: keys the user deleted are removed.
	if p.Attrs != nil {
		var cur map[string]json.RawMessage
		_ = json.Unmarshal(d.Node.Attrs, &cur)
		var next map[string]json.RawMessage
		_ = json.Unmarshal(p.Attrs, &next)
		for k := range cur {
			if _, keep := next[k]; !keep {
				next[k] = json.RawMessage("null")
			}
		}
		p.Attrs, _ = json.Marshal(next)
	}
	_, err = r.Svc.Approve(ctx, d.Node.ID, &p, r.By)
	return err == nil, err
}

// SystemEditor opens $VISUAL or $EDITOR (default vi) on a temp file.
func SystemEditor(ctx context.Context, initial []byte) ([]byte, error) {
	f, err := os.CreateTemp("", "lore-review-*.md")
	if err != nil {
		return nil, err
	}
	path := f.Name()
	defer os.Remove(path)
	if _, err := f.Write(initial); err != nil {
		f.Close()
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	editor := os.Getenv("VISUAL")
	if editor == "" {
		editor = os.Getenv("EDITOR")
	}
	if editor == "" {
		editor = "vi"
	}
	// $EDITOR may carry flags ("code --wait").
	parts := strings.Fields(editor)
	cmd := exec.CommandContext(ctx, parts[0], append(parts[1:], filepath.Clean(path))...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("editor %s: %w", editor, err)
	}
	return os.ReadFile(path)
}
