package agent

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"huikan/internal/calendar"
	"huikan/internal/positions"
	"huikan/internal/query"
)

// Match complete requests only. Never discard explicit dates or contract filters.
var snapshotQuestion = regexp.MustCompile(`^(?:请|帮我|查看|查询|看看|显示|我的|请问)*(当前持仓|日终持仓|持仓情况|持仓明细|持仓|风险概览|账户风险|风险数据|风险缺口|当前回撤|账户回撤)(?:有哪些|是多少|如何|怎么样)?[？?。]?$`)

func (s *Service) agentSnapshot(ctx context.Context, in Input, kind string) (Reply, error) {
	target := calendar.CompletedSession(time.Now())
	out := Reply{Trace: "本地查询"}
	if strings.Contains(kind, "持仓") {
		report, err := s.queries.Positions(ctx, in.Account, target)
		if errors.Is(err, positions.ErrAccount) {
			return out, err
		}
		if err != nil {
			return out, errors.New("读取日终持仓失败，请重试")
		}
		out.Account = report.Account
		out.Text = positionSummary(report)
		return out, nil
	}
	report, err := s.queries.Risk(ctx, in.Account, in.Currency, target)
	if errors.Is(err, query.ErrAccount) {
		return out, err
	}
	if err != nil {
		return out, errors.New("暂时无法读取风险数据")
	}
	if report.Account != nil {
		out.Account = report.Account.ID
	}
	out.Text = riskSummary(report)
	return out, nil
}

func positionSummary(r positions.Report) string {
	if r.Account == "" {
		return "目标日 " + r.Target + "，暂无持仓账户。"
	}
	header := fmt.Sprintf("账户 %s · 目标日 %s", r.Account, r.Target)
	if r.Date == "" {
		return header + "，缺少持仓快照。"
	}
	header += " · 报表日 " + r.Date
	if r.Date != r.Target {
		header += "（目标日快照缺失）"
	}
	if len(r.Rows) == 0 {
		return header + "，报表日空仓。"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s · 共 %d 个合约", header, len(r.Rows))
	for _, row := range r.Rows[:min(12, len(r.Rows))] {
		label := fmt.Sprintf("%s %s %g %s", row.Symbol, row.Expiry, row.Strike, row.PutCall)
		if row.Symbol == "" || row.Expiry == "" || row.Strike == 0 || row.PutCall == "" {
			label = "合约 " + row.ID
		}
		fmt.Fprintf(&b, "\n- %s · %g 张", label, row.Quantity)
		if row.PnL != nil {
			fmt.Fprintf(&b, " · 浮盈亏 %.2f USD（%s）", *row.PnL, row.Source)
		} else {
			b.WriteString(" · 浮盈亏待核对")
		}
		if row.Issue != "" {
			b.WriteString(" · " + row.Issue)
		}
	}
	if len(r.Rows) > 12 {
		b.WriteString("\n仅列前 12 个合约，完整列表见交易记录中的当前持仓。")
	}
	return b.String()
}

func riskSummary(r query.RiskReport) string {
	if r.Account == nil {
		return "目标日 " + r.TargetDate + "，暂无风险账户。"
	}
	date := func(d string) string {
		if d == "" {
			return "缺失"
		}
		return d
	}
	var b strings.Builder
	fmt.Fprintf(&b, "账户 %s · %s · 目标日 %s\n\n净值日 %s · 持仓日 %s", r.Account.ID, r.Account.Currency, r.TargetDate, date(r.Account.NAVDate), date(r.SnapshotDate))
	if r.Drawdown != nil {
		fmt.Fprintf(&b, "\n\n金额回撤 %.2f %s · 截至 %s", *r.Drawdown, r.Account.Currency, r.Adjusted[len(r.Adjusted)-1].Date)
	} else {
		b.WriteString("\n\n金额回撤待核对")
	}
	labels := map[string]string{"positions": "持仓", "nav": "净值", "cash": "资金流"}
	for _, gap := range r.DataGaps {
		fmt.Fprintf(&b, "\n- %s缺口 · 目标 %s · 已覆盖至 %s", labels[gap.Kind], gap.Target, date(gap.Through))
	}
	return b.String()
}
