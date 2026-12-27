package ingestion

import (
	"io"
	"log"
	"net/http"

	accounts "huikan/internal/account"
	"huikan/internal/calendar"
	"huikan/internal/httpx"
)

func (s *Service) SyncIBKRNAV(w http.ResponseWriter, r *http.Request) {
	config, currency := loadNAVConfig()
	s.withFlexReport(w, r, config, "请在本机配置 IBKR NAV Query ID，见 README", func(w http.ResponseWriter, r *http.Request, report []byte, dates calendar.Range) {
		points, outsideRange, err := ParseIBKRNAV(report, dates, currency)
		if err != nil {
			httpx.WriteError(w, http.StatusBadGateway, err.Error())
			return
		}
		if err := accounts.SaveNAV(r.Context(), s.db, points); err != nil {
			log.Printf("save IBKR NAV: %v", err)
			httpx.WriteError(w, http.StatusInternalServerError, "净值保存失败，请重试")
			return
		}
		latest := make(map[AccountCurrency]string)
		for _, point := range points {
			key := AccountCurrency{Account: point.Account, Currency: point.Currency}
			latest[key] = max(latest[key], point.Date)
		}
		through := dates.To
		for _, day := range latest {
			through = min(through, day)
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"snapshots": len(points), "outsideRange": outsideRange, "through": through})
	})
}

func (s *Service) GetIBKRNAV(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpx.MethodNotAllowed(w, http.MethodGet)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	rows, err := s.db.QueryContext(r.Context(), `SELECT account, report_date, currency, nav
		FROM ibkr_daily_nav ORDER BY account, currency, report_date`)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "无法读取 IBKR 账户净值")
		return
	}
	defer rows.Close()
	points := make([]NAVPoint, 0)
	for rows.Next() {
		var point NAVPoint
		if err := rows.Scan(&point.Account, &point.Date, &point.Currency, &point.NAV); err != nil {
			httpx.WriteError(w, http.StatusInternalServerError, "无法读取 IBKR 账户净值")
			return
		}
		points = append(points, point)
	}
	if rows.Err() != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "无法读取 IBKR 账户净值")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, points)
}

func (s *Service) SyncIBKRCashFlow(w http.ResponseWriter, r *http.Request) {
	config, currency := loadCashFlowConfig()
	s.withFlexReport(w, r, config, "请先配置 IBKR cashFlowQueryId，见 README", func(w http.ResponseWriter, r *http.Request, report []byte, dates calendar.Range) {
		periods, err := ParseIBKRCashFlow(report, dates, currency)
		if err != nil {
			httpx.WriteError(w, http.StatusBadGateway, err.Error())
			return
		}
		days, err := accounts.SaveCashFlow(r.Context(), s.db, periods)
		if err != nil {
			log.Printf("save IBKR cash flow: %v", err)
			httpx.WriteError(w, http.StatusInternalServerError, "资金流水保存失败")
			return
		}
		through := dates.To
		for _, period := range periods {
			through = min(through, period.Range.To)
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"days": days, "periods": len(periods), "through": through})
	})
}

func (s *Service) GetIBKRAdjustedNAV(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpx.MethodNotAllowed(w, http.MethodGet)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	account, currency := r.URL.Query().Get("account"), r.URL.Query().Get("currency")
	if account == "" || !accounts.ValidCurrency(currency) {
		httpx.WriteError(w, http.StatusBadRequest, "请选择账户和基础币种")
		return
	}
	points, err := accounts.ReadAdjustedNAV(r.Context(), s.db, account, currency)
	if err != nil {
		log.Printf("read IBKR adjusted NAV: %v", err)
		httpx.WriteError(w, http.StatusInternalServerError, "无法读取扣除出入金后的累计盈亏")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, points)
}

func (s *Service) UploadStatement(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		httpx.MethodNotAllowed(w, "POST")
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, UploadLimit))
	if err != nil {
		httpx.WriteError(w, 400, "请上传不超过 20 MiB 的报表 XML")
		return
	}
	dates := calendar.Range{To: latestCompletedSession()}
	if r.URL.Path == "/api/ibkr/cash-flow/import" {
		periods, err := ParseIBKRCashFlow(data, dates, "")
		if err != nil {
			httpx.WriteError(w, 400, err.Error())
			return
		}
		if _, err = accounts.SaveCashFlow(r.Context(), s.db, periods); err != nil {
			httpx.WriteError(w, 500, "保存资金流水失败")
			return
		}
		httpx.WriteJSON(w, 200, map[string]int{"periods": len(periods)})
		return
	}
	points, _, err := ParseIBKRNAV(data, dates, "")
	if err != nil {
		httpx.WriteError(w, 400, err.Error())
		return
	}
	if err = accounts.SaveNAV(r.Context(), s.db, points); err != nil {
		httpx.WriteError(w, 500, "保存净值失败")
		return
	}
	httpx.WriteJSON(w, 200, map[string]int{"snapshots": len(points)})
}
