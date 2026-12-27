import os
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch
import research as app
from runner import execute, image_id, summarize
from snapshot import fixture, prepare, duckdb


class TestResearch(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory(dir=app.DATA)
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.src = self.root / "src"
        self.folder = self.root / "data"
        fixture(self.src, True)

    def replace(self, sql):
        with duckdb.connect() as db:
            path = self.src / "trades.parquet"
            db.read_parquet(str(path)).create_view("t")
            db.execute("create table edited as " + sql)
            path.unlink()
            db.table("edited").write_parquet(str(path))

    def test_duplicate(self):
        self.replace("select * from t union all select * from t")
        with self.assertRaises(ValueError):
            prepare(self.src, self.folder)

    def test_missing(self):
        self.replace("select * exclude(ts) from t")
        with self.assertRaises(ValueError):
            prepare(self.src, self.folder)

    def test_split_and_fee(self):
        self.replace("""select * replace (timestamptz '2024-03-04 01:00:00+00' as ts),
          'memo' note, ref::int//2 order_id, ref::int//2 close_group,
          case when ref='0' then null else 1 end fee, 4 net_pnl from t""")
        meta = prepare(self.src, self.folder)["tables"]["trades"]
        self.assertEqual(meta["first"], "2024-03-03")
        self.assertNotIn("note", meta["columns"])
        self.assertEqual((meta["orders"], meta["eligible_closes"]), (100, 99))
        from quality import facts

        _, overview = facts(self.folder, {})
        self.assertEqual(overview[0]["net"], 396)
        self.assertEqual(overview[0]["excluded"], 101)

    def test_output(self):
        refs = set("abcdef")
        self.assertEqual(summarize([{}, dict.fromkeys(refs, 3)], refs), [None, [6, 3]])
        for groups in [[{"outside": 1}], [{"a": "memo"}], [{"a": float("nan")}], "raw"]:
            with self.assertRaises(ValueError):
                summarize(groups, refs)

    def test_scope(self):
        (self.src / "nav.parquet").symlink_to(self.src / "trades.parquet")
        with self.assertRaises(ValueError):
            prepare(self.src, self.folder)

    @patch("research.image_id", side_effect=AssertionError)
    def test_decline(self, _):
        with (
            patch.object(app, "DATA", self.root),
            patch("sys.argv", ["cmd", "--snapshot", str(self.src), "goal"]),
            patch("builtins.input", return_value="n"),
        ):
            app.main()

    def test_stops(self):
        for error in (KeyboardInterrupt(), app.BudgetExpired()):
            with (
                patch.object(app, "DATA", self.root),
                patch(
                    "sys.argv",
                    ["cmd", "--snapshot", str(self.src), "goal", "--confirm"],
                ),
                patch("research.image_id", return_value="fake"),
                patch("research.research", side_effect=error),
            ):
                self.assertEqual(app.main(), 1)
        for path in self.root.glob("research-runs/*/manifest.json"):
            self.assertIn("未完成", app.load(path)["status"])

    def test_replay_modified(self):
        prepare(self.src, self.folder)
        app.save(self.root / "manifest.json", dict(completed={"1": "abc"}, hashes={}))
        with self.assertRaisesRegex(ValueError, "版本"):
            app.replay(self.root)

    def test_missing_docker(self):
        with patch("runner.subprocess.Popen", side_effect=FileNotFoundError):
            with self.assertRaises(FileNotFoundError):
                execute(self.folder, "unused", "print(1)")

    @unittest.skipUnless(os.getenv("TEST_DOCKER"), "requires Docker")
    def test_isolation(self):
        prepare(self.src, self.folder)
        image = image_id()
        for code in [
            "open('/data/trades.parquet','w')",
            "import socket; socket.create_connection(('192.0.2.1',80),1)",
            "open('/data/deepseek.key')",
            "print('x'*1100000)",
        ]:
            with self.assertRaises(ValueError):
                execute(self.folder, image, code + ";print(1)")
        with self.assertRaises(TimeoutError):
            execute(self.folder, image, "while True: pass", 2)
