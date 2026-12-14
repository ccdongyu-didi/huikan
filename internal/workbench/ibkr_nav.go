package workbench

import (
	"context"
	"database/sql"
	"encoding/json"
	"encoding/xml"
	"errors"
	"log"
	"math"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const ibkrNAVSchema = `CREATE TABLE IF NOT EXISTS ibkr_daily_nav (
	account TEXT NOT NULL,
	report_date TEXT NOT NULL,
	currency TEXT NOT NULL,
	nav REAL NOT NULL,
	synced_at TEXT NOT NULL,
	PRIMARY KEY (account, currency, report_date)
)`

var navCurrencyCode = regexp.MustCompile(`^[A-Z]{3}$`)

type ibkrNAVPoint struct {
	Account  string  `json:"account"`
	Date     string  `json:"date"`
	Currency string  `json:"currency"`
	NAV      float64 `json:"nav"`
}

type ibkrNAVRow struct {
	Account  string `xml:"accountId,attr"`
	Model    string `xml:"model,attr"`
	Date     string `xml:"reportDate,attr"`
	Currency string `xml:"currency,attr"`
	Total    string `xml:"total,attr"`
}

func parseIBKRNAV(report []byte, dates reviewRange, fallbackCurrency string) ([]ibkrNAVPoint, int, error) {
	var doc struct {
		XMLName    xml.Name `xml:"FlexQueryResponse"`
		Statements []struct {
			Account            string `xml:"accountId,attr"`
			BaseCurrency       string `xml:"baseCurrency,attr"`
			AccountInformation struct {
				Currency string `xml:"currency,attr"`
			} `xml:"AccountInformation"`
			Rows []ibkrNAVRow `xml:"EquitySummaryInBase>EquitySummaryByReportDateInBase"`
		} `xml:"FlexStatements>FlexStatement"`
	}
	if err := xml.Unmarshal(report, &doc); err != nil {
		return nil, 0, errors.New("无法读取 IBKR NAV XML 报表")
	}
	points := make([]ibkrNAVPoint, 0)
	seen := make(map[[3]string]float64)
	outsideRange := 0
	for _, statement := range doc.Statements {
		for _, row := range statement.Rows {
			if row.Model != "" {
				continue
			}
			date, err := time.Parse("20060102", row.Date)
			if err != nil {
				date, err = time.Parse(time.DateOnly, row.Date)
			}
			if err != nil {
				return nil, 0, errors.New("NAV 报表日期无效，请选择 yyyyMMdd 或 yyyy-MM-dd")
			}
			reportDate := date.Format(time.DateOnly)
			if reportDate < dates.From || reportDate > dates.To {
				outsideRange++
				continue
			}
			point := ibkrNAVPoint{Account: row.Account, Currency: row.Currency, Date: reportDate}
			if point.Account == "" {
				point.Account = statement.Account
			}
			for _, currency := range []string{statement.BaseCurrency, statement.AccountInformation.Currency, fallbackCurrency} {
				if point.Currency == "" {
					point.Currency = currency
				}
			}
			if point.Account == "" || !navCurrencyCode.MatchString(point.Currency) {
				return nil, 0, errors.New("NAV 报表缺少账户或基础币种，请核对报表或本地 navCurrency 配置")
			}
			point.NAV, err = strconv.ParseFloat(row.Total, 64)
			if err != nil || math.IsNaN(point.NAV) || math.IsInf(point.NAV, 0) {
				return nil, 0, errors.New("NAV 报表缺少有效的 Total 净值")
			}
			key := [3]string{point.Account, point.Currency, point.Date}
			if previous, ok := seen[key]; ok {
				if previous != point.NAV {
					return nil, 0, errors.New("同一账户、币种和日期存在不同净值，请使用账户级报表")
				}
				continue
			}
			seen[key] = point.NAV
			points = append(points, point)
		}
	}
	if len(points) == 0 && outsideRange > 0 {
		return nil, outsideRange, errors.New("IBKR 报表没有所选区间的净值，请调整日期或核对 Flex Query 的报表范围")
	}
	if len(points) == 0 {
		return nil, 0, errors.New("报表没有账户级 NAV，请在 Activity Flex Query 中选中 NAV Summary in Base")
	}
	return points, outsideRange, nil
}

func loadNAVConfig() (flexCredentials, string) {
	var nav struct {
		QueryID  string `json:"navQueryId"`
		Currency string `json:"navCurrency"`
	}
	if content, err := os.ReadFile("data/ibkr-flex.json"); err == nil {
		_ = json.Unmarshal(content, &nav)
	}
	if query := os.Getenv("IBKR_FLEX_NAV_QUERY_ID"); query != "" {
		nav.QueryID = query
	}
	if currency := os.Getenv("IBKR_FLEX_NAV_CURRENCY"); currency != "" {
		nav.Currency = currency
	}
	config := loadFlexCredentials()
	config.QueryID = strings.TrimSpace(nav.QueryID)
	return config, strings.ToUpper(strings.TrimSpace(nav.Currency))
}

func (s *service) syncIBKRNAV(w http.ResponseWriter, r *http.Request) {
	config, currency := loadNAVConfig()
	s.withFlexReport(w, r, config, "请在本机配置 IBKR NAV Query ID，见 README", func(w http.ResponseWriter, r *http.Request, report []byte, dates reviewRange) {
		points, outsideRange, err := parseIBKRNAV(report, dates, currency)
		if err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		if err := s.saveIBKRNAV(r.Context(), points); err != nil {
			log.Printf("save IBKR NAV: %v", err)
			writeError(w, http.StatusInternalServerError, "净值保存失败，请重试")
			return
		}
		writeJSON(w, http.StatusOK, map[string]int{"snapshots": len(points), "outsideRange": outsideRange})
	})
}

func (s *service) saveIBKRNAV(ctx context.Context, points []ibkrNAVPoint) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := writeIBKRNAV(ctx, tx, points); err != nil {
		return err
	}
	return tx.Commit()
}

func writeIBKRNAV(ctx context.Context, tx *sql.Tx, points []ibkrNAVPoint) error {
	syncedAt := time.Now().UTC().Format(time.RFC3339Nano)
	for _, point := range points {
		if _, err := tx.ExecContext(ctx, `INSERT INTO ibkr_daily_nav (account, report_date, currency, nav, synced_at)
			VALUES (?, ?, ?, ?, ?) ON CONFLICT(account, currency, report_date)
			DO UPDATE SET nav = excluded.nav, synced_at = excluded.synced_at`,
			point.Account, point.Date, point.Currency, point.NAV, syncedAt); err != nil {
			return err
		}
	}
	return nil
}

func (s *service) getIBKRNAV(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	rows, err := s.db.QueryContext(r.Context(), `SELECT account, report_date, currency, nav
		FROM ibkr_daily_nav ORDER BY account, currency, report_date`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "无法读取 IBKR 账户净值")
		return
	}
	defer rows.Close()
	points := make([]ibkrNAVPoint, 0)
	for rows.Next() {
		var point ibkrNAVPoint
		if err := rows.Scan(&point.Account, &point.Date, &point.Currency, &point.NAV); err != nil {
			writeError(w, http.StatusInternalServerError, "无法读取 IBKR 账户净值")
			return
		}
		points = append(points, point)
	}
	if rows.Err() != nil {
		writeError(w, http.StatusInternalServerError, "无法读取 IBKR 账户净值")
		return
	}
	writeJSON(w, http.StatusOK, points)
}
