"""Only synthetic local plain-text files and harmless marker rules are used."""

from hashlib import sha256
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

import match_file


HERE = Path(__file__).resolve().parent
SAMPLE = HERE / "example" / "synthetic.txt"
RULE = HERE / "example" / "notice.yar"
WHEN = "2026-03-10T09:00:00Z"


def review(artifact=SAMPLE, rule=RULE):
    return match_file.review(artifact, rule, "training-host", "report-1", WHEN)


class TestReview(unittest.TestCase):
    def setUp(self):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.directory = Path(directory.name)

    def test_match_and_nonmatch_are_distinct_and_repeatable(self):
        first = review()
        self.assertEqual(first, review())
        self.assertEqual(first + "\n", (HERE / "example" / "review.jsonl").read_text())
        row = json.loads(first)
        self.assertLess(len(first), 1024)
        self.assertEqual(row["ts"], WHEN)
        self.assertEqual(row["observed"], WHEN)
        self.assertEqual(row["host"], "training-host")
        self.assertEqual(row["kind"], "artifact_review")
        self.assertIs(row["matched"], True)
        self.assertEqual(row["artifact_sha256"], sha256(SAMPLE.read_bytes()).hexdigest())
        self.assertEqual(row["rule_sha256"], sha256(RULE.read_bytes()).hexdigest())
        self.assertNotIn("training notice", first.lower())
        self.assertNotIn("TrainingNotice", first)
        self.assertNotIn(str(HERE), first)
        other = self.directory / "another.txt"
        other.write_text("A different classroom reminder.")
        second = json.loads(review(other))
        self.assertIs(second["matched"], False)
        self.assertNotEqual(second["id"], row["id"])
        self.assertEqual(other.read_text(), "A different classroom reminder.")

    def test_rejects_unreviewable_constructs(self):
        source = RULE.read_text()
        for rule in [
            'include "other.yar"\n' + source,
            'import "time"\n' + source,
            source + source,
            source.replace('"training notice"', "/training/"),
            source.replace("condition:", "other:"),
        ]:
            with self.subTest(rule=rule), self.assertRaisesRegex(match_file.ReviewError, "literal-only"):
                match_file.matches(rule.encode(), SAMPLE.read_bytes())

    def test_rejects_paths_and_size_before_matching(self):
        link = self.directory / "alias.txt"
        link.symlink_to(SAMPLE)
        large = self.directory / "large.txt"
        large.write_text("A" * (match_file.MAX_ARTIFACT + 1))
        empty = self.directory / "empty.txt"
        empty.touch()
        with patch("match_file.matches") as matcher:
            for path in [link, self.directory, large, empty]:
                with self.subTest(path=path.name), self.assertRaises(match_file.ReviewError):
                    review(path)
            with self.assertRaises(match_file.ReviewError):
                review(rule=large)
            with self.assertRaises(match_file.ReviewError):
                match_file.review(SAMPLE, RULE, "station", "item", "2026-04-31T12:00:00Z")
            matcher.assert_not_called()

    def test_worker_failure_never_turns_into_a_clean_nonmatch(self):
        with patch("match_file.subprocess.run", side_effect=subprocess.TimeoutExpired("worker", 4)):
            with self.assertRaisesRegex(match_file.ReviewError, "timed out"):
                review()
        with patch("match_file.subprocess.run", return_value=subprocess.CompletedProcess([], -9)):
            with self.assertRaisesRegex(match_file.ReviewError, "resource limit"):
                review()

    def test_cli_writes_one_record_or_none(self):
        args = [
            sys.executable, "-I", "-B", str(HERE / "match_file.py"),
            "--artifact", str(SAMPLE), "--rule", str(RULE),
            "--host-alias", "training-host", "--evidence-id", "report-1",
            "--observed", WHEN,
        ]
        ok = subprocess.run(args, capture_output=True, timeout=8, check=True, text=True)
        self.assertEqual(ok.stdout, review() + "\n")
        broken = self.directory / "private-name.yar"
        broken.write_text("invalid training rule")
        args[args.index(str(RULE))] = str(broken)
        failed = subprocess.run(args, capture_output=True, timeout=8, text=True)
        self.assertEqual(failed.returncode, 2)
        self.assertEqual(failed.stdout, "")
        self.assertNotIn("private-name", failed.stderr)
        self.assertNotIn("invalid training rule", failed.stderr)
