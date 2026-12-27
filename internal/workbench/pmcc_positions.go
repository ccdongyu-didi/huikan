package workbench

import (
	"context"
	"database/sql"
	"encoding/json"

	"huikan/internal/ingestion"
	"huikan/internal/positions"
)

type pmccPosition = positions.Position

type pmccPositionDay = positions.Snapshot

type pmccSettlement = ingestion.Settlement

func readPMCCSettlements(ctx context.Context, tx *sql.Tx) ([]pmccSettlement, error) {
	rows, err := tx.QueryContext(ctx, `SELECT payload FROM pmcc_settlements`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var events []pmccSettlement
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var event pmccSettlement
		if err := json.Unmarshal(raw, &event); err != nil {
			return nil, err
		}
		events = append(events, event)
	}
	return events, rows.Err()
}
