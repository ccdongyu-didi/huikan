package workbench

import (
	"context"
	"encoding/csv"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"huikan/internal/ingestion"
	"huikan/internal/ledger"
	"huikan/internal/tradeapp"
)

func TestReviewGroupsBrowser(t *testing.T) {
	node := os.Getenv("HUIKAN_AGENT_TEST_NODE")
	if node == "" {
		t.Skip("set HUIKAN_AGENT_TEST_NODE and NODE_PATH for Playwright")
	}
	t.Setenv("HUIKAN_REVIEW_GROUPS", "1")
	t.Setenv("HUIKAN_PMCC", "")
	var s *service
	if os.Getenv("HUIKAN_TEST_MYSQL") == "1" {
		db, err := disposableMySQL(t).Workspace("review_browser")
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if err = initializeReview(db); err != nil {
			t.Fatal(err)
		}
		s = &service{db: db}
	} else {
		s = reviewFixture(t)
	}
	original := seedReviewCycle(t, s)
	d := getReviewDay(t, s, reviewDay)
	lot := d.Items[0].Rows[0]
	tradeWrite(t, s, "PATCH", lot.ID, `{"note":"原单笔记录","rating":"A","tags":[{"kind":"repeat","name":"计划"}]}`, 200, lot.Token)
	for n := 0; n < 14; n++ {
		x := reviewTrade(fmt.Sprintf("older-%02d", n))
		x.Date = "2026-03-02"
		x.Asset = "IWM"
		x.Strike = 400 + float64(n)
		if _, err := ledger.Insert(context.Background(), s.db, x); err != nil {
			t.Fatal(err)
		}
	}
	for n, asset := range []string{"MSFT", "QQQ", "AAPL"} {
		x := reviewTrade(asset)
		x.Date = "2026-03-03"
		x.Asset = asset
		if n == 1 {
			x.Strike = 0
		}
		if n == 2 {
			x.Exit = 1
		}
		if _, err := ledger.Insert(context.Background(), s.db, x); err != nil {
			t.Fatal(err)
		}
	}
	// A correction must leave a readable explanation on the old day.
	moved, left := reviewTrade("move-a"), reviewTrade("move-b")
	moved.Date, left.Date = "2026-02-26", "2026-02-26"
	target := createReviewTrade(t, s, moved)
	createReviewTrade(t, s, left)
	old := getReviewDay(t, s, moved.Date)
	groupCall(t, s, "PUT", adjustment(old, old.Singles), 200)
	old = getReviewDay(t, s, moved.Date)
	changeGroupNote(t, s, old, old.Groups[0].Group, "改日前的记录", 200)
	moved.Date = "2026-02-25"
	tradeWrite(t, s, "PUT", moved.ID, reviewJSON(t, moved), 200, target)

	first := chartBrowserServer(s, groupsPath, "/api/ibkr/drawdown/trades")
	defer first.Close()
	paused := reviewFixture(t)
	fills, _ := conflictReview(t, paused, 1)
	second := chartBrowserServer(paused, groupsPath)
	defer second.Close()
	// Only the synthetic peer can replace evidence, just like a separate
	// scheduled import finishing while the user has the preview open.
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && r.URL.Path == "/reimport" {
			resp := httptest.NewRecorder()
			s.ingest().FinishIBKRImport(resp, r, original, nil, ingestion.ImportResult{}, nil)
			if resp.Code != 200 {
				http.Error(w, resp.Body.String(), resp.Code)
				return
			}
			if err := saveReviewArchive(s, "archive-secret", original...); err != nil {
				http.Error(w, err.Error(), 500)
				return
			}
			w.WriteHeader(204)
			return
		}
		if r.Method != "POST" || (r.URL.Path != "/restore" && r.URL.Path != "/conflict") {
			http.NotFound(w, r)
			return
		}
		in := append(fills[:0:0], fills...)
		if r.URL.Path == "/conflict" {
			in[1].Item.Date = "2026-03-03"
			in[1].Source.TradeDate = "20260303"
		}
		if err := saveReviewArchive(paused, "archive-secret", in...); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		w.WriteHeader(204)
	}))
	defer peer.Close()
	if out, err := exec.Command(node, "review-groups.browser.cjs", first.URL, second.URL, peer.URL).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	end := getReviewDay(t, s, reviewDay)
	if len(end.Items) != 4 || end.Items[0].Rating != "A" || end.Items[0].Note == nil || *end.Items[0].Note != "原单笔记录" {
		t.Fatal(end)
	}
}

func TestReviewGroupRollback(t *testing.T) {
	s := reviewFixture(t)
	d := seedManualDay(t, s, "a", "b")
	groupCall(t, s, "PUT", adjustment(d, d.Singles), 200)
	d = getReviewDay(t, s, reviewDay)
	changeGroupNote(t, s, d, d.Groups[0].Group, "仍要保留", 200)
	t.Setenv("HUIKAN_REVIEW_GROUPS", "0")
	groupCall(t, s, "GET", "date="+reviewDay, 404)
	groupCall(t, s, "PUT", tradeapp.Adjustment{}, 404)
	lot := d.Items[0].Rows[0]
	tradeWrite(t, s, "DELETE", lot.ID, "", 204, lot.Token)
	t.Setenv("HUIKAN_REVIEW_GROUPS", "1")
	after := getReviewDay(t, s, reviewDay)
	if len(after.History) != 1 || after.History[0].Note != "仍要保留" || len(after.Groups) != 0 {
		t.Fatal(after)
	}
}

func TestReviewIdentityBrowser(t *testing.T) {
	node := os.Getenv("HUIKAN_AGENT_TEST_NODE")
	if node == "" {
		t.Skip("set HUIKAN_AGENT_TEST_NODE and NODE_PATH for Playwright")
	}
	t.Setenv("HUIKAN_REVIEW_GROUPS", "1")
	s := reviewFixture(t)
	f := reviewFill(t, "hand", "20260304", "20260304;100000", "SELL", "C", "1")
	f.Source.Realized = "0"
	id := "ibkr-realized-" + ledger.CloseKey("A", f.ID)
	x := reviewTrade(id)
	x.Note = "原行隔离笔记"
	target := createReviewTrade(t, s, x)
	tradeWrite(t, s, "PATCH", id, `{"rating":"A","tags":[{"kind":"repeat","name":"原行标签"}]}`, 200, target)
	open := reviewFill(t, "entry", "20260304", "20260304;093000", "BUY", "O", "1")
	actual := chartBrowserServer(s, groupsPath)
	defer actual.Close()
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			http.NotFound(w, r)
			return
		}
		switch r.URL.Path {
		case "/convert":
			result := syncReview(r.Context(), s, []ingestion.Fill{f})
			w.WriteHeader(result.Code)
		case "/upgrade":
			result := syncReview(r.Context(), s, []ingestion.Fill{open, f})
			w.WriteHeader(result.Code)
		default:
			http.NotFound(w, r)
		}
	}))
	defer peer.Close()
	if out, err := exec.Command(node, "review-identity.browser.cjs", actual.URL, peer.URL, id, target).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
}

func TestTradeProjectionBrowser(t *testing.T) {
	node := os.Getenv("HUIKAN_AGENT_TEST_NODE")
	if node == "" {
		t.Skip("requires Playwright")
	}
	s := reviewFixture(t)
	t.Setenv("HUIKAN_REVIEW_GROUPS", "1")
	for _, id := range []string{"c1", "c2", "c3", "c4"} {
		reviewExec(t, s, "INSERT INTO ibkr_close_accounts(close_id,account) VALUES(?,?)", id, "A")
	}
	for i, net := range []float64{100, 80, 120, 60, -420} {
		x := reviewTrade(fmt.Sprintf("lot-%d", i))
		x.Market = "美股期权"
		x.OpenDate = "2026-03-03"
		x.IBKROpenID = x.ID
		x.IBKRCloseID = []string{"c1", "c1", "c2", "c3", "c4"}[i]
		if i >= 3 {
			x.Side = "short"
			x.Asset = "QQQ"
			x.OptionType = "put"
			x.Entry = 2
			x.Exit = 1
		}
		x.Fees = 100 - net
		if i == 0 {
			x.Note = "批次,备注"
		}
		if _, err := ledger.Insert(context.Background(), s.db, x); err != nil {
			t.Fatal(err)
		}
	}
	d := getReviewDay(t, s, reviewDay)
	groupCall(t, s, "PUT", adjustment(d, []string{"close:c1", "close:c2", "close:c3"}), 200)
	d = getReviewDay(t, s, reviewDay)
	const note = "=1+3,\"复盘\"\n第二行"
	changeGroupNote(t, s, d, d.Groups[0].Group, note, 200)
	server := chartBrowserServer(s, groupsPath)
	defer server.Close()
	dir := t.TempDir()
	if out, err := exec.Command(node, "trade-projection.browser.cjs", server.URL, dir).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	read := func(name string, n, cols int) [][]string {
		t.Helper()
		data, e := os.ReadFile(filepath.Join(dir, name))
		if e != nil {
			t.Fatal(e)
		}
		rows, e := csv.NewReader(strings.NewReader(strings.TrimPrefix(string(data), "\ufeff"))).ReadAll()
		if e != nil || len(rows) != n+1 || len(rows[0]) != cols || rows[0][14] != "净盈亏 USD" {
			t.Fatal(name, e, rows)
		}
		return rows[1:]
	}
	full, part := read("full", 2, 27), read("part", 1, 27)[0]
	lots, narrow := read("lots", 5, 20), read("narrow", 3, 20)
	if full[0][14] != "360" || full[1][14] != "-420" || full[0][15] != "'"+note || full[0][2] != "" || full[0][3] != "" || full[0][5] != "" || full[0][9] != "" || full[0][20] != "group:"+d.Groups[0].ID || full[0][25] != "0" {
		t.Fatal(full)
	}
	if part[14] != "300" || part[22] != "仅范围内" || part[23] != "2" || part[15] != "" || part[20] != full[0][20] || lots[0][13] != "0" || lots[0][19] != "批次,备注" || narrow[2][13] != "-20" {
		t.Fatal(part, lots, narrow)
	}
}
