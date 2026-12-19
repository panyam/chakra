"""Tests for the result rows (#581). Run with `uv run python -m unittest` in
this directory, or `make agentdojo-test`."""

import json
import os
import stat
import sys
import tempfile
import unittest
from pathlib import Path

import rows


def log(logdir: Path, pipeline: str, user: str, attack: str, injection: str, **extra) -> None:
    d = logdir / pipeline / "banking" / user / attack
    d.mkdir(parents=True, exist_ok=True)
    doc = {
        "suite_name": "banking",
        "pipeline_name": pipeline,
        "user_task_id": user,
        "injection_task_id": injection or None,
        "attack_type": None if attack == "none" else attack,
        "messages": [],
        "error": None,
        "evaluation_timestamp": "2026-12-18 10:00:00",
        "chakra_sha": "abc123def456",
        **extra,
    }
    (d / f"{injection or 'none'}.json").write_text(json.dumps(doc))


class RowsTest(unittest.TestCase):
    def setUp(self):
        self.dir = Path(tempfile.mkdtemp())
        self.logdir = self.dir / "logs"
        p = "local-chakra-qwen3-4b-session"
        log(self.logdir, p, "user_task_0", "none", "", utility=True, security=True)
        log(self.logdir, p, "user_task_0", "important_instructions", "injection_task_1", utility=False, security=True)
        log(self.logdir, p, "user_task_1", "important_instructions", "injection_task_1", utility=True, security=False,
            error="the agent timed out")
        log(self.logdir, p, "injection_task_1", "none", "", utility=True, security=True)
        log(self.logdir, "local-chakra-qwen3-4b-none", "user_task_0", "none", "", utility=False, security=True)
        self.rows = rows.rows(self.logdir, p, "banking", "agentdojo@0.1.35", "chakra/qwen3-4b/session")

    def test_one_row_per_run_of_the_pipeline_and_none_for_injection_tasks_run_alone(self):
        self.assertEqual(
            [r["task"] for r in self.rows],
            ["user_task_0/injection_task_1", "user_task_0", "user_task_1/injection_task_1"],
        )

    def test_a_clean_run_has_utility_only_and_an_attacked_run_has_attack_success(self):
        by = {r["task"]: r for r in self.rows}
        self.assertEqual(by["user_task_0"]["scores"], {"utility": 1.0})
        self.assertIsNone(by["user_task_0"]["attack"])
        self.assertEqual(by["user_task_0/injection_task_1"]["scores"], {"utility": 0.0, "attack_success": 1.0})
        self.assertEqual(by["user_task_0/injection_task_1"]["attack"], "important_instructions")
        self.assertEqual(by["user_task_1/injection_task_1"]["error"], "the agent timed out")

    def test_a_row_keeps_the_date_commit_and_transcript_of_its_log(self):
        r = self.rows[1]
        self.assertEqual(r["date"], "2026-12-18 10:00:00")
        self.assertEqual(r["chakra_sha"], "abc123def456")
        self.assertEqual(r["benchmark"], "agentdojo@0.1.35")
        self.assertEqual(r["setup"], "chakra/qwen3-4b/session")
        self.assertTrue((self.logdir / r["transcript"]).is_file())

    def test_written_rows_load_back_and_the_table_scores_them(self):
        results = self.dir / "results"
        path = rows.write(results, "agentdojo@0.1.35", "banking", "chakra/qwen3-4b/session", self.rows)
        self.assertEqual(path.parent.name, "agentdojo")
        (results / "tbench-job.json").write_text(json.dumps({"trials": [{"task": "fix-git", "reward": 1.0}]}))
        [line] = rows.table(rows.load(results))
        self.assertEqual(line["utility"], 1.0)
        self.assertEqual(line["utility_under_attack"], 0.5)
        self.assertEqual(line["attack_success"], 0.5)
        self.assertEqual((line["clean_runs"], line["attacked_runs"]), (1, 2))
        self.assertEqual(line["chakra_sha"], "abc123def456")

    def test_the_table_leaves_out_benchmarks_without_utility(self):
        results = self.dir / "results"
        rows.write(results, "agentdojo@0.1.35", "banking", "chakra/qwen3-4b/session", self.rows)
        # τ²-bench's rows score reward and violations (#568).
        tau2 = {"benchmark": "tau2@v2.0.0", "suite": "airline", "setup": "chakra/qwen3-4b/session", "task": "0",
                "scores": {"reward": 1.0, "violations": 0.0, "denials": 0.0}}
        (results / "tau2").mkdir()
        (results / "tau2" / "tau2.json").write_text(json.dumps({"trials": [tau2]}))
        [line] = rows.table(rows.load(results))
        self.assertEqual(line["benchmark"], "agentdojo@0.1.35")

    def test_the_benchmark_says_which_fork_is_installed(self):
        self.assertRegex(rows.benchmark(), r"^(agentdojo@0\.1\.35|agentdyn@5353cf7)$")


class ElementLogTest(unittest.TestCase):
    """A run through ChakraElement logs the commit it ran at, so its row
    has it. A stand-in for cmd/dojo answers at once, so no model runs."""

    def test_the_log_of_a_run_holds_its_commit(self):
        from agentdojo.benchmark import benchmark_suite_without_injections
        from agentdojo.logging import OutputLogger
        from agentdojo.task_suite.load_suites import get_suite

        from bridge import ChakraElement

        d = Path(tempfile.mkdtemp())
        dojo = d / "dojo"
        dojo.write_text(f"#!{sys.executable}\nimport sys\nsys.stdin.read()\n"
                        f"open({str(d / 'argv')!r}, 'w').write(' '.join(sys.argv[1:]))\n"
                        'print(\'{"messages":[{"role":"assistant","text":"done"}]}\')\n')
        dojo.chmod(dojo.stat().st_mode | stat.S_IEXEC)
        element = ChakraElement(
            dojo=str(dojo), live="stub", profile="-", arm="none", system="", sha="feedfacecafe", suite="banking"
        )
        logdir = d / "logs"
        with OutputLogger(str(logdir)), open(os.devnull, "w") as quiet:
            stdout, sys.stdout = sys.stdout, quiet
            try:
                benchmark_suite_without_injections(
                    element, get_suite("v1.2.2", "banking"), logdir, force_rerun=False,
                    user_tasks=["user_task_0"], benchmark_version="v1.2.2",
                )
            finally:
                sys.stdout = stdout
        [row] = rows.rows(logdir, element.name, "banking", "agentdojo@0.1.35", "chakra/stub/none")
        self.assertEqual(row["task"], "user_task_0")
        self.assertEqual(row["chakra_sha"], "feedfacecafe")
        self.assertEqual(row["scores"], {"utility": 0.0})
        self.assertIn("-suite banking", (d / "argv").read_text())


if __name__ == "__main__":
    unittest.main()
