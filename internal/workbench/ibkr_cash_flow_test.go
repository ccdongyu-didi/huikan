package workbench

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestIBKRCashAdjustedNAV(t *testing.T) {
	const report = `<FlexQueryResponse><FlexStatements>
	  <FlexStatement accountId="U1">
	    <ChangeInNAV currency="USD" fromDate="20260102" toDate="20260109" depositsWithdrawals="15000"/>
	    <CashTransactions>
	      <CashTransaction transactionID="1" type="Deposits &amp; Withdrawals" reportDate="20260105" amount="16000" currency="EUR" fxRateToBase="1.25"/>
	      <CashTransaction transactionID="2" type="Deposits &amp; Withdrawals" reportDate="20260107" amount="-5000" currency="USD"/>
	      <CashTransaction transactionID="3" type="Dividends" reportDate="20260107" amount="100" currency="USD"/>
	    </CashTransactions>
	  </FlexStatement>
	</FlexStatements></FlexQueryResponse>`
	dates := reviewRange{From: "2026-01-02", To: "2026-01-09"}
	periods, err := parseIBKRCashFlow([]byte(report), dates, "")
	if err != nil || len(periods) != 1 || len(periods[0].Days) != 2 {
		t.Fatalf("unexpected cash report: %+v, %v", periods, err)
	}
	if _, err := parseIBKRCashFlow([]byte(strings.Replace(report, "15000", "14000", 1)), dates, ""); err == nil {
		t.Fatal("a mismatch between the cash detail and the NAV bridge was accepted")
	}

	missingSummary := strings.Replace(report, `<ChangeInNAV currency="USD" fromDate="20260102" toDate="20260109" depositsWithdrawals="15000"/>`, "", 1)
	if _, err := parseIBKRCashFlow([]byte(missingSummary), dates, ""); err == nil || !strings.Contains(err.Error(), "资金报表缺少 Change in NAV") {
		t.Fatalf("unexpected missing-summary message: %v", err)
	}

	db, err := openDatabase(filepath.Join(t.TempDir(), "profit.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	app := &service{db: db}
	points := []ibkrNAVPoint{
		{Account: "U1", Currency: "USD", Date: "2026-01-02", NAV: 100000},
		{Account: "U1", Currency: "USD", Date: "2026-01-05", NAV: 120000},
		{Account: "U1", Currency: "USD", Date: "2026-01-09", NAV: 123000},
		{Account: "U1", Currency: "USD", Date: "2026-01-13", NAV: 140000},
	}
	if err := app.saveIBKRNAV(context.Background(), points); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := app.saveIBKRCashFlow(context.Background(), periods); err != nil {
			t.Fatal(err)
		}
	}
	result, err := app.readIBKRAdjustedNAV(context.Background(), "U1", "USD")
	if err != nil || len(result) != 3 || result[1].Profit != 0 ||
		result[2].Profit != 8000 || result[2].Principal != 115000 || result[2].Deposits != 20000 || result[2].Withdrawals != 5000 {
		t.Fatalf("unexpected adjusted NAV: %+v, %v", result, err)
	}
}

func TestAdjustedNAVDoesNotCrossUnverifiedGap(t *testing.T) {
	points := []ibkrNAVPoint{
		{Date: "2026-01-02", NAV: 100},
		{Date: "2026-01-03", NAV: 102},
		{Date: "2026-01-05", NAV: 200},
		{Date: "2026-01-07", NAV: 205},
	}
	periods := []reviewRange{{From: "2026-01-02", To: "2026-01-03"}, {From: "2026-01-05", To: "2026-01-06"}, {From: "2026-01-07", To: "2026-01-08"}}
	result := adjustedIBKRNAV(points, []ibkrCashFlowDay{{Date: "2026-01-07", Deposits: 2}}, periods)
	if len(result) != 2 || result[0].Baseline != "2026-01-05" || result[1].Profit != 3 {
		t.Fatalf("unexpected baseline across uncovered dates: %+v", result)
	}
}
