package workbench

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"

	"huikan/internal/calendar"
	"huikan/internal/ingestion"
	"huikan/internal/ledger"
	"huikan/internal/query"
	"huikan/internal/tradeapp"
)

func (s *service) trading() tradeapp.Service {
	return tradeapp.Service{DB: s.db, Read: s.reviewItems, Ungrouped: query.UngroupedExits}
}

func (s *service) reviewItems(ctx context.Context, tx *sql.Tx, date string, refs, rows []string, mode tradeapp.ReadMode) (map[string]*tradeapp.Item, error) {
	data, err := query.ReviewClosings(ctx, tx, date, refs, rows)
	if err != nil {
		return nil, err
	}
	out := make(map[string]*tradeapp.Item, len(data))
	for key, c := range data {
		out[key] = &tradeapp.Item{ReviewClosing: c}
	}
	if mode == tradeapp.BeforeWrite || len(data) == 0 {
		return out, nil
	}
	evidence, err := ingestion.ReviewDates(ctx, tx, data)
	if err != nil {
		return nil, err
	}
	type contractKey struct{ account, contract, side string }
	candidates := make(map[contractKey][]string)
	for ref, d := range evidence {
		i := out[ref]
		i.Source, i.ArchiveDate, i.Time, i.Evidence = d.Source, d.ArchiveDate, d.Time, d.Stamp
		if mode == tradeapp.WithCycles && i.Date == date && d.Source == "broker_verified" && !i.Conflict {
			if i.NetPnL == nil {
				i.Reason = "合约资料不完整"
				continue
			}
			k := contractKey{i.Account, d.Contract, i.Side}
			candidates[k] = append(candidates[k], ref)
		}
		switch d.Source {
		case "manual":
			i.Reason = "手工 · 未绑定账户"
		case "unmapped":
			i.Reason = "缺少券商账户归属"
		case "report_fallback":
			i.Reason = "按报表时间，请核对日期后手动整理"
		case "ledger_only":
			i.Reason = "仅有账本日期，请核对后手动整理"
		case "conflict":
			i.Reason = "归档或批次与账本不一致"
		case "backfill_active":
			i.Reason = "成交回填尚未核实"
		}
	}
	if mode == tradeapp.WithCycles {
		marks, err := query.OriginalReviews(ctx, tx, date)
		if err != nil {
			return nil, err
		}
		for ref, m := range marks {
			if i := out[ref]; i != nil {
				i.Note, i.Rating = m.ReviewNote, m.Rating
				if err := json.Unmarshal(m.Tags, &i.Tags); err != nil {
					return nil, err
				}
			}
		}
	}
	target := calendar.CompletedSession(s.currentTime())
	for k, list := range candidates {
		sort.Strings(list)
		// The contract history includes assigned and hidden closings.
		if len(list) == 1 {
			out[list[0]].Reason = "同日没有其他符合条件的同合约平仓"
			continue
		}
		first := out[list[0]]
		read := func(ctx context.Context, tx *sql.Tx, anchor ledger.ChainLot, target string) (ledger.ChainArchive, error) {
			return ingestion.ReadReviewArchive(ctx, tx, anchor, target, evidence[first.Ref])
		}
		in, err := query.ChainFactsTx(ctx, tx, first.Lots[0].ID, false, target, read)
		if errors.Is(err, query.ErrChainChanged) {
			for _, ref := range list {
				out[ref].Reason = "合约资料不完整"
			}
			continue
		}
		if err != nil {
			return nil, err
		}
		if in.Archive.Issue == "" && in.Archive.Contract != k.contract {
			in.Archive.Issue = "LEDGER_MISMATCH"
		}
		cycles := ledger.ReviewCycles(in, list)
		for _, ref := range list {
			v := cycles[ref]
			i := out[ref]
			i.Cycle, i.Proof, i.Status, i.Through = v.Key, v.Proof, v.Status, v.Through
			if v.Key == "" {
				i.Reason = cycleProblem(v.Issue)
			}
		}
	}
	return out, nil
}

func cycleProblem(issue string) string {
	switch issue {
	case "ORDER_UNKNOWN":
		return "同秒成交先后无法核实"
	case "SNAPSHOT_CONFLICT":
		return "持仓快照与成交不一致"
	case "UNKNOWN_BASELINE":
		return "缺少可核实持仓的快照"
	case "GAP", "NO_ARCHIVE", "BACKFILL_ACTIVE":
		return "成交归档覆盖不完整"
	default:
		return "开仓或配对依据不足"
	}
}
