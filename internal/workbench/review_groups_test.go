package workbench

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"huikan/internal/ingestion"
	"huikan/internal/positions"
	"huikan/internal/review"
	"huikan/internal/tradeapp"
)

const reviewDay = "2026-03-04"

func groupCall(t *testing.T, s *service, method string, body any, status int) []byte {
	t.Helper()
	path := groupsPath
	var data string
	if method == "GET" {
		path += "?" + body.(string)
	} else {
		data = reviewJSON(t, body)
	}
	req := httptest.NewRequest(method, path, strings.NewReader(data))
	u := identity{ID: 1, Admin: true, Available: true}
	req = req.WithContext(context.WithValue(req.Context(), workspaceIdentity{}, u))
	req.Header.Set("X-Workspace", u.Scope())
	req.Header.Set("Origin", "http://example.com")
	w := httptest.NewRecorder()
	s.handleAPI(w, req)
	if w.Code != status || w.Header().Get("X-Workspace-Changed") != "" {
		t.Fatalf("%s: got %d want %d: %s | %s", method, w.Code, status, w.Body, data)
	}
	if strings.Contains(w.Body.String(), "archive-secret") || strings.Contains(w.Body.String(), "CommissionCurrency") {
		t.Fatal("leaked evidence")
	}
	return w.Body.Bytes()
}

func getReviewDay(t *testing.T, s *service, date string) tradeapp.Day {
	t.Helper()
	var d tradeapp.Day
	if err := json.Unmarshal(groupCall(t, s, "GET", "date="+date, 200), &d); err != nil {
		t.Fatal(err)
	}
	if d.Date != date || d.Version == "" {
		t.Fatalf("missing day state: %+v", d)
	}
	for _, i := range d.Items {
		for _, lot := range i.Rows {
			if lot.ClosingKey != i.Ref || lot.Token == "" {
				t.Fatal("lot missing target or closing identity", i.Ref, lot.ID)
			}
		}
	}
	return d
}
func adjustment(d tradeapp.Day, members ...[]string) tradeapp.Adjustment {
	cmd := tradeapp.Adjustment{Scope: d.Scope, Source: []tradeapp.Expected{}, Groups: []tradeapp.Destination{}, Keep: []string{}, Restore: []string{}, Resolve: []string{}}
	for _, refs := range members {
		cmd.Groups = append(cmd.Groups, tradeapp.Destination{Members: refs})
	}
	return cmd
}
func expected(g *review.Group) tradeapp.Expected {
	return tradeapp.Expected{ID: g.ID, Version: g.Version}
}
func acceptReview(t *testing.T, s *service, d tradeapp.Day) tradeapp.Day {
	t.Helper()
	if len(d.Suggestions) != 1 {
		for _, i := range d.Items {
			t.Logf("item %s %s %s %s", i.Ref, i.Source, i.Reason, i.Status)
		}
		t.Fatalf("expected one suggestion: %+v", d)
	}
	r := adjustment(d, d.Suggestions[0].Members)
	r.Suggestion = d.Suggestions[0].ID
	groupCall(t, s, "PUT", r, 200)
	return getReviewDay(t, s, d.Date)
}

func seedReviewCycle(t *testing.T, s *service) []ingestion.Fill {
	t.Helper()
	fills := []ingestion.Fill{
		reviewFill(t, "start", "20260303", "20260303;100000", "BUY", "O", "5"),
		reviewFill(t, "a", "20260304", "20260304;100000", "SELL", "C", "2"),
		reviewFill(t, "b", "20260304", "20260304;110000", "SELL", "C", "2"),
		reviewFill(t, "c", "20260304", "20260304;120000", "SELL", "C", "1"),
		reviewFill(t, "again", "20260304", "20260304;140000", "BUY", "O", "2"),
		reviewFill(t, "d", "20260304", "20260304;150000", "SELL", "C", "2"),
	}
	for n, price := range []string{"2", "2.9", "2.6", "2.6", "3.1", "1"} {
		fills[n].Source.Price = price
	}
	importReviewFills(t, s, 200, false, fills...)
	if err := saveReviewArchive(s, "archive-secret", fills...); err != nil {
		t.Fatal(err)
	}
	if err := s.ingest().SavePositionReport(context.Background(), []positions.Snapshot{{Account: "A", Date: reviewDay, Positions: map[string]positions.Position{}}}, nil); err != nil {
		t.Fatal(err)
	}
	return fills
}

func TestReviewGroupFlow(t *testing.T) { checkReviewGroupFlow(t, reviewFixture(t)) }
func TestMySQLReviewGroupFlow(t *testing.T) {
	db, err := disposableMySQL(t).Workspace("groups")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = initializeReview(db); err != nil {
		t.Fatal(err)
	}
	checkReviewGroupFlow(t, &service{db: db})
}

// The workspace view must see all lots and only confirmed, current groups.
func checkReviewSnapshot(t *testing.T, s *service, day tradeapp.Day) {
	t.Helper()
	rows, groups, err := s.groupedTradeSnapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 4 || len(groups) != len(day.Groups) {
		t.Fatalf("snapshot: %d rows, %d groups, expected %d groups", len(rows), len(groups), len(day.Groups))
	}
	for i, g := range groups {
		want := day.Groups[i].Group
		if g.ID != want.ID || g.Date != want.Date || g.Version != want.Version || g.Name != want.Name ||
			g.Status != review.Active || g.Rating != want.Rating || g.Note != want.Note ||
			!slices.Equal(g.Tags, want.Tags) || !slices.Equal(g.Members, want.Members) {
			t.Fatalf("group snapshot mismatch: %+v / %+v", g, want)
		}
	}
}

func checkReviewGroupFlow(t *testing.T, s *service) {
	t.Helper()
	empty := getReviewDay(t, s, reviewDay)
	if len(empty.Items) != 0 || len(empty.Groups) != 0 {
		t.Fatal(empty)
	}
	fills := seedReviewCycle(t, s)
	d := getReviewDay(t, s, reviewDay)
	if len(d.Items) != 4 || len(d.Singles) != 4 || len(d.Groups) != 0 || len(d.Suggestions) != 1 || len(d.Suggestions[0].Members) != 3 {
		for _, i := range d.Items {
			t.Log(i.Ref, i.Source, i.Reason, i.Status)
		}
		t.Fatal("unexpected suggestions", d)
	}
	checkReviewSnapshot(t, s, d)
	original := d
	if err := saveReviewArchive(s, "archive-secret", fills...); err != nil {
		t.Fatal(err)
	}
	again := getReviewDay(t, s, reviewDay)
	if d.Version != again.Version || d.Suggestions[0].ID != again.Suggestions[0].ID {
		t.Fatal("identical archive invalidated preview")
	}
	cmd := adjustment(d, d.Suggestions[0].Members)
	cmd.Suggestion = d.Suggestions[0].ID
	cmd.Keep = []string{d.Items[3].Ref}
	groupCall(t, s, "PUT", cmd, 400)
	cmd.Keep = []string{}
	changed := slices.Clone(fills)
	changed[2].Source.TradeDate = ""
	if err := saveReviewArchive(s, "archive-secret", changed...); err != nil {
		t.Fatal(err)
	}
	groupCall(t, s, "PUT", cmd, 409)
	if got := getReviewDay(t, s, reviewDay); got.Items[1].Source != "report_fallback" || len(got.Suggestions) != 1 || len(got.Suggestions[0].Members) != 2 {
		t.Fatal(got)
	}
	if err := saveReviewArchive(s, "archive-secret", fills...); err != nil {
		t.Fatal(err)
	}
	d = acceptReview(t, s, getReviewDay(t, s, reviewDay))
	groupCall(t, s, "PUT", cmd, 409)
	if len(d.Groups) != 1 || len(d.Singles) != 1 || len(d.Suggestions) > 0 || len(d.Groups[0].Members) != 3 || *d.Groups[0].Net != 360 || *d.Items[3].NetPnL != -420 {
		t.Fatalf("unexpected amounts %+v %+v", d.Groups, d.Items)
	}
	g := d.Groups[0].Group
	rating, note, name := "A", "分三次减仓", "早盘"
	patch := tradeapp.Edit{Scope: d.Scope, Expected: expected(g), GroupPatch: review.GroupPatch{Name: &name, Patch: review.Patch{Note: &note, Rating: &rating, Tags: []review.Tag{{Kind: "repeat", Name: "计划内"}, {Kind: "repeat", Name: " 计划内 "}}}}}
	groupCall(t, s, "PATCH", patch, 200)
	groupCall(t, s, "PATCH", patch, 409)
	after := getReviewDay(t, s, reviewDay)
	if after.Version != d.Version || after.Groups[0].Version != 2 || len(after.Groups[0].Tags) != 1 || after.Groups[0].Note != note {
		t.Fatal(after)
	}
	checkReviewSnapshot(t, s, after)
	refs := original.Suggestions[0].Members
	split := adjustment(after, refs[:2])
	split.Groups[0].ID = g.ID
	split.Keep = []string{refs[2]}
	split.Source = []tradeapp.Expected{expected(g)}
	groupCall(t, s, "PUT", split, 409)
	split.Source[0] = expected(after.Groups[0].Group)
	groupCall(t, s, "PUT", split, 200)
	groupCall(t, s, "PATCH", patch, 409)
	d = getReviewDay(t, s, reviewDay)
	if len(d.Singles) != 2 || !d.Items[2].Kept || d.Groups[0].Note != note {
		t.Fatal(d)
	}
	checkReviewSnapshot(t, s, d)
	dissolve := adjustment(d)
	dissolve.Source = []tradeapp.Expected{expected(d.Groups[0].Group)}
	dissolve.Keep = refs[:2]
	groupCall(t, s, "PUT", dissolve, 200)
	d = getReviewDay(t, s, reviewDay)
	if len(d.History) != 1 || d.History[0].Note != note || len(d.Groups) != 0 || len(d.Suggestions) != 0 {
		t.Fatal(d)
	}
	checkReviewSnapshot(t, s, d)
	restore := adjustment(d)
	restore.Restore = refs
	groupCall(t, s, "PUT", restore, 200)
	if len(getReviewDay(t, s, reviewDay).Suggestions) != 1 {
		t.Fatal("could not restore suggestion")
	}
	checkRowCount(t, s.db, "trade_ratings", 0)
	checkRowCount(t, s.db, "trade_tags", 0)
	checkRowCount(t, s.db, "closing_notes", 0)
}

func changeGroupNote(t *testing.T, s *service, d tradeapp.Day, g *review.Group, note string, status int) {
	t.Helper()
	groupCall(t, s, "PATCH", tradeapp.Edit{Scope: d.Scope, Expected: expected(g), GroupPatch: review.GroupPatch{Patch: review.Patch{Note: &note}}}, status)
}

func conflictReview(t *testing.T, s *service, n int) ([]ingestion.Fill, tradeapp.Day) {
	t.Helper()
	fills := seedReviewCycle(t, s)
	d := acceptReview(t, s, getReviewDay(t, s, reviewDay))
	changeGroupNote(t, s, d, d.Groups[0].Group, "保留这段组评", 200)
	bad := slices.Clone(fills)
	for j := 1; j <= n; j++ {
		bad[j].Source.TradeDate = "20260303"
		bad[j].Item.Date = "2026-03-03"
	}
	for i := 0; i < 2; i++ {
		if err := saveReviewArchive(s, "archive-secret", bad...); err != nil {
			t.Fatal(err)
		}
		d = getReviewDay(t, s, reviewDay)
		if len(d.Suspended) != 1 || len(d.Singles) != 1 || len(d.Groups) != 0 || len(d.Pending) != n || len(d.Items) != 4 || d.Suspended[0].Note != "保留这段组评" {
			t.Fatal("wrong conflict state", reviewJSON(t, d))
		}
		checkReviewSnapshot(t, s, d)
		for _, p := range d.Pending {
			if p.ArchiveDate != "2026-03-03" || p.Date != reviewDay || p.Phase != "pending" || !slices.Equal(p.Actions, []string{"detach"}) {
				t.Fatal(p)
			}
		}
	}
	return fills, d
}
func resolveReview(d tradeapp.Day, action string) tradeapp.Adjustment {
	g := d.Suspended[0]
	r := tradeapp.Adjustment{Scope: d.Scope, Source: []tradeapp.Expected{expected(g)}, Conflict: &tradeapp.Resolution{Members: g.Members, Action: action}}
	for _, p := range d.Pending {
		if p.Phase == "pending" && p.Kind == "conflict" {
			r.Conflict.PendingIDs = append(r.Conflict.PendingIDs, p.ID)
		}
	}
	return r
}
func TestReviewGroupConflict(t *testing.T) {
	t.Run("recover before removal", func(t *testing.T) {
		s := reviewFixture(t)
		fills, d := conflictReview(t, s, 1)
		changeGroupNote(t, s, d, d.Suspended[0], "不可写", 409)
		plain := adjustment(d)
		plain.Source = []tradeapp.Expected{expected(d.Suspended[0])}
		plain.Keep = d.Suspended[0].Members
		groupCall(t, s, "PUT", plain, 409)
		groupCall(t, s, "PUT", resolveReview(d, "confirm"), 409)
		r := resolveReview(d, "detach")
		r.Keep = []string{}
		groupCall(t, s, "PUT", r, 400)
		r.Keep = nil
		r.Conflict.Members = r.Conflict.Members[1:]
		groupCall(t, s, "PUT", r, 409)
		r = resolveReview(d, "detach")
		if err := saveReviewArchive(s, "archive-secret", fills...); err != nil {
			t.Fatal(err)
		}
		groupCall(t, s, "PUT", r, 409)
		d = getReviewDay(t, s, reviewDay)
		if len(d.Suspended) != 1 || !slices.Contains(d.Pending[0].Actions, "confirm") {
			t.Fatal(d)
		}
		r = resolveReview(d, "confirm")
		groupCall(t, s, "PUT", r, 200)
		groupCall(t, s, "PUT", r, 409)
		d = getReviewDay(t, s, reviewDay)
		if len(d.Groups) != 1 || len(d.Groups[0].Members) != 3 || d.Groups[0].Note != "保留这段组评" || d.Pending[0].Open() {
			t.Fatal(d)
		}
	})
	for _, n := range []int{1, 2} {
		t.Run([]string{"", "detach", "partial detach"}[n], func(t *testing.T) {
			s := reviewFixture(t)
			fills, d := conflictReview(t, s, n)
			r := resolveReview(d, "detach")
			r.Conflict.PendingIDs = r.Conflict.PendingIDs[:1]
			for _, sql := range []string{"CREATE TRIGGER refuse_detach BEFORE UPDATE ON review_group_pending BEGIN SELECT RAISE(ABORT,'test'); END", "DROP TRIGGER refuse_detach"} {
				if _, err := s.db.Exec(sql); err != nil {
					t.Fatal(err)
				}
				if strings.HasPrefix(sql, "CREATE") {
					groupCall(t, s, "PUT", r, 500)
				}
			}
			if got := getReviewDay(t, s, reviewDay); got.Version != d.Version || len(got.Suspended[0].Members) != 3 {
				t.Fatal(got)
			}
			groupCall(t, s, "PUT", r, 200)
			d = getReviewDay(t, s, reviewDay)
			if n == 1 {
				if len(d.Groups) != 1 || len(d.Singles) != 2 || d.Groups[0].Note != "保留这段组评" || !slices.ContainsFunc(d.Items, func(i *tradeapp.Item) bool { return i.Ref == d.Pending[0].Ref && i.Kept && i.Blocked }) {
					t.Fatal(d)
				}
				plain := adjustment(d)
				plain.Resolve = []string{d.Pending[0].ID}
				groupCall(t, s, "PUT", plain, 409)
			} else {
				if len(d.Suspended) != 1 || len(d.Suspended[0].Members) != 2 || len(d.Singles) != 2 {
					t.Fatal(d)
				}
				groupCall(t, s, "PUT", resolveReview(d, "detach"), 200)
				d = getReviewDay(t, s, reviewDay)
				if len(d.History) != 1 || len(d.Singles) != 4 || d.History[0].Note != "保留这段组评" {
					t.Fatal(d)
				}
			}
			if err := saveReviewArchive(s, "archive-secret", fills...); err != nil {
				t.Fatal(err)
			}
			next := getReviewDay(t, s, reviewDay)
			before, after := slices.Clone(d.Singles), slices.Clone(next.Singles)
			slices.Sort(before)
			slices.Sort(after)
			if !slices.Equal(before, after) || len(next.Suggestions) != 0 {
				t.Fatal(next)
			}
			plain := adjustment(next)
			for _, p := range next.Pending {
				if p.Phase != "detached" || !slices.Contains(p.Actions, "resolve") {
					t.Fatal(p)
				}
				plain.Resolve = append(plain.Resolve, p.ID)
			}
			groupCall(t, s, "PUT", plain, 200)
			done := getReviewDay(t, s, reviewDay)
			if !slices.Equal(done.Singles, next.Singles) || done.Pending[0].Open() {
				t.Fatal(done)
			}
		})
	}
}

func TestReviewGroupAccess(t *testing.T) {
	testFlexKey(t)
	a := flexServer(t, flexSample)
	admin := loginFlexAdmin(t, a)
	one := registerFlexClient(t, a, "one").switchSpace(t)
	two := registerFlexClient(t, a, "two").switchSpace(t)
	const path = groupsPath + "?date=" + reviewDay
	read := func(c flexClient) tradeapp.Day {
		t.Helper()
		var d tradeapp.Day
		if err := json.Unmarshal([]byte(c.check(t, 200, "GET", path, "", "")), &d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	for _, c := range []flexClient{admin, one, two} {
		for _, id := range []string{"a", "b"} {
			c.check(t, 201, "POST", "/api/trades", "", reviewJSON(t, reviewTrade(id)))
		}
		c.check(t, 403, "GET", path, "", "", "X-Workspace", "")
		c.check(t, 405, "DELETE", groupsPath, "", "")
		for _, m := range []string{"PUT", "PATCH"} {
			for _, origin := range []string{"", "https://another.test"} {
				c.check(t, 403, m, groupsPath, "", "{}", "Origin", origin)
			}
			for _, name := range []string{"Origin", "X-Workspace"} {
				r := httptest.NewRequest(m, flexOrigin+groupsPath, strings.NewReader("{}"))
				r.Header.Set("Origin", flexOrigin)
				r.Header.Set("X-Workspace", c.scope)
				r.Header.Add(name, r.Header.Get(name))
				r.AddCookie(&http.Cookie{Name: a.cookieName(), Value: c.key})
				w := httptest.NewRecorder()
				a.ServeHTTP(w, r)
				if w.Code != 403 || w.Header().Get("X-Workspace-Changed") != "" {
					t.Fatal(w.Code, w.Body)
				}
			}
		}
	}
	d := read(one)
	body := reviewJSON(t, adjustment(d, d.Singles))
	one.check(t, 200, "PUT", groupsPath, "", body)
	for _, c := range []flexClient{admin, two} {
		w := c.send("PUT", groupsPath, "", body)
		if w.Code != 409 || w.Header().Get("X-Workspace-Changed") != "" {
			t.Fatal(w.Body)
		}
		if d2 := read(c); len(d2.Groups) != 0 || len(d2.Singles) != 2 {
			t.Fatal(d2)
		}
	}
	d = read(one)
	note := "仅属于一号"
	edit := tradeapp.Edit{Scope: d.Scope, Expected: expected(d.Groups[0].Group), GroupPatch: review.GroupPatch{Patch: review.Patch{Note: &note}}}
	one.check(t, 200, "PATCH", groupsPath, "", reviewJSON(t, edit))
	edit.Scope = read(two).Scope
	two.check(t, 404, "PATCH", groupsPath, "", reviewJSON(t, edit))
	if read(one).Groups[0].Note != note {
		t.Fatal("lost review")
	}
	const header = "X-Review-Groups"
	for _, c := range []flexClient{admin, one, two} {
		var book struct {
			Trades []ratedTrade    `json:"trades"`
			Groups []*review.Group `json:"groups"`
		}
		raw := c.check(t, 200, "GET", "/api/trades", "", "")
		if !strings.HasPrefix(raw, "[") || strings.Contains(raw, note) {
			t.Fatal("changed raw trade contract")
		}
		data := c.check(t, 200, "GET", "/api/trades", "", "", header, "1")
		if err := json.Unmarshal([]byte(data), &book); err != nil || len(book.Trades) != 2 || book.Trades[0].TradeTarget == "" || book.Groups == nil {
			t.Fatal("missing snapshot", data, err)
		}
		if c.scope == one.scope {
			if len(book.Groups) != 1 || book.Groups[0].Note != note || !slices.Equal(book.Groups[0].Members, d.Groups[0].Members) {
				t.Fatal("missing group", data)
			}
		} else if len(book.Groups) != 0 || strings.Contains(data, note) {
			t.Fatal("group leaked across workspaces")
		}
		c.check(t, 403, "GET", "/api/trades", "", "", header, "1", "X-Workspace", "")
		c.check(t, 400, "GET", "/api/trades?asset=SPY", "", "", header, "1")
	}
	demo := one.switchSpace(t)
	demo.check(t, 403, "GET", "/api/trades", "", "", header, "1")
	one.check(t, 409, "GET", "/api/trades", "", "", header, "1")
	for _, m := range []string{"GET", "PUT", "PATCH"} {
		demo.check(t, 403, m, groupsPath, "", "{}")
		w := one.send(m, groupsPath, "", body)
		if w.Code != 409 || w.Header().Get("X-Workspace-Changed") != "1" {
			t.Fatal(w.Code, w.Body)
		}
	}
}

func TestReviewAPIExamples(t *testing.T) {
	// Run the published examples via the actual authenticated member route.
	doc, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, found := strings.Cut(string(doc), "### 分组复盘接口\n")
	if !found {
		t.Fatal("missing group API examples")
	}
	section, _, _ = strings.Cut(section, "\n### ")
	blocks := strings.Split(section, "```json\n")
	if len(blocks) != 3 {
		t.Fatal("expected one PUT and one PATCH example")
	}
	example := func(n int) string {
		body, _, _ := strings.Cut(blocks[n], "\n```")
		return body
	}

	testFlexKey(t)
	c := registerFlexClient(t, flexServer(t, flexSample), "one").switchSpace(t)
	for _, id := range []string{"a", "b"} {
		c.check(t, 201, "POST", "/api/trades", "", reviewJSON(t, reviewTrade(id)))
	}
	var d tradeapp.Day
	path := groupsPath + "?date=2026-03-04"
	if err := json.Unmarshal([]byte(c.check(t, 200, "GET", path, "", "")), &d); err != nil || len(d.Singles) != 2 {
		t.Fatal(err, d)
	}
	cmd := strings.ReplaceAll(example(1), "DAY_VERSION", d.Version)
	var receipt tradeapp.Receipt
	if err := json.Unmarshal([]byte(c.check(t, 200, "PUT", groupsPath, "", cmd)), &receipt); err != nil || receipt.Version == "" || receipt.Version == d.Version || len(receipt.Groups) != 1 || receipt.Groups[0].Version != 1 {
		t.Fatal(err, receipt)
	}
	c.check(t, 409, "PUT", groupsPath, "", cmd)
	patch := strings.NewReplacer("NEXT_VERSION", receipt.Version, "GROUP_ID", receipt.Groups[0].ID).Replace(example(2))
	var g review.Group
	if err := json.Unmarshal([]byte(c.check(t, 200, "PATCH", groupsPath, "", patch)), &g); err != nil || g.ID != receipt.Groups[0].ID || g.Version != 2 || g.Note != "按计划减仓" || g.Name != "分批退出" || g.Rating != "B" || len(g.Tags) != 1 || g.Tags[0].Name != "执行计划" {
		t.Fatal(err, g)
	}
	c.check(t, 409, "PATCH", groupsPath, "", patch)
	if err := json.Unmarshal([]byte(c.check(t, 200, "GET", path, "", "")), &d); err != nil || d.Version != receipt.Version || len(d.Groups) != 1 || d.Groups[0].Net == nil || *d.Groups[0].Net != 200 || len(d.Singles) != 0 {
		t.Fatal(err, d)
	}
}
