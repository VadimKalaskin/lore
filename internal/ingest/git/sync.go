package git

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/redact"
	"github.com/VadimKalaskin/lore/internal/store"
)

// Actor is created_by of every node the poller writes.
const Actor = "ingest:git"

// maxFiles caps attrs.files of one commit (huge vendor commits).
const maxFiles = 200

// nonTicketPrefixes are upper-case prefixes that match the default ticket
// pattern but name standards, not Jira projects (UTF-8, SHA-256, …).
var nonTicketPrefixes = []string{
	"UTF", "UCS", "SHA", "MD", "ISO", "RFC", "HTTP", "HTTPS", "TLS", "SSL", "AES", "RSA", "ECDSA", "PHP",
	"ES", "ECMA", "IPV", "UTC", "GMT", "CVE", "PSR", "OAUTH", "GPT", "X", "PG", "MYSQL", "WIN", "IOS",
	"ANDROID", "API", "V", "H", "HS", "RS", "PKCS", "CP", "KOI", "BASE", "DNS",
}

// TicketMatcher finds ticket keys with the configured ticket_patterns.
type TicketMatcher struct{ res []*regexp.Regexp }

// NewTicketMatcher compiles patterns (config ticket_patterns).
func NewTicketMatcher(patterns []string) (*TicketMatcher, error) {
	m := &TicketMatcher{}
	for _, p := range patterns {
		re, err := regexp.Compile(p)
		if err != nil {
			return nil, fmt.Errorf("ticket pattern %q: %w", p, err)
		}
		m.res = append(m.res, re)
	}
	return m, nil
}

// Keys returns distinct ticket keys mentioned in s, in order of appearance,
// upper-cased so that a case-insensitive pattern ((?i)\bacme-\d+\b) maps
// "acme-236" to ticket ACME-236. Keys with a zero number (ACME-00, a
// placeholder) are ignored.
func (m *TicketMatcher) Keys(s string) []string {
	var out []string
	for _, re := range m.res {
		for _, k := range re.FindAllString(s, -1) {
			k = strings.ToUpper(k)
			prefix, num, _ := strings.Cut(k, "-")
			if slices.Contains(nonTicketPrefixes, prefix) || strings.Trim(num, "0") == "" || slices.Contains(out, k) {
				continue
			}
			out = append(out, k)
		}
	}
	return out
}

// Options configure a sync run.
type Options struct {
	Tickets *TicketMatcher
	// Since limits the first run of a repository (no cursor yet); zero = all history.
	Since    time.Time
	Redactor *redact.Redactor
}

// Result summarises one repository.
type Result struct {
	Repo     string `json:"repo"`
	New      int    `json:"new"`
	Existing int    `json:"existing"`
	Merges   int    `json:"merges"`
	Tickets  int    `json:"tickets"`
	First    bool   `json:"first_sync"`
}

// CursorKey is the sync_state key of a repository checkout.
func CursorKey(repo string) string { return "git:" + repo }

type cursor struct {
	Tips []string `json:"tips"`
}

// Sync imports commits of one checkout of project that are new since the
// previous run. Commit nodes are active right away (deterministic facts);
// the cursor advances only after every commit is stored.
func Sync(ctx context.Context, st *store.Store, project domain.Node, repo string, opts Options) (Result, error) {
	res := Result{Repo: repo}
	if opts.Redactor == nil {
		opts.Redactor = redact.New()
	}
	if opts.Tickets == nil {
		opts.Tickets = &TicketMatcher{}
	}
	raw, err := st.Cursor(ctx, CursorKey(repo))
	if err != nil {
		return res, err
	}
	var cur cursor
	since := time.Time{}
	if raw == "" {
		res.First, since = true, opts.Since
	} else if err := json.Unmarshal([]byte(raw), &cur); err != nil {
		return res, fmt.Errorf("decode cursor of %s: %w", repo, err)
	}
	tips, err := Tips(ctx, repo)
	if err != nil {
		return res, err
	}
	commits, err := Log(ctx, repo, cur.Tips, since)
	if err != nil {
		return res, err
	}
	comps, err := components(ctx, st, project.ID)
	if err != nil {
		return res, err
	}
	tickets := map[string]uuid.UUID{}
	for _, c := range commits {
		created, newTickets, err := storeCommit(ctx, st, project, comps, c, opts, tickets)
		if err != nil {
			return res, fmt.Errorf("commit %s: %w", c.Hash, err)
		}
		res.Tickets += newTickets
		if !created {
			res.Existing++
			continue
		}
		res.New++
		if c.Merge() {
			res.Merges++
		}
	}
	next, err := json.Marshal(cursor{Tips: tips})
	if err != nil {
		return res, err
	}
	return res, st.SetCursor(ctx, CursorKey(repo), string(next))
}

type component struct {
	id   uuid.UUID
	path string
}

func components(ctx context.Context, st *store.Store, projectID uuid.UUID) ([]component, error) {
	all, err := st.Components(ctx)
	if err != nil {
		return nil, err
	}
	var out []component
	for _, c := range all {
		if c.ProjectID == nil || *c.ProjectID != projectID {
			continue
		}
		var a domain.ComponentAttrs
		if json.Unmarshal(c.Attrs, &a) == nil && a.Path != "" {
			out = append(out, component{id: c.ID, path: strings.Trim(path.Clean(a.Path), "/")})
		}
	}
	return out, nil
}

// componentOf returns the component that contains every changed file, or
// nil when the files span several components or the repository root.
func componentOf(comps []component, files []string) *uuid.UUID {
	if len(files) == 0 {
		return nil
	}
	var best *component
	for i := range comps {
		c := &comps[i]
		all := true
		for _, f := range files {
			if !strings.HasPrefix(f, c.path+"/") {
				all = false
				break
			}
		}
		if all && (best == nil || len(c.path) > len(best.path)) {
			best = c
		}
	}
	if best == nil {
		return nil
	}
	return &best.id
}

func storeCommit(ctx context.Context, st *store.Store, project domain.Node, comps []component, c Commit,
	opts Options, tickets map[string]uuid.UUID) (bool, int, error) {
	if _, err := st.CommitByHash(ctx, c.Hash); err == nil {
		return false, 0, nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return false, 0, err
	}
	message, _ := opts.Redactor.Text(c.Message)
	keys := opts.Tickets.Keys(c.Message)
	newTickets := 0
	var links []domain.Link
	for _, k := range keys {
		id, created, err := ensureTicket(ctx, st, k, tickets)
		if err != nil {
			return false, 0, err
		}
		if created {
			newTickets++
		}
		links = append(links, domain.Link{Type: domain.EdgeImplements, ToID: id})
	}
	files := c.Files
	if len(files) > maxFiles {
		files = files[:maxFiles]
	}
	attrs, err := json.Marshal(domain.CommitAttrs{
		Hash: c.Hash, Author: c.Author, CommittedAt: c.CommittedAt.Format(time.RFC3339), Files: files,
		Branch: c.Branch(), TicketKeys: keys, Merge: c.Merge(),
	})
	if err != nil {
		return false, 0, err
	}
	title, _ := opts.Redactor.Text(c.Subject())
	if title = trim(title, 200); title == "" {
		title = "commit " + c.Hash[:min(len(c.Hash), 12)]
	}
	pid := project.ID
	_, err = st.CreateNode(ctx, store.NewNode{
		Kind: domain.KindCommit, Title: title, Body: message, ProjectID: &pid, ComponentID: componentOf(comps, c.Files),
		Attrs: attrs, CreatedBy: Actor, Links: links, Reason: "git " + c.Hash,
	})
	if errors.Is(err, store.ErrConflict) {
		// Another checkout of the same remote stored it first.
		return false, newTickets, nil
	}
	return err == nil, newTickets, err
}

// ensureTicket returns the ticket node of key, creating it on first mention.
// Tickets are global: one Jira key can be referenced from several repos.
func ensureTicket(ctx context.Context, st *store.Store, key string, cache map[string]uuid.UUID) (uuid.UUID, bool, error) {
	if id, ok := cache[key]; ok {
		return id, false, nil
	}
	n, err := st.TicketByKey(ctx, key)
	if err == nil {
		cache[key] = n.ID
		return n.ID, false, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return uuid.Nil, false, err
	}
	attrs, _ := json.Marshal(domain.TicketAttrs{Key: key})
	n, err = st.CreateNode(ctx, store.NewNode{Kind: domain.KindTicket, Title: key, Attrs: attrs, CreatedBy: Actor,
		Reason: "first mention in a commit"})
	if errors.Is(err, store.ErrConflict) {
		n, err = st.TicketByKey(ctx, key)
		if err != nil {
			return uuid.Nil, false, err
		}
		cache[key] = n.ID
		return n.ID, false, nil
	}
	if err != nil {
		return uuid.Nil, false, err
	}
	cache[key] = n.ID
	return n.ID, true, nil
}

func trim(s string, max int) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > max {
		return strings.TrimSpace(string(r[:max-1])) + "…"
	}
	return s
}
