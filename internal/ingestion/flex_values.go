package ingestion

import (
	"encoding/json"
	"errors"
	"os"
	"strings"

	"huikan/internal/account"
)

var flexKinds = [...]string{"trades", "nav", "cash", "positions"}

// flexValues never forms part of a public response or a persistent job.
type flexValues struct {
	Token     string `json:"token"`
	Trades    string `json:"queryId"`
	NAV       string `json:"navQueryId"`
	Cash      string `json:"cashFlowQueryId"`
	Positions string `json:"positionsQueryId"`
	Currency  string `json:"navCurrency"`
}

func (v flexValues) credentials(kind string) FlexCredentials {
	var id string
	switch kind {
	case "trades":
		id = v.Trades
	case "nav":
		id = v.NAV
	case "cash":
		id = v.Cash
	case "positions":
		id = v.Positions
	}
	return FlexCredentials{Token: v.Token, QueryID: id}
}

func (v flexValues) currency(kind string) string {
	if kind == "nav" || kind == "cash" {
		return v.Currency
	}
	return ""
}

func (v flexValues) validate() error {
	if !flexDigits.MatchString(v.Token) {
		return errors.New("请填写数字 Token")
	}
	if v.Currency != "" && !account.ValidCurrency(v.Currency) {
		return errors.New("备用基础币种应为三位字母")
	}
	count := 0
	for _, kind := range flexKinds {
		id := v.credentials(kind).QueryID
		if id == "" {
			continue
		}
		if !flexDigits.MatchString(id) {
			return errors.New("Query ID 仅允许数字")
		}
		count++
	}
	if count == 0 {
		return errors.New("至少需要一项 Query ID，断开连接请使用删除操作")
	}
	return nil
}

func (v *flexValues) merge(patch map[string]string) error {
	for name, value := range patch {
		value = strings.TrimSpace(value)
		switch name {
		case "token":
			v.Token = value
		case "queryId":
			v.Trades = value
		case "navQueryId":
			v.NAV = value
		case "cashFlowQueryId":
			v.Cash = value
		case "positionsQueryId":
			v.Positions = value
		case "navCurrency":
			v.Currency = strings.ToUpper(value)
		default:
			return errors.New("连接配置含未知字段")
		}
	}
	return v.validate()
}

var errLegacyFlex = errors.New("旧连接格式无效，请修正后迁移或手动填写完整连接")

// The only reader of the pre-migration deployment settings. Only called
// for the administrator after a successful no-row lookup in the bound DB.
func readLegacyFlex() (flexValues, error) {
	var old struct {
		Token     string          `json:"token"`
		Trades    string          `json:"queryId"`
		NAV       string          `json:"navQueryId"`
		Cash      string          `json:"cashFlowQueryId"`
		Positions json.RawMessage `json:"positionsQueryId"`
		Currency  string          `json:"navCurrency"`
	}
	if data, err := os.ReadFile("data/ibkr-flex.json"); err == nil {
		if json.Unmarshal(data, &old) != nil {
			return flexValues{}, errLegacyFlex
		}
	} else if !os.IsNotExist(err) {
		return flexValues{}, errLegacyFlex
	}
	if token, id := os.Getenv("IBKR_FLEX_TOKEN"), os.Getenv("IBKR_FLEX_QUERY_ID"); token != "" || id != "" {
		old.Token, old.Trades = token, id
	}
	for name, p := range map[string]*string{
		"IBKR_FLEX_NAV_QUERY_ID": &old.NAV, "IBKR_FLEX_CASH_FLOW_QUERY_ID": &old.Cash, "IBKR_FLEX_NAV_CURRENCY": &old.Currency,
	} {
		if x := os.Getenv(name); x != "" {
			*p = x
		}
	}
	pos := strings.TrimSpace(os.Getenv("IBKR_FLEX_POSITIONS_QUERY_ID"))
	if os.Getenv("IBKR_FLEX_POSITIONS_QUERY_ID") == "" && len(old.Positions) > 0 {
		raw := strings.TrimSpace(string(old.Positions))
		if raw != "null" && raw != `""` {
			var err error
			pos, err = ParsePositionQueryID(old.Positions)
			if err != nil {
				return flexValues{}, errLegacyFlex
			}
		}
	}
	v := flexValues{strings.TrimSpace(old.Token), strings.TrimSpace(old.Trades), strings.TrimSpace(old.NAV), strings.TrimSpace(old.Cash), pos, strings.ToUpper(strings.TrimSpace(old.Currency))}
	if v.Token == "" && v.Trades == "" && v.NAV == "" && v.Cash == "" && v.Positions == "" {
		return flexValues{}, nil
	}
	if v.validate() != nil {
		return flexValues{}, errLegacyFlex
	}
	return v, nil
}
