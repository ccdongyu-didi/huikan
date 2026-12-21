package workbench

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Unit values exclude direction, contract count and multiplier.
type stressUnit struct {
	Delta float64 `json:"delta"`
	Theta float64 `json:"theta"`
	Down  float64 `json:"down"`
	Up    float64 `json:"up"`
}

type stressContract struct {
	Unit *stressUnit `json:"unit,omitempty"`
	pmccPosition
	ID      string    `json:"id"`
	Right   string    `json:"right"`
	Expiry  string    `json:"expiry"`
	Strike  float64   `json:"strike"`
	Reason  string    `json:"reason,omitempty"`
	Prices  []float64 `json:"prices,omitempty"`
	Changes []float64 `json:"changes,omitempty"`
}

type stressBook struct {
	Contracts []stressContract `json:"contracts"`
	Unknown   []string         `json:"unknown"`
}

type contractFacts struct {
	asset, right, expiry string
	strike, multiplier   float64
	conflicts            []string
}

// A series of executions describes one contract. Only the snapshot supplies exposure.
func mergeFact[T comparable](field *T, value T, name string, facts *contractFacts) {
	var empty T
	if value == empty {
		return
	}
	if *field == empty {
		*field = value
		return
	}
	if *field != value && !slices.Contains(facts.conflicts, name) {
		facts.conflicts = append(facts.conflicts, name)
	}
}

func readStressBook(ctx context.Context, tx *sql.Tx, day pmccPositionDay) (stressBook, error) {
	book := stressBook{Contracts: []stressContract{}, Unknown: []string{}}
	facts, err := readContractFacts(ctx, tx, day)
	if err != nil {
		return book, err
	}
	for id, pos := range day.Positions {
		if pos.Quantity == 0 {
			continue
		}
		f := facts[id]
		switch {
		case f == nil || f.asset == "":
			book.Unknown = append(book.Unknown, id+" · 缺少可匹配的历史成交或标的")
			continue
		case slices.Contains(f.conflicts, "标的"):
			book.Unknown = append(book.Unknown, id+" · 历史成交冲突："+strings.Join(f.conflicts, "、"))
			continue
		case f.asset != "SPY":
			continue
		}
		c := stressContract{pmccPosition: pos, ID: id, Expiry: f.expiry, Strike: f.strike, Right: f.right}
		if f.multiplier != 0 && f.multiplier != pos.Multiplier && !slices.Contains(f.conflicts, "乘数") {
			f.conflicts = append(f.conflicts, "乘数")
		}
		switch {
		case len(f.conflicts) > 0:
			c.Reason = "请核对历史成交，冲突字段：" + strings.Join(f.conflicts, "、")
		case f.strike <= 0 || f.expiry == "" || (f.right != "P" && f.right != "C") || f.multiplier <= 0:
			c.Reason = "合约资料不全，请补齐历史成交"
		case c.Expiry <= day.Date:
			c.Reason = "合约已到期"
		case pos.Mark == nil:
			c.Reason = "缺少日终报价"
		}
		book.Contracts = append(book.Contracts, c)
	}
	sort.Strings(book.Unknown)
	sort.Slice(book.Contracts, func(i, j int) bool { return book.Contracts[i].ID < book.Contracts[j].ID })
	return book, nil
}

func readContractFacts(ctx context.Context, tx *sql.Tx, day pmccPositionDay) (map[string]*contractFacts, error) {
	rows, err := tx.QueryContext(ctx, `SELECT payload FROM ibkr_trade_executions WHERE account=? AND trade_date<=? ORDER BY trade_date, trade_id`, day.Account, day.Date)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	facts := make(map[string]*contractFacts)
	for rows.Next() {
		var raw []byte
		var fill ibkrExecution
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &fill); err != nil {
			return nil, err
		}
		if fill.Account != day.Account || fill.Category != "OPT" || fill.Currency != "USD" || day.Positions[fill.Contract].Quantity == 0 {
			continue
		}
		f := facts[fill.Contract]
		if f == nil {
			f = &contractFacts{}
			facts[fill.Contract] = f
		}
		mergeFact(&f.asset, strings.ToUpper(strings.TrimSpace(fill.Underlying)), "标的", f)
		mergeFact(&f.right, strings.ToUpper(strings.TrimSpace(fill.Right)), "类型", f)
		if expiry, err := time.Parse("20060102", fill.Expiry); err == nil {
			mergeFact(&f.expiry, expiry.Format(time.DateOnly), "到期日", f)
		}
		if strike, err := strconv.ParseFloat(fill.Strike, 64); err == nil && finite(strike) {
			mergeFact(&f.strike, strike, "行权价", f)
		}
		if multiplier, err := strconv.ParseFloat(fill.Multiplier, 64); err == nil && finite(multiplier) {
			mergeFact(&f.multiplier, multiplier, "乘数", f)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return facts, nil
}
