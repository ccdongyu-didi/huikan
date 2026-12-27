package ingestion

import (
	"errors"
	"math"
	"strings"
)

type SettlementClock struct {
	Date string
	Time string
	ID   string
}

type Settlement struct {
	ID        string
	Account   string
	Contract  string
	Date      string
	Side      string
	Kind      string
	Quantity  float64
	Price     *float64
	Fees      float64
	FeesKnown bool
	Clock     SettlementClock
}

type settlementXML struct {
	Account  string `xml:"accountId,attr"`
	Currency string `xml:"currency,attr"`
	Category string `xml:"assetCategory,attr"`
	Right    string `xml:"putCall,attr"`
	Contract string `xml:"conid,attr"`
	Date     string `xml:"date,attr"`
	Type     string `xml:"transactionType,attr"`
	ID       string `xml:"tradeID,attr"`
	Quantity string `xml:"quantity,attr"`
	Price    string `xml:"tradePrice,attr"`
	Fees     string `xml:"commisionsAndTax,attr"`
	AltFees  string `xml:"commissionsAndTax,attr"`
}

func parseSettlement(row settlementXML, account, date string) (Settlement, error) {
	event := Settlement{
		ID: CloseKey(account, row.ID), Account: account, Contract: row.Contract, Date: date,
		Clock: SettlementClock{Date: date, ID: row.ID},
	}
	switch strings.ToLower(strings.TrimSpace(row.Type)) {
	case "assignment", "assign":
		event.Side, event.Kind = "short", "assignment"
	case "exercise":
		event.Side, event.Kind = "long", "exercise"
	case "expiration", "expiry", "expire":
		event.Kind = "expiration"
	default:
		return Settlement{}, errors.New("无法识别报表期权结算类型")
	}
	quantity, err := CashFlowNumber(row.Quantity)
	if err != nil || quantity == 0 || quantity != math.Trunc(quantity) || math.Abs(quantity) > 1<<53 {
		return Settlement{}, errors.New("报表期权结算张数无效")
	}
	event.Quantity = math.Abs(quantity)
	event.Price, err = optionalPositionPrice(row.Price)
	if err != nil {
		return Settlement{}, err
	}
	rawFee := row.Fees
	if rawFee == "" {
		rawFee = row.AltFees
	}
	if rawFee != "" {
		amount, err := CashFlowNumber(rawFee)
		if err != nil || math.Abs(amount) > 1e9 {
			return Settlement{}, errors.New("报表期权结算费用无效")
		}
		event.Fees, event.FeesKnown = -amount, true
	}
	return event, nil
}
