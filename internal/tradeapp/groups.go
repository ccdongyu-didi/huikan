package tradeapp

import (
	"context"
	"database/sql"
	"reflect"
	"slices"

	"huikan/internal/review"
)

type Expected struct {
	ID      string `json:"id"`
	Version int64  `json:"reviewVersion"`
}
type Edit struct {
	Scope
	Expected
	review.GroupPatch
}
type Destination struct {
	ID      string   `json:"id,omitempty"`
	Members []string `json:"members"`
}
type Resolution struct {
	Action     string   `json:"action"`
	Members    []string `json:"members"`
	PendingIDs []string `json:"pendingIds"`
}
type Adjustment struct {
	Scope
	Source     []Expected    `json:"sourceGroups"`
	Groups     []Destination `json:"groups"`
	Keep       []string      `json:"keepSingle"`
	Restore    []string      `json:"restoreSuggestions"`
	Resolve    []string      `json:"resolvePending"`
	Suggestion string        `json:"suggestionId,omitempty"`
	Conflict   *Resolution   `json:"conflictResolution,omitempty"`
}
type Receipt struct {
	Scope
	Groups   []Expected `json:"groups"`
	Resolved []string   `json:"resolvedPending"`
}

func (s Service) Edit(ctx context.Context, req Edit) (*review.Group, error) {
	if req.ID == "" || req.Expected.Version < 1 || req.Scope.Version == "" {
		return nil, Invalid("缺少复盘组或版本")
	}
	var result *review.Group
	err := s.write(ctx, func(tx *sql.Tx, key string) error {
		d, err := s.snapshot(ctx, tx, key, req.Scope, WithDates)
		if err != nil {
			return err
		}
		if d.Version != req.Scope.Version {
			return review.ErrStale
		}
		g := d.book.Groups[req.ID]
		if g == nil || !d.accepts(g.Account) {
			return ErrUnavailable
		}
		if g.Status != review.Active || g.Version != req.Expected.Version {
			return review.ErrStale
		}
		updated := *g
		if err := req.GroupPatch.Apply(&updated); err != nil {
			return Invalid(err.Error())
		}
		if g.Automatic && (req.Note != nil || req.Rating != nil || req.Tags != nil) {
			change, err := req.Patch.Normalize()
			if err != nil {
				return Invalid(err.Error())
			}
			if err = change.Apply(ctx, tx, review.Ref(g.Members[0])); err != nil {
				return err
			}
		}
		if !reflect.DeepEqual(*g, updated) {
			if err := review.SaveGroup(ctx, tx, &updated); err != nil {
				return err
			}
		}
		result = &updated
		return nil
	})
	return result, err
}

func (s Service) Adjust(ctx context.Context, req Adjustment) (Receipt, error) {
	var res Receipt
	if req.Version == "" || req.Source == nil {
		return res, Invalid("缺少原组集合或归属版本")
	}
	if req.Conflict != nil && (req.Suggestion != "" || req.Groups != nil || req.Keep != nil || req.Restore != nil || req.Resolve != nil) {
		return res, Invalid("核对冲突不能夹带其他调整")
	}
	if req.Conflict == nil && (req.Groups == nil || req.Keep == nil || req.Restore == nil || req.Resolve == nil) {
		return res, Invalid("请完整提交成员去向")
	}
	err := s.write(ctx, func(tx *sql.Tx, key string) error {
		mode := WithDates
		if req.Suggestion != "" {
			mode = WithCycles
		}
		d, err := s.snapshot(ctx, tx, key, req.Scope, mode)
		if err != nil {
			return err
		}
		if req.Version != d.Version {
			return review.ErrStale
		}
		source := map[string]*review.Group{}
		for _, e := range req.Source {
			if e.ID == "" || e.Version < 1 || source[e.ID] != nil {
				return Invalid("原组编号或版本无效")
			}
			g := d.book.Groups[e.ID]
			if g == nil || !d.accepts(g.Account) {
				return ErrUnavailable
			}
			if g.Version != e.Version || g.Status == review.Dissolved || (g.Status == review.Suspended) != (req.Conflict != nil) {
				return review.ErrStale
			}
			source[e.ID] = g
		}
		affected := map[string]bool{}
		for id := range source {
			affected[id] = true
		}
		if req.Conflict != nil {
			if len(source) != 1 {
				return Invalid("一次只能核对一个原组")
			}
			if err = d.resolveConflict(ctx, tx, source[req.Source[0].ID], *req.Conflict); err != nil {
				return err
			}
			err = review.Bump(ctx, tx, "day:"+d.Date)
			res.Resolved = req.Conflict.PendingIDs
		} else {
			err = d.adjust(ctx, tx, req, source, affected)
			res.Resolved = req.Resolve
		}
		if err != nil {
			return err
		}
		// A day snapshot also holds evidence from other accounts and dates.
		// Only a released exit from this adjustment may regain an auto group.
		released := map[string]*Item{}
		for _, g := range source {
			for _, ref := range g.Members {
				released[ref] = d.byRef[ref]
			}
		}
		for _, refs := range [][]string{req.Keep, req.Restore} {
			for _, ref := range refs {
				released[ref] = d.byRef[ref]
			}
		}
		if err = bindAutomatic(ctx, tx, key, released, nil); err != nil {
			return err
		}
		latest, err := s.snapshot(ctx, tx, key, req.Scope, WithDates)
		if err != nil {
			return err
		}
		for ref := range released {
			if m, ok := latest.book.Members[ref]; ok && m.GroupID != "" {
				affected[m.GroupID] = true
			}
		}
		res.Scope = latest.Scope
		res.Groups = []Expected{}
		for _, id := range keys(affected) {
			g := latest.book.Groups[id]
			if g == nil && source[id] != nil && source[id].Automatic {
				continue
			}
			if g == nil {
				return review.ErrStale
			}
			res.Groups = append(res.Groups, Expected{id, g.Version})
		}
		return nil
	})
	return res, err
}

func (d *snapshot) adjust(ctx context.Context, tx *sql.Tx, r Adjustment, source map[string]*review.Group, affected map[string]bool) error {
	if len(r.Groups)+len(r.Keep)+len(r.Restore)+len(r.Resolve) == 0 {
		return Invalid("请选择要调整的平仓")
	}
	if r.Suggestion != "" {
		for _, g := range source {
			if !g.Automatic {
				return Invalid("接受建议时不能调整人工组")
			}
		}
		if len(r.Groups) != 1 || r.Groups[0].ID != "" || len(r.Keep)+len(r.Restore)+len(r.Resolve) != 0 {
			return Invalid("接受建议时不能夹带其他调整")
		}
		if !slices.ContainsFunc(d.Suggestions, func(s Suggestion) bool { return s.ID == r.Suggestion && sameSet(s.Members, r.Groups[0].Members) }) {
			return review.ErrStale
		}
	}
	resolved := map[string]bool{}
	for _, id := range r.Resolve {
		p := d.book.Pending[id]
		if p == nil || !d.accepts(p.Account) && (d.byRef[p.Ref] == nil || !d.accepts(d.byRef[p.Ref].Account)) {
			return ErrUnavailable
		}
		if resolved[id] {
			return Invalid("重复的待核对项")
		}
		if !p.Open() || p.Ref != "" && p.Date != d.Date || p.Kind == "conflict" && (p.Phase != "detached" || !recovered(p, d.byRef[p.Ref])) {
			return review.ErrStale
		}
		resolved[id] = true
	}
	// Only delete prior relationships after every destination has been checked.
	seen, retained := map[string]bool{}, map[string]bool{}
	changed := len(r.Restore) > 0 || len(r.Resolve) > 0
	check := func(ref string) (*Item, error) {
		if seen[ref] {
			return nil, Invalid("同一平仓不能重复选择")
		}
		i := d.byRef[ref]
		if i == nil || !d.accepts(i.Account) {
			return nil, ErrUnavailable
		}
		if i.Date != d.Date || !i.eligible() {
			return nil, Invalid("平仓日期或账户归属不一致")
		}
		if i.GroupID != "" && source[i.GroupID] == nil {
			return nil, review.ErrStale
		}
		for _, p := range d.book.Pending {
			if p.Open() && p.Ref == ref && !resolved[p.ID] {
				return nil, Invalid("请同时核对这笔交易的原决定")
			}
		}
		seen[ref] = true
		return i, nil
	}
	for _, dest := range r.Groups {
		if len(dest.Members) < 2 {
			return Invalid("每组至少两笔整笔平仓")
		}
		g := source[dest.ID]
		if dest.ID != "" && (g == nil || g.Automatic || retained[dest.ID]) {
			return Invalid("保留的组必须来自完整原组")
		}
		var account string
		keepsOriginal := false
		for n, ref := range dest.Members {
			i, err := check(ref)
			if err != nil {
				return err
			}
			if n == 0 {
				account = i.Account
			}
			if i.Account != account {
				return Invalid("不同账户或手工范围不能混组")
			}
			if g != nil && i.GroupID == g.ID {
				keepsOriginal = true
			}
		}
		if g == nil || !sameSet(g.Members, dest.Members) {
			changed = true
		}
		if g != nil {
			if g.Account != account || !keepsOriginal {
				return Invalid("沿用原组评须保留原范围和至少一名原成员")
			}
			retained[g.ID] = true
		}
	}
	for _, ref := range r.Keep {
		i, err := check(ref)
		if err != nil {
			return err
		}
		if !i.Kept {
			changed = true
		}
	}
	for _, ref := range r.Restore {
		i, err := check(ref)
		if err != nil {
			return err
		}
		if !i.Kept {
			return Invalid("只能为已保持单笔的平仓恢复建议")
		}
	}
	for _, g := range source {
		for _, ref := range g.Members {
			if !seen[ref] {
				return Invalid("原组成员去向不完整")
			}
		}
	}
	// Reordering the same members or reaffirming an existing single must
	// not invalidate someone else's preview. All versions were checked above.
	if !changed {
		return nil
	}
	for _, ref := range keys(seen) {
		if _, exists := d.book.Members[ref]; exists {
			if err := review.RemoveMember(ctx, tx, ref); err != nil {
				return err
			}
		}
	}
	for _, g := range source {
		if !retained[g.ID] {
			if err := review.SetStatus(ctx, tx, g, review.Dissolved); err != nil {
				return err
			}
		}
	}
	for _, dest := range r.Groups {
		id := dest.ID
		account := d.byRef[dest.Members[0]].Account
		if id == "" {
			var err error
			id, err = review.CreateGroup(ctx, tx, d.Date, account)
			if err != nil {
				return err
			}
			affected[id] = true
		}
		for _, ref := range dest.Members {
			if err := review.InsertMember(ctx, tx, ref, review.Member{Date: d.Date, Account: account, GroupID: id}); err != nil {
				return err
			}
		}
	}
	for _, ref := range r.Keep {
		if err := review.InsertMember(ctx, tx, ref, review.Member{Date: d.Date, Account: d.byRef[ref].Account}); err != nil {
			return err
		}
	}
	for id := range resolved {
		p := d.book.Pending[id]
		p.Phase = "resolved"
		if err := review.SavePending(ctx, tx, p); err != nil {
			return err
		}
		if d.Date != p.OriginalDate {
			if err := review.Bump(ctx, tx, "day:"+p.OriginalDate); err != nil {
				return err
			}
		}
	}
	return review.Bump(ctx, tx, "day:"+d.Date)
}

func (d *snapshot) resolveConflict(ctx context.Context, tx *sql.Tx, g *review.Group, r Resolution) error {
	if !sameSet(g.Members, r.Members) {
		return review.ErrStale
	}
	if len(r.PendingIDs) == 0 || (r.Action != "detach" && r.Action != "confirm") {
		return Invalid("请选择移出或核对保留")
	}
	issues := map[string]*review.Pending{}
	for id, p := range d.book.Pending {
		if p.Kind == "conflict" && p.GroupID == g.ID && p.Phase == "pending" && slices.Contains(g.Members, p.Ref) {
			issues[id] = p
		}
	}
	if r.Action == "confirm" && len(r.PendingIDs) != len(issues) {
		return Invalid("请逐一核对全部冲突成员")
	}
	left := len(g.Members)
	removed := map[string]bool{}
	for _, id := range r.PendingIDs {
		p := issues[id]
		if p == nil {
			return review.ErrStale
		}
		if r.Action == "confirm" {
			if !recovered(p, d.byRef[p.Ref]) {
				return review.ErrStale
			}
			p.Phase = "resolved"
		} else {
			p.Phase = "detached"
			removed[p.Ref] = true
			left--
			if err := review.KeepSingle(ctx, tx, p.Ref); err != nil {
				return err
			}
		}
		if err := review.SavePending(ctx, tx, p); err != nil {
			return err
		}
		delete(issues, id)
	}
	if left < 2 {
		for _, ref := range g.Members {
			if !removed[ref] {
				if err := review.KeepSingle(ctx, tx, ref); err != nil {
					return err
				}
			}
		}
		for _, p := range issues {
			p.Phase = "detached"
			if err := review.SavePending(ctx, tx, p); err != nil {
				return err
			}
		}
		return review.SetStatus(ctx, tx, g, review.Dissolved)
	}
	if len(issues) == 0 {
		return review.SetStatus(ctx, tx, g, review.Active)
	}
	return nil
}
