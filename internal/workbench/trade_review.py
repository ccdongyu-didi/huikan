"""Offline adapter for QuantSkills trade-review 4c274da, closed options only."""
import json
import sys

sys.path.insert(0, "data/devtools/trade-review/skill-trade-review/scripts")
import pandas as pd
import review

df = pd.DataFrame(json.load(sys.stdin))
df["status"] = "closed"
df["asset_type"] = "option"
df["unrealized_pnl"] = 0.0
summary = review._compute_summary(df)
attr = review._compute_attribution(df)
hits = review.detect_patterns(df, summary, attr, None)

print("QuantSkills · 已平仓期权（USD）")
print("共 {n_closed} 笔，盈利 {n_winning_closed} 笔，胜率 {win_rate_closed:.2%}，净盈亏 {realized_pnl:+.2f}".format(**summary))
print("平均盈利 {avg_win:.2f}，平均亏损 {avg_loss:.2f}".format(**summary))
for key, label in [("by_direction", "开仓方向"), ("by_variety", "标的")]:
    groups = sorted(attr[key].items(), key=lambda x: -abs(x[1]["realized"]))
    print(label + ("（按净盈亏绝对值列前 10）" if len(groups) > 10 else ""))
    for name, stats in groups[:10]:
        print(f"- {name} · {stats['n_closed']} 笔 · {stats['realized']:+.2f}")

for hit in hits:
    if hit["tag"] == "low_winrate":
        print("胜率低于 35%（至少 5 笔）。结合平均盈亏核对入场记录。")
    elif hit["tag"] == "variety_concentration" and len(attr["by_variety"]) > 1:
        print(hit["evidence"] + "（分母为各标的净盈亏绝对值之和）。请核对少数交易的影响。")
    elif hit["tag"] == "direction_concentration" and len(attr["by_direction"]) > 1 and summary["realized_pnl"] < 0:
        print(hit["pattern"] + "。请对照两方向的样本数和盈亏，注意正负抵消。")
print("仅统计筛选范围内的平仓，未分析行情或持仓。模式提示不代表交易原因。")
