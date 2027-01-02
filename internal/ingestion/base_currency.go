package ingestion

import (
	"errors"

	"huikan/internal/account"
)

// Resolve base currencies for the entire batch before reconciling or writing
// any account. CashTransaction.currency can denote a foreign transfer.
type reportAccount struct {
	Account            string `xml:"accountId,attr"`
	BaseCurrency       string `xml:"baseCurrency,attr"`
	AccountInformation []struct {
		Account  string `xml:"accountId,attr"`
		Currency string `xml:"currency,attr"`
	} `xml:"AccountInformation"`
}

type baseCurrencies map[string]string

func (currencies baseCurrencies) collect(s reportAccount, rowAccount, rowBase string) error {
	id := rowAccount
	if id == "" {
		id = s.Account
	}
	if id == "" || s.Account != "" && s.Account != id {
		return errors.New("账户编号缺失或与报表不符，请使用账户级报表")
	}
	current := currencies[id]
	values := []string{rowBase, s.BaseCurrency}
	for _, info := range s.AccountInformation {
		if info.Account != "" && info.Account != id {
			return errors.New("账户信息与报表账户不符，请按账户核对基础币种")
		}
		values = append(values, info.Currency)
	}
	for _, value := range values {
		if value == "" {
			continue
		}
		if !account.ValidCurrency(value) || current != "" && current != value {
			return errors.New("账户基础币种无效或相互冲突，请核对报表")
		}
		current = value
	}
	currencies[id] = current
	return nil
}

func (currencies baseCurrencies) resolve(fallback string) error {
	for id, ccy := range currencies {
		if ccy != "" {
			continue
		}
		// The report has no cross-account guarantee. An explicit value for
		// a different account cannot establish this one's currency.
		if len(currencies) != 1 || !account.ValidCurrency(fallback) {
			return errors.New("无法确定账户基础币种，请在报表中逐户提供币种")
		}
		currencies[id] = fallback
	}
	return nil
}
