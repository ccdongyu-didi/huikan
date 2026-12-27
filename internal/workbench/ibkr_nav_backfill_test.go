package workbench

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"huikan/internal/ingestion"
)

func TestNAVBackfillResumesPendingBatches(t *testing.T) {
	job := ingestion.NewNAVBackfill(time.Date(2026, 12, 11, 16, 0, 0, 0, time.UTC))
	if job.Batches[0].Range.To != "2026-12-10" || job.Batches[len(job.Batches)-1].Range.From != "2022-01-01" {
		t.Fatalf("unexpected historical range: %+v", job.Batches)
	}
	for i, batch := range job.Batches {
		from, _ := time.Parse(time.DateOnly, batch.Range.From)
		to, _ := time.Parse(time.DateOnly, batch.Range.To)
		if to.Sub(from) > 364*24*time.Hour ||
			(i > 0 && to.AddDate(0, 0, 1).Format(time.DateOnly) != job.Batches[i-1].Range.From) {
			t.Fatalf("noncontiguous or oversized batch: %+v", batch)
		}
	}
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "backfill.db")
	db, err := openDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	app := &service{db: db}
	job.ConfigKey = "test-query"
	reportFor := func(date string) []byte {
		return []byte(fmt.Sprintf(`<FlexQueryResponse><FlexStatements><FlexStatement accountId="U1">
			<EquitySummaryInBase><EquitySummaryByReportDateInBase reportDate="%s" total="100"/></EquitySummaryInBase>
			</FlexStatement></FlexStatements></FlexQueryResponse>`, date))
	}
	failedDate := job.Batches[1].Range.To
	app.ingest().RunNAVBackfill(job, ingestion.FlexCredentials{}, "USD", func(_ context.Context, _ ingestion.FlexCredentials, _, to time.Time) ([]byte, error) {
		date := to.Format(time.DateOnly)
		if date == failedDate {
			return nil, errors.New("no broker statement")
		}
		return reportFor(date), nil
	})
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = openDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	app = &service{db: db}
	stored, err := app.ingest().ReadNAVBackfill(ctx)
	if err != nil || stored == nil || stored.Status != "partial" || stored.Batches[0].Status != "done" || stored.Batches[1].Status != "failed" {
		t.Fatalf("unexpected persisted checkpoint: %+v, %v", stored, err)
	}
	stored.Batches[1].Status, stored.Batches[1].Error = "pending", ""
	app.ingest().RunNAVBackfill(stored, ingestion.FlexCredentials{}, "USD", func(_ context.Context, _ ingestion.FlexCredentials, _, to time.Time) ([]byte, error) {
		if date := to.Format(time.DateOnly); date != failedDate {
			t.Fatalf("already completed date requested again: %s", date)
		}
		return reportFor(failedDate), nil
	})
	stored, err = app.ingest().ReadNAVBackfill(ctx)
	var count int
	if err != nil || stored.Status != "completed" ||
		db.QueryRow(`SELECT COUNT(*) FROM ibkr_daily_nav`).Scan(&count) != nil || count != len(job.Batches) {
		t.Fatalf("unexpected completed checkpoint: %+v, count %d, error %v", stored, count, err)
	}
}
