// Package export writes the active knowledge graph as an Obsidian-compatible
// markdown vault (`lore export md`): one file per node,
// YAML frontmatter, [[wiki-links]] for edges, folders by project and kind.
//
// Output is deterministic (no export timestamps, stable names and order), so
// a vault kept in git changes only where the knowledge changed.
package export

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"go.yaml.in/yaml/v3"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/store"
)

// Marker is the frontmatter line that identifies files written by the
// export; only such files are ever replaced or deleted.
const Marker = "lore_export: true"

// GlobalFolder holds nodes without a project.
const GlobalFolder = "_global"

const maxNameRunes = 60

// Vault is the input of Render.
type Vault struct {
	Nodes []domain.Node // nodes to export (active)
	Edges []domain.Edge // stored edges between exported nodes
	// Projects and Components name the folders; they may include nodes that
	// are not exported (e.g. an archived project).
	Projects   []domain.Node
	Components []domain.Node
}

// Load reads the active graph. Commits are left out unless withCommits.
func Load(ctx context.Context, st *store.Store, withCommits bool) (Vault, error) {
	var exclude []domain.Kind
	if !withCommits {
		exclude = []domain.Kind{domain.KindCommit}
	}
	var v Vault
	var err error
	if v.Nodes, err = st.ActiveNodes(ctx, exclude); err != nil {
		return v, err
	}
	if v.Edges, err = st.ActiveEdges(ctx); err != nil {
		return v, err
	}
	if v.Projects, err = st.Projects(ctx); err != nil {
		return v, err
	}
	if v.Components, err = st.Components(ctx); err != nil {
		return v, err
	}
	return v, nil
}

type entry struct {
	node domain.Node
	path string // vault-relative, without ".md"
}

// Render returns the vault as relative path → file content.
func Render(v Vault) (map[string]string, error) {
	slugs := map[uuid.UUID]string{}
	for _, p := range v.Projects {
		slugs[p.ID] = slugify(attrString(p, "slug"), p.Title)
	}
	compPaths := map[uuid.UUID]string{}
	for _, c := range v.Components {
		compPaths[c.ID] = attrString(c, "path")
	}

	nodes := slices.Clone(v.Nodes)
	slices.SortFunc(nodes, func(a, b domain.Node) int { return bytes.Compare(a.ID[:], b.ID[:]) })

	entries := map[uuid.UUID]*entry{}
	used := map[string]bool{}
	for _, n := range nodes {
		e := &entry{node: n, path: pathFor(n, slugs)}
		if used[strings.ToLower(e.path)] {
			// Short id suffix collision: fall back to the full id.
			e.path = strings.TrimSuffix(e.path, shortID(n.ID)) + n.ID.String()
		}
		used[strings.ToLower(e.path)] = true
		entries[n.ID] = e
	}

	out := map[uuid.UUID][]domain.Edge{}
	for _, ed := range v.Edges {
		if entries[ed.FromID] != nil && entries[ed.ToID] != nil {
			out[ed.FromID] = append(out[ed.FromID], ed)
		}
	}

	files := make(map[string]string, len(entries))
	for _, n := range nodes {
		e := entries[n.ID]
		content, err := renderNode(e, out[n.ID], entries, slugs, compPaths)
		if err != nil {
			return nil, err
		}
		files[e.path+".md"] = content
	}
	return files, nil
}

// pathFor is <project>/<kind>/<title>-<id8>; a project's own note is
// <slug>/<slug>.
func pathFor(n domain.Node, slugs map[uuid.UUID]string) string {
	if n.Kind == domain.KindProject {
		s := slugs[n.ID]
		if s == "" {
			s = slugify(attrString(n, "slug"), n.Title)
		}
		return s + "/" + s
	}
	folder := GlobalFolder
	if n.ProjectID != nil {
		if s, ok := slugs[*n.ProjectID]; ok {
			folder = s
		} else {
			folder = "_project-" + shortID(*n.ProjectID)
		}
	}
	name := n.Title
	if n.Kind == domain.KindComponent {
		name = attrString(n, "path")
	}
	return folder + "/" + string(n.Kind) + "/" + slugify(name, "untitled") + "-" + shortID(n.ID)
}

// shortID is the last 8 hex digits: the random part of a UUIDv7.
func shortID(id uuid.UUID) string {
	s := id.String()
	return s[len(s)-8:]
}

// slugify keeps letters and digits of any script (Cyrillic titles stay
// readable), lowercases them and joins the rest with single dashes.
func slugify(s, fallback string) string {
	var b strings.Builder
	dash, n := false, 0
	for _, r := range strings.ToLower(s) {
		if n >= maxNameRunes {
			break
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if dash && b.Len() > 0 {
				b.WriteByte('-')
				n++
			}
			b.WriteRune(r)
			n++
			dash = false
		} else {
			dash = true
		}
	}
	if b.Len() == 0 {
		if fallback != "" && fallback != s {
			return slugify(fallback, "")
		}
		return "untitled"
	}
	return b.String()
}

func attrString(n domain.Node, key string) string {
	var m map[string]any
	if json.Unmarshal(n.Attrs, &m) != nil {
		return ""
	}
	s, _ := m[key].(string)
	return s
}

// frontmatter fixes the key order of the YAML header.
type frontmatter struct {
	ID         string         `yaml:"id"`
	Title      string         `yaml:"title"`
	Kind       string         `yaml:"kind"`
	Status     string         `yaml:"status"`
	Project    string         `yaml:"project,omitempty"`
	Component  string         `yaml:"component,omitempty"`
	Tags       []string       `yaml:"tags,omitempty"`
	Summary    string         `yaml:"summary,omitempty"`
	Attrs      map[string]any `yaml:"attrs,omitempty"`
	CreatedBy  string         `yaml:"created_by"`
	Version    int            `yaml:"version"`
	CreatedAt  string         `yaml:"created_at"`
	UpdatedAt  string         `yaml:"updated_at"`
	LoreExport bool           `yaml:"lore_export"`
}

type link struct {
	typ   domain.EdgeType
	path  string
	title string
}

func renderNode(e *entry, edges []domain.Edge, entries map[uuid.UUID]*entry,
	slugs map[uuid.UUID]string, compPaths map[uuid.UUID]string) (string, error) {
	n := e.node
	fm := frontmatter{
		ID: n.ID.String(), Title: n.Title, Kind: string(n.Kind), Status: string(n.Status),
		Tags: n.Tags, CreatedBy: n.CreatedBy, Version: n.Version,
		CreatedAt: utc(n.CreatedAt), UpdatedAt: utc(n.UpdatedAt), LoreExport: true,
	}
	if n.Summary != n.Title {
		fm.Summary = n.Summary
	}
	if n.ProjectID != nil {
		fm.Project = slugs[*n.ProjectID]
	}
	if n.ComponentID != nil {
		fm.Component = compPaths[*n.ComponentID]
	}
	if len(n.Attrs) > 0 {
		if err := json.Unmarshal(n.Attrs, &fm.Attrs); err != nil {
			return "", fmt.Errorf("node %s attrs: %w", n.ID, err)
		}
	}
	var head bytes.Buffer
	enc := yaml.NewEncoder(&head)
	enc.SetIndent(2)
	if err := enc.Encode(fm); err != nil {
		return "", fmt.Errorf("node %s frontmatter: %w", n.ID, err)
	}
	_ = enc.Close()

	// belongs_to is virtual: to the component if any, else the project.
	var links []link
	for _, owner := range []*uuid.UUID{n.ComponentID, n.ProjectID} {
		if owner != nil && entries[*owner] != nil && *owner != n.ID {
			t := entries[*owner]
			links = append(links, link{domain.EdgeBelongsTo, t.path, t.node.Title})
			break
		}
	}
	for _, ed := range edges {
		t := entries[ed.ToID]
		links = append(links, link{ed.Type, t.path, t.node.Title})
	}
	slices.SortFunc(links, func(a, b link) int {
		if c := strings.Compare(string(a.typ), string(b.typ)); c != 0 {
			return c
		}
		return strings.Compare(a.path, b.path)
	})

	var b strings.Builder
	b.WriteString("---\n")
	b.Write(head.Bytes())
	b.WriteString("---\n\n# ")
	b.WriteString(oneLine(n.Title))
	b.WriteString("\n")
	if body := strings.TrimSpace(strings.ReplaceAll(n.Body, "\r\n", "\n")); body != "" {
		b.WriteString("\n")
		b.WriteString(body)
		b.WriteString("\n")
	}
	if len(links) > 0 {
		b.WriteString("\n## Links\n\n")
		for _, l := range links {
			fmt.Fprintf(&b, "- %s [[%s|%s]]\n", l.typ, l.path, alias(l.title))
		}
	}
	return b.String(), nil
}

func utc(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// alias makes a title safe inside [[path|alias]].
func alias(s string) string {
	s = strings.NewReplacer("|", "/", "[", "(", "]", ")").Replace(oneLine(s))
	if s == "" {
		return "untitled"
	}
	return s
}
