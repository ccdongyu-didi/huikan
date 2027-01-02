package tradeapp

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"strings"
	"time"

	"huikan/internal/ledger"
	"huikan/internal/review"
)

type Invalid string

func (e Invalid) Error() string { return string(e) }

var ErrUnavailable = errors.New("所选范围内没有该交易或复盘组")

type Scope struct {
	Date    string `json:"date"`
	Account string `json:"account,omitempty"`
	Version string `json:"membershipVersion"`
}

func (s Scope) accepts(account string) bool { return s.Account == "" || s.Account == account }

type Summary struct {
	*review.Group
	ledger.ReviewTotals
}
type Suggestion struct {
	ID      string   `json:"suggestionId"`
	Members []string `json:"members"`
	Reason  string   `json:"reason"`
	Status  string   `json:"status"`
	Through string   `json:"asOf"`
}
type Notice struct {
	*review.Pending
	Actions []string `json:"actions"`
}
type Day struct {
	TransactionCount int `json:"transactionCount"`
	Scope
	Items       []*Item         `json:"items"`
	Groups      []Summary       `json:"groups"`
	Suspended   []*review.Group `json:"suspended"`
	History     []*review.Group `json:"history"`
	Singles     []string        `json:"singles"`
	Pending     []Notice        `json:"pending"`
	Suggestions []Suggestion    `json:"suggestions"`
}
type snapshot struct {
	Day
	book  *review.Book
	byRef map[string]*Item
}

func (s Service) Day(ctx context.Context, scope Scope) (Day, error) {
	tx, err := s.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return Day{}, err
	}
	defer tx.Rollback()
	if err = review.Ready(ctx, tx); err != nil {
		return Day{}, err
	}
	key, err := review.WorkspaceKey(ctx, tx)
	if err != nil {
		return Day{}, err
	}
	snap, err := s.snapshot(ctx, tx, key, scope, WithCycles)
	if err != nil {
		return Day{}, err
	}
	return snap.Day, tx.Commit()
}

func (s Service) snapshot(ctx context.Context, tx *sql.Tx, key string, scope Scope, mode ReadMode) (*snapshot, error) {
	if _, err := time.Parse(time.DateOnly, scope.Date); err != nil || len(scope.Account) > 764 || strings.TrimSpace(scope.Account) != scope.Account {
		return nil, Invalid("请选择有效的美东平仓日和账户")
	}
	b, err := review.ReadBook(ctx, tx, scope.Date)
	if err != nil {
		return nil, err
	}
	refs := keys(b.Members)
	for _, p := range b.Pending {
		if p.Open() && p.Date == scope.Date && p.Ref != "" {
			refs = append(refs, p.Ref)
		}
	}
	items, err := s.Read(ctx, tx, scope.Date, refs, nil, mode)
	if err != nil {
		return nil, err
	}
	rev, err := review.Revision(ctx, tx, "day:"+scope.Date)
	if err != nil {
		return nil, err
	}
	snap := &snapshot{Day: Day{Scope: scope, Items: []*Item{}, Groups: []Summary{}, Singles: []string{}, Suspended: []*review.Group{}, History: []*review.Group{}, Pending: []Notice{}, Suggestions: []Suggestion{}}, book: b, byRef: items}
	scope.Version = ""
	// Hash deterministic facts only. A changed note or group rating does not
	// invalidate an unrelated membership edit. Rows and group states do.
	h := sha256.New()
	enc := json.NewEncoder(h)
	if err := enc.Encode([]any{key, scope, rev, b.Members}); err != nil {
		return nil, err
	}
	for _, id := range keys(b.Groups) {
		g := b.Groups[id]
		if err = enc.Encode([]any{g.ID, g.Date, g.Account, g.Status, g.Automatic, g.Kept}); err != nil {
			return nil, err
		}
		if !scope.accepts(g.Account) {
			continue
		}
		switch g.Status {
		case review.Dissolved:
			snap.History = append(snap.History, g)
		case review.Suspended:
			snap.Suspended = append(snap.Suspended, g)
		case review.Active:
			var list []*ledger.ReviewClosing
			for _, ref := range g.Members {
				item := items[ref]
				if item == nil || !item.eligible() || item.Account != g.Account || item.Date != g.Date {
					return nil, review.ErrStale
				}
				for _, lot := range item.Lots {
					g.LotIDs = append(g.LotIDs, lot.ID)
				}
				list = append(list, item.ReviewClosing)
			}
			if !g.ValidSize() || len(g.LotIDs) < 2 {
				return nil, review.ErrStale
			}
			snap.Groups = append(snap.Groups, Summary{g, ledger.TransactionMetrics(list).ReviewTotals})
		}
	}
	waiting := map[string]bool{}
	for _, id := range keys(b.Pending) {
		p := b.Pending[id]
		if err = enc.Encode([]string{p.ID, p.Ref, p.GroupID, p.Phase, p.ArchiveDate, p.Date, p.OriginalDate}); err != nil {
			return nil, err
		}
		if p.Open() && p.Ref != "" {
			waiting[p.Ref] = true
		}
		item := items[p.Ref]
		if !scope.accepts(p.Account) && (item == nil || !scope.accepts(item.Account)) {
			continue
		}
		a := []string{}
		if p.Open() {
			if p.Kind == "conflict" && p.Phase == "pending" {
				a = append(a, "detach")
				if recovered(p, item) {
					a = append(a, "confirm")
				}
			} else if p.Kind != "conflict" || recovered(p, item) {
				a = append(a, "resolve")
			}
		}
		snap.Pending = append(snap.Pending, Notice{p, a})
	}
	for _, ref := range keys(items) {
		i := items[ref]
		if err = enc.Encode([]any{ref, i.Account, i.Conflict, i.Source, i.ArchiveDate, i.Evidence, i.Versions}); err != nil {
			return nil, err
		}
		for _, lot := range i.Lots {
			note := lot.Note
			lot.Note = ""
			if err = enc.Encode(lot); err != nil {
				return nil, err
			}
			i.Rows = append(i.Rows, Target{
				ID: lot.ID, ClosingKey: ref, Token: review.Target(key, lot.ID, ref, i.Versions[lot.ID]),
				OpenDate: lot.OpenDate, OpenedAt: lot.OpenedAt, Quantity: lot.Quantity, Note: note,
			})
		}
		if i.Date != scope.Date && !i.Conflict || !scope.accepts(i.Account) {
			continue
		}
		m, ok := b.Members[ref]
		i.GroupID, i.Kept = m.GroupID, ok && m.GroupID == ""
		if g := b.Groups[m.GroupID]; g != nil && g.Automatic {
			i.Kept = g.Kept
		}
		i.Blocked = !i.eligible() || i.Date != scope.Date
		if waiting[ref] {
			i.Reason = "待核对原复盘决定"
		}
		snap.Items = append(snap.Items, i)
	}
	snap.Version = hex.EncodeToString(h.Sum(nil))
	sort.SliceStable(snap.Items, func(a, b int) bool { return itemLess(snap.Items[a], snap.Items[b]) })
	cycles := map[string][]string{}
	for _, i := range snap.Items {
		if i.GroupID == "" {
			snap.Singles = append(snap.Singles, i.Ref)
		} else if g := b.Groups[i.GroupID]; g == nil || !g.Automatic {
			continue
		}
		if i.Source == "broker_verified" && i.Cycle != "" && !i.Kept && !i.Blocked && !waiting[i.Ref] {
			cycles[i.Cycle] = append(cycles[i.Cycle], i.Ref)
		}
	}
	for _, cycle := range keys(cycles) {
		members := cycles[cycle]
		if len(members) < 2 {
			continue
		}
		item := items[members[0]]
		data, err := json.Marshal([]any{snap.Version, cycle, item.Proof, item.Status, item.Through, members})
		if err != nil {
			return nil, err
		}
		id := sha256.Sum256(data)
		snap.Suggestions = append(snap.Suggestions, Suggestion{hex.EncodeToString(id[:]), members, "同一持仓周期内分批退出", item.Status, item.Through})
	}
	snap.TransactionCount = len(snap.Groups) + len(snap.Singles)
	return snap, nil
}

func itemLess(a, b *Item) bool {
	if a.Time == "" || b.Time == "" {
		return a.Time != "" && b.Time == ""
	}
	return a.Time < b.Time
}
func recovered(p *review.Pending, i *Item) bool {
	return i != nil && i.Account == p.Account && i.Date == p.Date && i.Source == "broker_verified" && !i.Conflict
}
func sameSet(a, b []string) bool {
	x, y := slices.Clone(a), slices.Clone(b)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(x, y)
}
