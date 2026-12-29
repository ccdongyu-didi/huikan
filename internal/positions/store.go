package positions

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

func LatestByAccount(ctx context.Context, tx *sql.Tx, latest string) (map[string]Snapshot, error) {
	rows, err := tx.QueryContext(ctx, `SELECT payload FROM pmcc_position_days AS p
		WHERE report_date = (SELECT MAX(report_date) FROM pmcc_position_days
			WHERE account = p.account AND report_date <= ?)`, latest)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make(map[string]Snapshot)
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var day Snapshot
		if err := json.Unmarshal(raw, &day); err != nil {
			return nil, err
		}
		result[day.Account] = day
	}
	return result, rows.Err()
}

func SaveSnapshots(ctx context.Context, tx *sql.Tx, snapshots []Snapshot) error {
	for _, snapshot := range snapshots {
		raw, err := json.Marshal(snapshot)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO pmcc_position_days(account, report_date, payload)
			VALUES (?, ?, ?) AS incoming ON DUPLICATE KEY UPDATE payload = incoming.payload`,
			snapshot.Account, snapshot.Date, raw); err != nil {
			return err
		}
	}
	return nil
}

type Report struct {
	Accounts   []string `json:"accounts"`
	Account    string   `json:"account"`
	Target     string   `json:"target"`
	Date       string   `json:"date"`
	Configured bool     `json:"configured"`
	Rows       []Row    `json:"rows"`
}

func ClearGuestSample(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, "DELETE FROM pmcc_position_days WHERE account='DEMO'")
	return err
}

var ErrAccount = errors.New("无权查看此账户")

// LatestTx reads only the selected account. Validate both keys before using the payload.
func LatestTx(ctx context.Context, tx *sql.Tx, account, target string) (Snapshot, error) {
	var day Snapshot
	var date string
	var raw []byte
	err := tx.QueryRowContext(ctx, `SELECT report_date,payload FROM pmcc_position_days WHERE account=? AND report_date<=? ORDER BY report_date DESC LIMIT 1`, account, target).Scan(&date, &raw)
	if err != nil {
		return day, err
	}
	if json.Unmarshal(raw, &day) != nil || day.Account != account || day.Date != date {
		return Snapshot{}, errors.New("持仓快照无效")
	}
	return day, nil
}

type SnapshotDate struct{ Account, Date string }

// LatestDates preserves account ordering without decoding or pricing positions.
func LatestDates(ctx context.Context, tx *sql.Tx, target string) ([]SnapshotDate, error) {
	rows, err := tx.QueryContext(ctx, `SELECT account,MAX(report_date) FROM pmcc_position_days
		WHERE report_date<=? GROUP BY account ORDER BY account`, target)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var result []SnapshotDate
	for rows.Next() {
		var d SnapshotDate
		if err := rows.Scan(&d.Account, &d.Date); err != nil {
			return nil, err
		}
		result = append(result, d)
	}
	return result, rows.Err()
}

func (report *Report) Populate(day Snapshot, facts map[string]*ContractFacts) {
	report.Date = day.Date
	for id, p := range day.Positions {
		if p.Quantity != 0 {
			report.Rows = append(report.Rows, NewRow(id, day.Date, p, facts[id]))
		}
	}
}
