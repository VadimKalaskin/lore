package git

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/google/uuid"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/store"
)

// RelinkResult counts what Relink changed.
type RelinkResult struct {
	Scanned int `json:"scanned"`
	Commits int `json:"commits"` // commits that gained ticket keys
	Links   int `json:"links"`   // implements edges added
	Tickets int `json:"tickets"` // ticket nodes created
}

const relinkPage = 500

// Relink re-reads the ticket keys of every stored commit with the current
// ticket patterns and adds what is missing: the ticket node, the implements
// edge and the key in attrs.ticket_keys. Sync reads only new commits, so
// widening ticket_patterns needs this for the history already imported.
// Running it again changes nothing.
func Relink(ctx context.Context, st *store.Store, m *TicketMatcher) (RelinkResult, error) {
	var res RelinkResult
	// Collect ids first: the updates below change updated_at, and paging by
	// creation time keeps the walk stable anyway.
	var ids []uuid.UUID
	var after *store.PageKey
	for {
		page, err := st.ListNodes(ctx, store.NodeFilter{
			Kinds: []domain.Kind{domain.KindCommit}, Statuses: []domain.Status{domain.StatusActive},
			Sort: store.SortCreatedDesc, After: after, Limit: relinkPage,
		})
		if err != nil {
			return res, err
		}
		for _, it := range page {
			ids = append(ids, it.ID)
		}
		if len(page) < relinkPage {
			break
		}
		k := store.KeyOf(page[len(page)-1], store.SortCreatedDesc)
		after = &k
	}

	tickets := map[string]uuid.UUID{}
	for _, id := range ids {
		res.Scanned++
		n, err := st.GetNode(ctx, id)
		if err != nil {
			return res, err
		}
		var a domain.CommitAttrs
		if err := json.Unmarshal(n.Attrs, &a); err != nil {
			return res, fmt.Errorf("commit %s attrs: %w", id, err)
		}
		text := n.Body
		if text == "" {
			text = n.Title
		}
		var missing []string
		for _, k := range m.Keys(text) {
			if !slices.Contains(a.TicketKeys, k) {
				missing = append(missing, k)
			}
		}
		if len(missing) == 0 {
			continue
		}
		links := make([]domain.Link, 0, len(missing))
		for _, k := range missing {
			tid, created, err := ensureTicket(ctx, st, k, tickets)
			if err != nil {
				return res, err
			}
			if created {
				res.Tickets++
			}
			links = append(links, domain.Link{Type: domain.EdgeImplements, ToID: tid})
		}
		if err := st.AddLinks(ctx, id, links, Actor); err != nil {
			return res, err
		}
		_, err = st.UpdateNode(ctx, id, func(cur domain.Node) (domain.Node, error) {
			var ca domain.CommitAttrs
			if err := json.Unmarshal(cur.Attrs, &ca); err != nil {
				return cur, err
			}
			for _, k := range missing {
				if !slices.Contains(ca.TicketKeys, k) {
					ca.TicketKeys = append(ca.TicketKeys, k)
				}
			}
			raw, err := json.Marshal(ca)
			cur.Attrs = raw
			return cur, err
		}, "relink tickets with current ticket_patterns", Actor)
		if err != nil {
			return res, err
		}
		res.Commits++
		res.Links += len(links)
	}
	return res, nil
}
