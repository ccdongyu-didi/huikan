package tradeapp

import (
	"context"
	"database/sql"
	"strings"

	"huikan/internal/review"
)

func autoEligible(i *Item) bool {
	return i != nil && strings.HasPrefix(i.Ref, "close:") && len(i.Lots) > 1 &&
		i.Account != "" && !i.Conflict && i.Source != "conflict" && i.Source != "unmapped"
}

// InitializeAutomatic upgrades current workspaces in the same lock order as
// imports. Discovery only reads the authenticated database, never a global DB.
func (s Service) InitializeAutomatic(ctx context.Context) error {
	return s.write(ctx, func(tx *sql.Tx, space string) error {
		refs, err := s.Ungrouped(ctx, tx)
		if err != nil || len(refs) == 0 {
			return err
		}
		items, err := s.Read(ctx, tx, "", refs, nil, WithDates)
		if err != nil {
			return err
		}
		dirty := map[string]bool{}
		if err = bindAutomatic(ctx, tx, space, items, dirty); err != nil {
			return err
		}
		for _, day := range keys(dirty) {
			if err = review.Bump(ctx, tx, "day:"+day); err != nil {
				return err
			}
		}
		return nil
	})
}

func bindAutomatic(ctx context.Context, tx *sql.Tx, space string, items map[string]*Item, dirty map[string]bool) error {
	for _, ref := range keys(items) {
		item := items[ref]
		if !autoEligible(item) {
			continue
		}
		added, err := review.BindAutomatic(ctx, tx, space, ref, item.Account, item.Date)
		if err != nil {
			return err
		}
		if added && dirty != nil {
			dirty[item.Date] = true
		}
	}
	return nil
}

// An automatic association is not a user decision to transfer to a new exit.
// Restore its underlying suggestion preference before normal reconciliation.
func (c *changes) releaseAutomatic(b *review.Book, ref string, m review.Member, g *review.Group) error {
	if err := review.SetStatus(c.ctx, c.tx, g, review.Dissolved); err != nil {
		return err
	}
	if g.Kept {
		if err := review.KeepSingle(c.ctx, c.tx, ref); err != nil {
			return err
		}
		m.GroupID = ""
		b.Members[ref] = m
	} else {
		if err := review.RemoveMember(c.ctx, c.tx, ref); err != nil {
			return err
		}
		delete(b.Members, ref)
	}
	c.dirty[m.Date] = true
	return nil
}
