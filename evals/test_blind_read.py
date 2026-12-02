"""Offline checks of packaging and ballot validation. All ballots here are scripted."""
import contextlib
import copy
import io
import json
from pathlib import Path
import tempfile
from types import SimpleNamespace
import unittest

import blind_read as blind


class ReadingPackets(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.story = ["钟楼停了。", "售票员说钟楼昨天还在走。"]
        runs = []
        for arm in blind.ARMS:
            folder = self.root / arm
            (folder / "chapters").mkdir(parents=True)
            for i, text in enumerate(self.story, 1):
                if arm == "variant" and i == 2:
                    text += "一个人重上了发条。"
                (folder / "chapters" / f"{i:02}.md").write_text(text, encoding="utf-8")
            runs.append({"arm": arm, "repeat": 1, "result": {"outcome": "PASS", "dir": str(folder),
                         "metrics": {"completed_chapters": 2, "usage": {"usage_recorded": True, "input": 17, "output": 9}}}})
        self.suite = {"mode": "ab", "shared_prefix_chapters": 1, "cases": [{"case_id": "fixture", "runs": runs}]}
        self.report = self.root / "report.json"
        blind.write(self.report, self.suite)
        self.out = self.root / "packets"

    def build(self, **overrides):
        opts = dict(report=self.report, out=self.out, compare=None, seed=41, prefix_chapters=None)
        opts.update(overrides)
        with contextlib.redirect_stdout(io.StringIO()):
            blind.prepare(SimpleNamespace(**opts))

    def test_reversed_balanced_votes_and_literal_citations(self):
        self.build()
        ballots = []
        for group in ("I", "II"):
            f = self.out / group / "ballot.json"
            ballot = blind.read(f)
            ballot["reader"] = "test-" + group
            for row in ballot["pairs"]:
                row.update(dict.fromkeys(blind.DIMENSIONS, "left"))
                row["conflicts"] = {"left": [{"chapter": 1, "quote": self.story[0]},
                                             {"chapter": 2, "quote": self.story[1]}], "right": []}
                row["conflicts"]["left"] = [row["conflicts"]["left"]]
            blind.write(f, ballot)
            ballots.append(f)
        self.assertEqual((self.out/"I/001-left.md").read_bytes(), (self.out/"II/001-right.md").read_bytes())
        args = SimpleNamespace(key=self.out/"organizer.json", ballots=ballots)
        with contextlib.redirect_stdout(io.StringIO()) as captured:
            blind.score(args)
        result = json.loads(captured.getvalue())
        self.assertEqual(result["votes"]["overall"], {"baseline": 1, "variant": 1, "tie": 0})
        self.assertEqual(result["baseline"]["reader_confirmed_conflicts"], 1)
        self.assertEqual(result["variant"]["input_plus_output_tokens_per_chapter"], 26)
        ballot = blind.read(ballots[0])
        ballot["pairs"][0]["conflicts"]["left"][0][1]["quote"] = "捏造的引文"
        blind.write(ballots[0], ballot)
        with self.assertRaisesRegex(ValueError, "未匹配或不唯一"):
            blind.score(args)

    def test_uses_two_existing_reports_and_checks_frozen_prefix(self):
        for i, arm in enumerate(blind.ARMS):
            suite = copy.deepcopy(self.suite)
            suite.pop("shared_prefix_chapters")
            suite["mode"] = "single"
            runs = suite["cases"][0]["runs"]
            runs[i]["arm"] = "single"
            suite["cases"][0]["runs"] = [runs[i]]
            blind.write(self.root/(arm+".json"), suite)
        self.build(report=self.root/"baseline.json", compare=self.root/"variant.json", prefix_chapters=1)
        with self.assertRaisesRegex(ValueError, "前文不一致"):
            (self.root/"variant/chapters/01.md").write_text("另一个开头", encoding="utf-8")
            self.build(report=self.root/"baseline.json", compare=self.root/"variant.json", prefix_chapters=1, out=self.root/"other")
        self.assertFalse((self.root/"other").exists())
