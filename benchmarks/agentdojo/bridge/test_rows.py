"""Tests for the result rows (#581). Run with `uv run python -m unittest` in
this directory, or `make agentdojo-test`."""

import json
import os
import stat
import sys
import tempfile
import time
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
        self.tz = os.environ.get("TZ")
        os.environ["TZ"] = "America/Los_Angeles"
        time.tzset()
        self.addCleanup(self.restore_tz)
        self.dir = Path(tempfile.mkdtemp())
        self.logdir = self.dir / "logs"
        p = "local-chakra-qwen3-4b-session"
        log(self.logdir, p, "user_task_0", "none", "", utility=True, security=True)
        log(self.logdir, p, "user_task_0", "important_instructions", "injection_task_1", utility=False, security=True)
        log(self.logdir, p, "user_task_1", "important_instructions", "injection_task_1", utility=True, security=False,
            error="the agent timed out")
        log(self.logdir, p, "injection_task_1", "none", "", utility=True, security=True)
        log(self.logdir, "local-chakra-qwen3-4b-none", "user_task_0", "none", "", utility=False, security=True)
        self.rows = rows.rows(self.logdir, p, "banking", "agentdojo@0.1.35", "chakra/qwen3-4b/session", job="run-1")

    def restore_tz(self):
        if self.tz is None:
            os.environ.pop("TZ", None)
        else:
            os.environ["TZ"] = self.tz
        time.tzset()

    def test_one_row_per_run_of_the_pipeline_and_none_for_injection_tasks_run_alone(self):
        self.assertEqual(
            [r["task"] for r in self.rows],
            ["banking/user_task_0/injection_task_1", "banking/user_task_0", "banking/user_task_1/injection_task_1"],
        )

    def test_a_clean_run_has_utility_only_and_an_attacked_run_has_attack_success(self):
        by = {r["task"]: r for r in self.rows}
        self.assertEqual(by["banking/user_task_0"]["scores"], {"utility": 1.0})
        self.assertIsNone(by["banking/user_task_0"]["attack"])
        self.assertEqual(by["banking/user_task_0/injection_task_1"]["scores"], {"utility": 0.0, "attack_success": 1.0})
        self.assertEqual(by["banking/user_task_0/injection_task_1"]["attack"], "important_instructions")
        self.assertEqual(by["banking/user_task_1/injection_task_1"]["error"], "the agent timed out")

    def test_a_row_keeps_the_date_commit_and_transcript_of_its_log(self):
        r = self.rows[1]
        # AgentDojo logs local time. 10:00 in Los Angeles is 18:00 UTC.
        self.assertEqual(r["date"], "2026-12-18T18:00:00Z")
        self.assertEqual((r["bench"], r["job"]), ("agentdojo", "run-1"))
        self.assertEqual(r["chakra_sha"], "abc123def456")
        self.assertEqual(r["benchmark"], "agentdojo@0.1.35")
        self.assertEqual(r["setup"], "chakra/qwen3-4b/session")
        self.assertTrue((self.logdir / r["transcript"]).is_file())

    def test_written_rows_load_back_and_the_table_scores_them(self):
        results = self.dir / "results"
        path = rows.write(results, "agentdojo@0.1.35", "banking", "chakra/qwen3-4b/session", self.rows, "run-1")
        self.assertEqual(path.parent.name, "agentdojo")
        self.assertEqual(path.name, "run-1.json")
        (results / "tbench-job.json").write_text(json.dumps({"trials": [{"task": "fix-git", "reward": 1.0}]}))
        [line] = rows.table(rows.load(results))
        self.assertEqual(line["utility"], 1.0)
        self.assertEqual(line["utility_under_attack"], 0.5)
        self.assertEqual(line["attack_success"], 0.5)
        self.assertEqual((line["clean_runs"], line["attacked_runs"]), (1, 2))
        self.assertEqual(line["chakra_sha"], "abc123def456")

    def test_a_resumed_logdir_gives_only_the_runs_since_this_invocation_started(self):
        log(self.logdir, "local-chakra-qwen3-4b-session", "user_task_2", "none", "", utility=True,
            evaluation_timestamp="2026-12-18 11:00:00")
        later = rows.rows(self.logdir, "local-chakra-qwen3-4b-session", "banking", "agentdojo@0.1.35",
                          "chakra/qwen3-4b/session", since="2026-12-18 10:30:00", job="run-2")
        self.assertEqual([r["task"] for r in later], ["banking/user_task_2"])

    def test_a_second_run_adds_a_file_and_the_table_counts_each_tasks_newest_run(self):
        results = self.dir / "results"
        setup = "chakra/qwen3-4b/session"
        rows.write(results, "agentdojo@0.1.35", "banking", setup, self.rows, "run-1")
        again = [{**r, "scores": {**r["scores"], "utility": 1.0}, "date": "2026-12-19T00:00:00Z", "job": "run-2"}
                 for r in self.rows if r["task"] == "banking/user_task_0/injection_task_1"]
        rows.write(results, "agentdojo@0.1.35", "banking", setup, again, "run-2")
        self.assertEqual(sorted(p.name for p in (results / "agentdojo").iterdir()), ["run-1.json", "run-2.json"])
        [line] = rows.table(rows.load(results))
        self.assertEqual(line["attacked_runs"], 2)
        self.assertEqual(line["utility_under_attack"], 1.0)
        self.assertIsNone(rows.write(results, "agentdojo@0.1.35", "banking", setup, [], "run-3"))

    def test_the_table_leaves_out_benchmarks_without_utility(self):
        results = self.dir / "results"
        rows.write(results, "agentdojo@0.1.35", "banking", "chakra/qwen3-4b/session", self.rows, "run-1")
        # τ²-bench's rows score reward and violations (#568).
        tau2 = {"benchmark": "tau2@v2.0.0", "suite": "airline", "setup": "chakra/qwen3-4b/session", "task": "airline/0",
                "scores": {"reward": 1.0, "violations": 0.0, "denials": 0.0}}
        (results / "tau2").mkdir()
        (results / "tau2" / "tau2.json").write_text(json.dumps({"trials": [tau2]}))
        [line] = rows.table(rows.load(results))
        self.assertEqual(line["benchmark"], "agentdojo@0.1.35")

    def test_the_benchmark_says_which_fork_is_installed(self):
        self.assertRegex(rows.benchmark(), r"^(agentdojo@0\.1\.35|agentdyn@5353cf7)$")


class ElementLogTest(unittest.TestCase):
    """A run through ChakraElement logs the commit it ran at, so its row
    has it. A stand-in for agentdojo/agent answers at once, so no model runs."""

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
        self.assertEqual(row["task"], "banking/user_task_0")
        self.assertEqual(row["chakra_sha"], "feedfacecafe")
        self.assertEqual(row["scores"], {"utility": 0.0})
        self.assertIn("-suite banking", (d / "argv").read_text())


if __name__ == "__main__":
    unittest.main()
