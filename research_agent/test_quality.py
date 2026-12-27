import json
from datetime import date
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch
import research
from period import resolve
from quality import facts, evaluate, Guard, validate
from snapshot import fixture, prepare


class Quality(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        fixture(self.root / "input", True)

    def test_period(self):
        for anchor, goal, start, end in research.load(
            Path(__file__).with_name("period_cases.json")
        ):
            day = date.fromisoformat(anchor)
            p = resolve(goal, today=day)
            self.assertEqual((p["start"], p["end"]), (start, end))
            self.assertTrue(resolve(goal, "2020-01-01", end, today=day)["conflict"])
            self.assertEqual(
                resolve(goal, "2020-01-01", end, "picker", day)["start"], "2020-01-01"
            )
        period = resolve("2024-01-08至2024-01-09")
        meta = prepare(self.root / "input", self.root / "data", period)
        self.assertEqual(meta["tables"]["trades"]["rows"], 2)
        with self.assertRaises(ValueError):
            facts(self.root / "data", {"end": "2024-01-08"})

    def test_methods(self):
        from quality import methods

        cards = methods({"trades": {"columns": ["ref", "symbol", "ts"]}})
        self.assertIn("移仓", cards["pmcc"])
        self.assertIn("单腿盈利不能证明组合获利", cards["coverage_positions"])
        self.assertIn("缺少行情", cards["coverage_market"])
        self.assertNotIn("pnl", cards)

    def test_stats(self):
        rows = {
            str(i): dict(qty=i, currency="EUR" if i else "USD", fee=1)
            for i in range(20)
        }
        guard = Guard(rows)
        plan = {"groups": ["weekday", "weekend"], "metric": "qty"}
        output = {"weekend": [], "weekday": list(rows)[:10]}
        _, stats, public = evaluate(plan, output, rows, guard)
        self.assertEqual(
            (stats[0]["median"], stats[0]["p25"], stats[0]["share"]), (4.5, 2.25, 0.5)
        )
        self.assertIsNone(public["weekend"])
        self.assertFalse(guard.allow(set(list(rows)[:9])))
        exp = {"2": dict(stats=stats, public=public)}
        claim = dict(experiment=2, group="weekday", stat="mean", text="待验证")
        self.assertIn("4.5", validate(claim, exp))
        for change in [
            dict(unit="USD"),
            dict(rank=2),
            dict(text="最高"),
            dict(text="999"),
            dict(experiment=1),
        ]:
            with self.assertRaises((KeyError, ValueError)):
                validate(dict(claim, **change), exp)
        for bad in [
            {"leak": []},
            dict(output, weekend=["unknown"]),
            dict(output, weekday=["0", "0"]),
        ]:
            with self.assertRaises(ValueError):
                evaluate(plan, bad, rows, guard)
        with self.assertRaises(ValueError):
            evaluate(dict(plan, metric="fee"), output, rows, guard)
        self.assertIsNone(
            evaluate(dict(plan, metric="net_pnl"), output, rows, guard)[1][0]["share"]
        )

    def run_model(self, verdict, limit):
        m = prepare(self.root / "input", self.root / "data")
        m.update(
            goal="研究",
            mode="test",
            limit=limit,
            experiments=5,
            attempts=0,
            calls=0,
            tokens=0,
            completed={},
            image="test",
            model="test",
        )

        def model(messages, _):
            if messages[0]["content"].startswith("独立审稿"):
                self.assertEqual(len(messages), 2)
                self.assertNotIn("PRIVATE_CODE", str(messages))
                return json.dumps(dict(decision=verdict, reason="复查")), 1
            if messages[-1]["content"].startswith("收尾"):
                return json.dumps(
                    dict(
                        claims=[dict(key="E1G1", stat="mean", text="证据不足")],
                        limits="未观察持仓",
                    )
                ), 1
            return json.dumps(
                dict(
                    groups=["sample"],
                    metric="qty",
                    why="反例",
                    cards=["statistics"],
                    hypotheses=["a", "b"],
                )
            ) + "\n```python\nPRIVATE_CODE\n```", 1

        def sandbox(*_):
            return dict(sample=[str(j) for j in range(m["attempts"] * 10)])

        with patch.object(research, "execute", sandbox):
            research.research(self.root, m, model)
        self.assertLessEqual(m["calls"], limit)
        return m

    def test_dynamic(self):
        m = self.run_model("通过", 6)
        self.assertEqual(
            (len(m["completed"]), m["review"], m["status"]), (4, "通过", "完成")
        )
        self.assertIn("实验 1", (self.root / "report.md").read_text())

    def test_downgrade(self):
        m = self.run_model("降级", 4)
        e = research.load(self.root / "evidence.json")
        self.assertEqual(m["review"], "降级")
        self.assertFalse(e["accepted"])
        self.assertTrue(e["observations"])
        self.assertNotIn("证据不足", e["observations"][0])

    def test_rejection(self):
        self.run_model("驳回", 4)
        e = research.load(self.root / "evidence.json")
        self.assertFalse(e["observations"] or e["accepted"])

    def test_budget(self):
        m = self.run_model("补验", 4)
        self.assertIn("部分完成", m["status"])
        self.assertFalse(research.load(self.root / "evidence.json")["accepted"])
