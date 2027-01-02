package workbench

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"testing"

	"huikan/internal/calendar"
	"huikan/internal/ingestion"
	"huikan/internal/ledger"
	"huikan/internal/tradeapp"
)

func seedReviewFallback(t *testing.T, s *service, n int) ([]ingestion.Fill, tradeapp.Day) {
	t.Helper()
	var fills []ingestion.Fill
	for _, id := range []string{"early", "noon", "last"}[:n] {
		f := reviewFill(t, id, "", "20260304;010000", "SELL", "C", "2")
		f.Source.Realized = "0"
		fills = append(fills, f)
	}
	importReviewFills(t, s, 200, false, fills...)
	d := getReviewDay(t, s, reviewDay)
	if len(d.Singles) != n || len(d.Suggestions) != 0 || d.Items[0].NetPnL == nil || *d.Items[0].NetPnL != 0 {
		t.Fatal(d)
	}
	return fills, d
}
func upgradeReview(t *testing.T, f ingestion.Fill, moved bool) []ingestion.Fill {
	t.Helper()
	if moved {
		f.Item.Date = "2026-03-03"
		f.Source.TradeDate = "20260303"
	}
	first := reviewFill(t, "open-1", "20260303", "20260303;100000", "BUY", "O", "1")
	second := reviewFill(t, "open-2", "20260303", "20260303;110000", "BUY", "O", "1")
	f.Source.Price = "2.5"
	return []ingestion.Fill{first, second, f}
}

func syncReview(ctx context.Context, s *service, fills []ingestion.Fill) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", "/api/import/ibkr/sync", nil).WithContext(ctx)
	w := httptest.NewRecorder()
	dates := calendar.Range{From: "2026-03-03", To: reviewDay}
	s.ingest().FinishIBKRImport(w, req, fills, nil, ingestion.ImportResult{}, &dates, "A")
	return w
}

func checkReviewLotUpgrade(t *testing.T, n int, moved bool) {
	s := reviewFixture(t)
	fills, d := seedReviewFallback(t, s, n)
	groupCall(t, s, "PUT", adjustment(d, d.Singles), 200)
	d = getReviewDay(t, s, reviewDay)
	changeGroupNote(t, s, d, d.Groups[0].Group, "升级保留", 200)
	d = getReviewDay(t, s, reviewDay)
	before := d.Version
	up := upgradeReview(t, fills[0], moved)
	importReviewFills(t, s, 200, true, up...)
	if d = getReviewDay(t, s, reviewDay); d.Version != before || len(d.Groups) != 1 {
		t.Fatal("preview changed group")
	}
	if moved {
		reviewExec(t, s, "CREATE TRIGGER refuse_change BEFORE INSERT ON review_group_pending BEGIN SELECT RAISE(ABORT,'test'); END")
		if w := syncReview(context.Background(), s, up); w.Code != 500 {
			t.Fatal(w.Body)
		}
		checkRowCount(t, s.db, "ibkr_sync_status", 0)
		checkRowCount(t, s.db, "ibkr_import_history", 1)
		reviewExec(t, s, "DROP TRIGGER refuse_change")
		if got := getReviewDay(t, s, reviewDay); got.Version != before || len(got.Groups) != 1 {
			t.Fatal("failure not rolled back")
		}
	}
	if w := syncReview(context.Background(), s, up); w.Code != 200 {
		t.Fatal(w.Body)
	}
	checkRowCount(t, s.db, "ibkr_sync_status", 1)
	checkRowCount(t, s.db, "ibkr_import_history", 2)
	d = getReviewDay(t, s, reviewDay)
	if d.Version == before {
		t.Fatal("did not invalidate old preview")
	}
	if moved {
		if len(d.Pending) != 1 || d.Pending[0].Kind != "change" || d.Pending[0].Date != "2026-03-03" || d.Pending[0].Open() {
			t.Fatal(d)
		}
		if n == 2 {
			if len(d.Groups) != 0 || len(d.History) != 1 || len(d.Singles) != 1 || d.History[0].Note != "升级保留" || !d.Items[0].Kept {
				t.Fatal(d)
			}
		} else if len(d.Groups) != 1 || len(d.Groups[0].Members) != n-1 || d.Groups[0].Note != "升级保留" {
			t.Fatal(d)
		}
		other := getReviewDay(t, s, "2026-03-03")
		if len(other.Items) != 1 || len(other.Singles) != 0 || len(other.Groups) != 1 || !other.Groups[0].Automatic || len(other.Groups[0].LotIDs) != 2 || other.Items[0].Kept || len(other.Items[0].Rows) != 2 || len(other.Pending) != 0 {
			t.Fatal(other)
		}
	} else if len(d.Groups) != 1 || len(d.Groups[0].Members) != n || *d.Groups[0].Net != 100 || d.Groups[0].Note != "升级保留" || len(d.Pending) != 0 {
		t.Fatal(d)
	}
	if got := importReviewFills(t, s, 200, false, up...); got.Upgraded != 0 || got.Duplicates != 2 {
		t.Fatal(got)
	}
	if again := getReviewDay(t, s, reviewDay); again.Version != d.Version {
		t.Fatal("equivalent reimport changed day")
	}
}

func checkReviewPairConflicts(t *testing.T) {
	s := reviewFixture(t)
	fills := seedReviewCycle(t, s)
	d := acceptReview(t, s, getReviewDay(t, s, reviewDay))
	changed := slices.Clone(fills)
	changed[1].Source.Price = "8"
	extra := reviewFill(t, "extra", "20260304", "20260304;153000", "SELL", "C", "1")
	extra.Source.Realized = "3"
	changed = append(changed, extra)
	importReviewFills(t, s, 409, false, changed...)
	if now := getReviewDay(t, s, reviewDay); now.Version != d.Version {
		t.Fatal("rejected upload committed")
	}
	w := syncReview(context.Background(), s, changed)
	var result ingestion.ImportResult
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Imported != 1 || len(result.Conflicts) != 1 {
		t.Fatal(w.Body)
	}
	now := getReviewDay(t, s, reviewDay)
	if len(now.Items) != 5 || len(now.Groups) != 1 || *now.Groups[0].Net != 360 || now.Groups[0].ID != d.Groups[0].ID {
		t.Fatal(now)
	}
}

func checkReviewArchiveResume(t *testing.T) {
	s := reviewFixture(t)
	fills := seedReviewCycle(t, s)
	d := acceptReview(t, s, getReviewDay(t, s, reviewDay))
	bad := slices.Clone(fills)
	bad[1].Source.TradeDate = "20260303"
	bad[1].Item.Date = "2026-03-03"
	batch := ingestion.TradeBackfillBatch{Range: calendar.Range{From: "2026-03-03", To: reviewDay}, Accounts: []string{"A"}, Status: "done"}
	for _, status := range []string{"running", "paused"} {
		job := ingestion.TradeBackfill{ConfigKey: "replacement", Status: status, Batches: []ingestion.TradeBackfillBatch{batch}}
		if err := s.ingest().SaveTradeBackfillBatch(context.Background(), &job, &batch, bad); err != nil {
			t.Fatal(err)
		}
		partial := getReviewDay(t, s, reviewDay)
		if len(partial.Groups) != 1 || partial.Groups[0].ID != d.Groups[0].ID || len(partial.Pending) != 0 || len(partial.Suggestions) > 0 {
			t.Fatal(partial)
		}
	}
	if err := saveReviewArchive(s, "replacement", bad...); err != nil {
		t.Fatal(err)
	}
	now := getReviewDay(t, s, reviewDay)
	if len(now.Suspended) != 1 || len(now.Pending) != 1 || now.Pending[0].Ref != "close:"+ledger.CloseKey("A", "a") {
		t.Fatal(now)
	}
	if err := saveReviewArchive(s, "replacement", fills[2:]...); err != nil {
		t.Fatal(err)
	}
	now = getReviewDay(t, s, reviewDay)
	if len(now.Suspended) != 1 || len(now.Pending) != 1 || slices.Contains(now.Pending[0].Actions, "confirm") {
		t.Fatal("lost evidence is not recovery", now)
	}
}
