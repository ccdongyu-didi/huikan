package tradeapp

import (
	"context"
	"database/sql"
	"reflect"
	"strings"

	"huikan/internal/ledger"
	"huikan/internal/review"
)

// changes lives only for the caller's transaction. Capture precedes any account
// upsert, replacement or duplicate-key update. Reconciliation sees only the
// final ledger, never the temporary gap between a delete and its replacement.
type changes struct {
	service  Service
	ctx      context.Context
	tx       *sql.Tx
	batch    *ledger.ImportChanges
	before   map[string]*Item
	affected map[string]bool
	marks    map[string]review.Marks
	deleted  map[string]bool
	dirty    map[string]bool
	released []string
}

func (s Service) newChanges(ctx context.Context, tx *sql.Tx) *changes {
	b := &ledger.ImportChanges{Archive: map[string]bool{}, Masked: map[string]bool{}}
	c := &changes{service: s, ctx: ctx, tx: tx, batch: b, before: map[string]*Item{}, affected: map[string]bool{}, marks: map[string]review.Marks{}, deleted: map[string]bool{}, dirty: map[string]bool{}}
	b.Before = c.prepare
	b.Finish = c.finish
	return c
}

func (s Service) BeginImport(ctx context.Context, tx *sql.Tx) (*ledger.ImportChanges, error) {
	if _, err := review.Lock(ctx, tx); err != nil {
		return nil, err
	}
	return s.newChanges(ctx, tx).batch, nil
}

func (c *changes) prepare(items []ledger.Match) error {
	refs, ids := map[string]bool{}, map[string]bool{}
	for _, m := range items {
		refs["close:"+m.CloseID] = true
		ids[m.ID] = true
		ids["ibkr-realized-"+m.CloseID] = true
	}
	return c.capture(keys(refs), keys(ids))
}

func (c *changes) capture(refs, ids []string) error {
	prev, err := c.service.Read(c.ctx, c.tx, "", refs, ids, BeforeWrite)
	if err != nil {
		return err
	}
	for key, item := range prev {
		if c.affected[key] {
			continue
		}
		c.before[key] = item
		c.affected[key] = true
		for id, masked := range item.Masked {
			c.batch.Masked[id] = masked
		}
		// Broker reviews live independently of ledger rows. Capture old manual
		// content here since the first broker association changes its storage key.
		if strings.HasPrefix(key, "trade:") {
			marks, err := review.ReadMarks(c.ctx, c.tx, key)
			if err != nil {
				return err
			}
			if note := item.Lots[0].Note; note != "" {
				marks.Note = &note
			}
			c.marks[key] = marks
		}
	}
	for _, ref := range refs {
		c.affected[ref] = true
	}
	return nil
}

func (c *changes) finish() error {
	b := c.batch
	if len(c.affected) == 0 && len(b.Rows) == 0 && !b.CheckSaved && len(b.Archive) == 0 {
		return nil
	}
	ctx, tx := c.ctx, c.tx
	saved, err := review.SavedRefs(ctx, tx)
	if err != nil {
		return err
	}
	for ref := range saved {
		if b.CheckSaved || b.Archive[ref] {
			c.affected[ref] = true
		}
	}
	// An earlier date conflict may have released an automatic group entirely.
	// Archive-only corrections have no row changes to rediscover that exit.
	if b.CheckSaved || len(b.Archive) > 0 {
		refs, err := c.service.Ungrouped(ctx, tx)
		if err != nil {
			return err
		}
		for _, ref := range refs {
			if b.CheckSaved || b.Archive[ref] {
				c.affected[ref] = true
			}
		}
	}
	moved := map[string][]ledger.RowChange{}
	sources := map[string]int{}
	for _, r := range b.Rows {
		if err := review.Bump(ctx, tx, "row:"+r.ID); err != nil {
			return err
		}
		if r.To != "" {
			c.affected[r.To] = true
		}
		if r.From != "" && r.From != r.To {
			moved[r.From] = append(moved[r.From], r)
			sources[r.To]++
		}
	}
	final, err := c.service.Read(ctx, tx, "", keys(c.affected), nil, WithDates)
	if err != nil {
		return err
	}
	days := map[string]bool{}
	for _, ref := range keys(c.affected) {
		old, now := c.before[ref], final[ref]
		if d := saved[ref]; d != "" {
			days[d] = true
		}
		if old != nil {
			if now == nil || !sameClosing(old, now) {
				c.dirty[old.Date] = true
			}
			if now == nil && len(moved[ref]) > 0 {
				days[old.Date] = true
			}
		}
		if now != nil && (old != nil && !sameClosing(old, now) || old == nil && !b.Archive[ref] && !b.CheckSaved) {
			c.dirty[now.Date] = true
		}
	}
	// A newly inserted row can collide with orphaned pre-upgrade review keys.
	for _, r := range b.Rows {
		if r.To == "" || c.before[r.To] != nil || final[r.To] == nil {
			continue
		}
		c.dirty[final[r.To].Date] = true
	}
	if len(b.Rows) > 0 {
		if err := c.quarantineOrphans(final); err != nil {
			return err
		}
	}
	for _, date := range keys(days) {
		book, err := review.ReadBook(ctx, tx, date)
		if err != nil {
			return err
		}
		if err := c.reconcileDay(date, book, final, moved, sources); err != nil {
			return err
		}
	}
	// Creation runs after manual departures, including a surviving exit
	// of a dissolved manual group which was not part of this import.
	if len(c.released) > 0 {
		left, err := c.service.Read(ctx, tx, "", c.released, nil, WithDates)
		if err != nil {
			return err
		}
		for k, i := range left {
			final[k] = i
		}
	}
	space, err := review.WorkspaceKey(ctx, tx)
	if err != nil {
		return err
	}
	for ref, old := range c.before {
		if strings.HasPrefix(ref, "close:") && (final[ref] == nil || old.Date != final[ref].Date || old.Account != final[ref].Account) {
			if err := review.ForgetAutomatic(ctx, tx, space, ref, old.Account, old.Date); err != nil {
				return err
			}
		}
	}
	if err := bindAutomatic(ctx, tx, space, final, c.dirty); err != nil {
		return err
	}
	for _, day := range keys(c.dirty) {
		if day != "" {
			if err := review.Bump(ctx, tx, "day:"+day); err != nil {
				return err
			}
		}
	}
	return nil
}

func sameClosing(a, b *Item) bool {
	if a.Account != b.Account || len(a.Lots) != len(b.Lots) || !reflect.DeepEqual(a.Versions, b.Versions) {
		return false
	}
	for i, x := range a.Lots {
		y := b.Lots[i]
		x.Note, y.Note = "", ""
		if !reflect.DeepEqual(x, y) {
			return false
		}
	}
	return true
}

func (c *changes) quarantineOrphans(final map[string]*Item) error {
	check := map[string]bool{}
	for _, r := range c.batch.Rows {
		if r.From == "" && r.To != "" && c.before[r.To] == nil && final[r.To] != nil {
			check[r.To] = true
		}
	}
	if len(check) == 0 {
		return nil
	}
	marked, err := review.MarkedRefs(c.ctx, c.tx)
	if err != nil {
		return err
	}
	for ref := range check {
		if !marked[ref] {
			continue
		}
		m, err := review.ReadMarks(c.ctx, c.tx, ref)
		if err != nil {
			return err
		}
		i := final[ref]
		p := &review.Pending{Kind: "orphan", OriginalDate: i.Date, OriginalRef: ref, Phase: "pending", Details: review.Details{Previous: &m, Reason: "原交易已不存在，旧复盘单独保留"}}
		if err = review.SavePending(c.ctx, c.tx, p); err != nil {
			return err
		}
		if err = review.Clear(c.ctx, c.tx, review.Ref(ref)); err != nil {
			return err
		}
	}
	return nil
}

func (c *changes) save(b *review.Book, p *review.Pending) error {
	if err := review.SavePending(c.ctx, c.tx, p); err != nil {
		return err
	}
	b.Pending[p.ID] = p
	c.dirty[p.OriginalDate] = true
	if p.Date != "" {
		c.dirty[p.Date] = true
	}
	return nil
}

// reconcileDay computes every departure before deciding whether a group
// survives. A group with a single remaining member becomes read-only history.
func (c *changes) reconcileDay(date string, b *review.Book, final map[string]*Item, moved map[string][]ledger.RowChange, sources map[string]int) error {
	touched := map[string]bool{}
	for _, p := range b.Pending {
		if !p.Open() || !c.affected[p.Ref] || p.Date != date {
			continue
		}
		i := final[p.Ref]
		if i == nil || c.deleted[p.Ref] || i.Date != date || i.Conflict || p.Kind == "conflict" && i.Account != p.Account {
			if p.Kind == "conflict" {
				touched[p.GroupID] = true
				p.Phase = "resolved"
			}
			p.Ref, p.Date = "", ""
			if err := c.save(b, p); err != nil {
				return err
			}
		} else if p.Kind == "conflict" && i.ArchiveDate != "" && p.ArchiveDate != i.ArchiveDate {
			p.ArchiveDate = i.ArchiveDate
			if err := c.save(b, p); err != nil {
				return err
			}
		}
	}
	for _, ref := range keys(c.affected) {
		i, old := final[ref], c.before[ref]
		m, decided := b.Members[ref]
		if g := b.Groups[m.GroupID]; g != nil && g.Automatic {
			if autoEligible(i) && i.Account == m.Account && i.Date == m.Date {
				continue
			}
			if err := c.releaseAutomatic(b, ref, m, g); err != nil {
				return err
			}
			m, decided = b.Members[ref]
		}
		if i == nil && old != nil && old.Date == date && len(moved[ref]) > 0 && !c.deleted[ref] {
			if err := c.remap(b, ref, old, final, moved[ref], sources); err != nil {
				return err
			}
			touched[m.GroupID] = true
			continue
		}
		if !decided {
			continue
		}
		if i == nil || i.Date != m.Date || i.Account != m.Account || i.Conflict {
			if err := review.RemoveMember(c.ctx, c.tx, ref); err != nil {
				return err
			}
			delete(b.Members, ref)
			touched[m.GroupID] = true
			p := &review.Pending{Kind: "change", OriginalRef: ref, OriginalDate: date, GroupID: m.GroupID, Phase: "notice", Details: review.Details{Account: m.Account, Reason: "原平仓已删除，已解除归属"}}
			if i != nil {
				p.Reason = "平仓范围已变化，已解除原归属"
				if i.Date != date {
					p.Reason = "平仓日期已修正为 " + i.Date + "，已解除原归属"
					p.Date = i.Date
				}
			}
			if err := c.save(b, p); err != nil {
				return err
			}
			continue
		}
		if m.GroupID != "" && i.Source == "conflict" {
			touched[m.GroupID] = true
			if !hasConflict(b, ref, m.GroupID) {
				p := &review.Pending{Kind: "conflict", OriginalRef: ref, Ref: ref, OriginalDate: date, Date: date, GroupID: m.GroupID, Phase: "pending",
					Details: review.Details{Account: m.Account, ArchiveDate: i.ArchiveDate, Reason: "归档与账本不一致，请核对后处理"}}
				if err := c.save(b, p); err != nil {
					return err
				}
			}
		}
	}
	delete(touched, "")
	for id := range touched {
		g := b.Groups[id]
		if g == nil || g.Status == review.Dissolved {
			continue
		}
		var members []string
		suspended := false
		for ref, m := range b.Members {
			if m.GroupID == id {
				members = append(members, ref)
				suspended = suspended || hasConflict(b, ref, id)
			}
		}
		status := review.Active
		if suspended {
			status = review.Suspended
		}
		if len(members) < 2 {
			status = review.Dissolved
			for _, ref := range members {
				c.released = append(c.released, ref)
				if err := review.KeepSingle(c.ctx, c.tx, ref); err != nil {
					return err
				}
				for _, p := range b.Pending {
					if p.Kind == "conflict" && p.Ref == ref && p.GroupID == id && p.Phase == "pending" {
						p.Phase = "detached"
						if err := c.save(b, p); err != nil {
							return err
						}
					}
				}
			}
		}
		if err := review.SetStatus(c.ctx, c.tx, g, status); err != nil {
			return err
		}
	}
	return nil
}

func hasConflict(b *review.Book, ref, group string) bool {
	for _, p := range b.Pending {
		if p.Kind == "conflict" && p.Ref == ref && p.GroupID == group && p.Phase == "pending" {
			return true
		}
	}
	return false
}
func (c *changes) remap(b *review.Book, ref string, old *Item, final map[string]*Item, moves []ledger.RowChange, sources map[string]int) error {
	ctx, tx := c.ctx, c.tx
	m, decided := b.Members[ref]
	if decided {
		if err := review.RemoveMember(ctx, tx, ref); err != nil {
			return err
		}
		delete(b.Members, ref)
	}
	previous, captured := c.marks[ref]
	if !captured {
		var err error
		previous, err = review.ReadMarks(ctx, tx, ref)
		if err != nil {
			return err
		}
	}
	r := moves[0]
	if len(moves) != 1 {
		r.To = ""
	}
	target := final[r.To]
	equivalent := r.Proven && target != nil && old.Date == target.Date && old.Account == target.Account && target.eligible() && sources[r.To] == 1 && strings.HasPrefix(ref, "close:") == strings.HasPrefix(r.To, "close:")
	p := &review.Pending{Kind: "remap", OriginalDate: old.Date, OriginalRef: ref, GroupID: m.GroupID, Phase: "pending",
		Details: review.Details{Account: old.Account, OriginalVersion: old.Versions[r.ID], KeptSingle: decided && m.GroupID == "", Reason: "平仓引用已变化，原决定已保留供核对"}}
	if target != nil {
		p.Ref, p.Date = r.To, target.Date
		if strings.HasPrefix(ref, "trade:") && previous.Note != nil {
			if version, ok := target.Versions[r.ID]; ok {
				p.MaskedRow, p.MaskedVersion = r.ID, version
			}
		}
	}
	_, occupied := b.Members[r.To]
	needCheck := !equivalent || occupied
	if equivalent && !occupied && decided {
		if err := review.InsertMember(ctx, tx, r.To, m); err != nil {
			return err
		}
		b.Members[r.To] = m
	}
	if !previous.Empty() {
		existing, err := review.ReadMarks(ctx, tx, r.To)
		if err != nil {
			return err
		}
		if equivalent && existing.Empty() && strings.HasPrefix(r.To, "close:") {
			if err := previous.Restore(ctx, tx, r.To); err != nil {
				return err
			}
		} else {
			needCheck = true
			p.Previous = &previous
		}
	}
	if needCheck {
		if err := c.save(b, p); err != nil {
			return err
		}
	}
	if !previous.Empty() {
		return review.Clear(ctx, tx, review.Ref(ref))
	}
	return nil
}
