package ingestion

import (
	"encoding/json"
	"encoding/xml"
	"errors"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	accounts "huikan/internal/account"
	"huikan/internal/calendar"
)

type NAVPoint = accounts.NAVPoint

type ibkrNAVRow struct {
	Account  string `xml:"accountId,attr"`
	Model    string `xml:"model,attr"`
	Date     string `xml:"reportDate,attr"`
	Currency string `xml:"currency,attr"`
	Total    string `xml:"total,attr"`
}

func ParseIBKRNAV(report []byte, dates calendar.Range, fallbackCurrency string) ([]NAVPoint, int, error) {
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
	points := make([]NAVPoint, 0)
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
			point := NAVPoint{Account: row.Account, Currency: row.Currency, Date: reportDate}
			if point.Account == "" {
				point.Account = statement.Account
			}
			for _, currency := range []string{statement.BaseCurrency, statement.AccountInformation.Currency, fallbackCurrency} {
				if point.Currency == "" {
					point.Currency = currency
				}
			}
			if point.Account == "" || !accounts.ValidCurrency(point.Currency) {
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

func loadNAVConfig() (FlexCredentials, string) {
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
