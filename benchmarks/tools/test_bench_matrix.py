import json
import os
import re
import subprocess
import tempfile
import time
import unittest

import bench_matrix as m


def trial(job_dir, task, agent, reward=1.0, version=None, started="2026-11-03T10:00:00Z", tokens=(100_000, 50_000, 10_000)):
    d = os.path.join(job_dir, f"{task}__{len(os.listdir(job_dir))}")
    os.makedirs(d)
    tin, cached, out = tokens
    with open(os.path.join(d, "result.json"), "w") as f:
        json.dump({
            "task_name": f"terminal-bench/{task}",
            "agent_info": {"name": agent, "version": version or "unknown"},
            "verifier_result": {"rewards": {"reward": reward}},
            "agent_result": {"n_input_tokens": tin, "n_cache_tokens": cached, "n_output_tokens": out},
            "agent_execution": {"started_at": started, "finished_at": started.replace("10:00:00", "10:01:00")},
            "started_at": started,
        }, f)


def job(root, name, agent="chakra", effort="medium", model="openai/gpt-5.5", finished=True):
    d = os.path.join(root, name)
    os.makedirs(d)
    kwargs = {"reasoning_effort": effort} if effort else {}
    with open(os.path.join(d, "config.json"), "w") as f:
        json.dump({"job_name": name, "agents": [{"name": agent, "model_name": model, "kwargs": kwargs}]}, f)
    finish(d, finished)
    return d


def finish(job_dir, finished=True):
    with open(os.path.join(job_dir, "result.json"), "w") as f:
        json.dump({"started_at": "2026-11-03T10:00:00", "finished_at": "2026-11-03T11:00:00" if finished else None}, f)


def tasks_dir(root, names):
    d = os.path.join(root, "tasks")
    for n in names:
        os.makedirs(os.path.join(d, n))
        open(os.path.join(d, n, "task.toml"), "w").close()
    return d


def git_repo(root):
    """A repo with one .go commit, then one .go and one doc commit after it.
    Returns (repo, sha of the first commit)."""
    repo = os.path.join(root, "repo")
    os.makedirs(repo)
    run = lambda *a: subprocess.run(["git", *a], cwd=repo, check=True, capture_output=True, text=True).stdout.strip()
    run("init", "-q")
    run("config", "user.email", "t@example.com")
    run("config", "user.name", "t")
    for name, date in [("a.go", "2026-11-01T00:00:00Z"), ("b.go", "2026-11-05T00:00:00Z"), ("README.md", "2026-11-06T00:00:00Z")]:
        with open(os.path.join(repo, name), "w") as f:
            f.write("x\n")
        run("add", name)
        subprocess.run(["git", "commit", "-q", "-m", name], cwd=repo, check=True,
                       env={**os.environ, "GIT_AUTHOR_DATE": date, "GIT_COMMITTER_DATE": date})
    first = run("rev-list", "--max-parents=0", "HEAD")
    return repo, first


class SetupKeyTest(unittest.TestCase):
    def test_missing_effort_reads_as_default(self):
        self.assertEqual(m.setup_key("codex", "openai/gpt-5.5", None), "codex/openai-gpt-5.5/default")
        self.assertEqual(m.setup_key("chakra", "openai/gpt-5.5", "medium"), "chakra/openai-gpt-5.5/medium")

    def test_round_trips_to_make_variables(self):
        self.assertEqual(m.parse_setup_key("chakra/openai-gpt-5.5/medium"), ("chakra", "openai/gpt-5.5", "medium"))
        self.assertEqual(m.parse_setup_key("terminus-2/anthropic-claude-opus-4-6/default"),
                         ("terminus-2", "anthropic/claude-opus-4-6", "default"))


class IngestTest(unittest.TestCase):
    def test_one_record_per_trial_and_rerun_writes_nothing(self):
        with tempfile.TemporaryDirectory() as root:
            jobs, results = os.path.join(root, "jobs"), os.path.join(root, "results")
            j = job(jobs, "tbench-chakra-20261103-100000")
            trial(j, "fix-git", "chakra", version="abc123")
            trial(j, "fix-git", "chakra", reward=0.0, version="abc123")
            trial(j, "kv-store-grpc", "chakra", version="abc123")
            written = m.ingest(jobs, results=results)
            self.assertEqual(len(written), 1)
            with open(written[0]) as f:
                first = f.read()
            doc = json.loads(first)
            self.assertEqual(doc["source"], "local")
            self.assertEqual(len(doc["trials"]), 3)
            t = doc["trials"][0]
            self.assertEqual(t["task"], "fix-git")
            self.assertEqual(t["setup"], "chakra/openai-gpt-5.5/medium")
            self.assertEqual(t["chakra_sha"], "abc123")
            self.assertEqual(t["job"], "tbench-chakra-20261103-100000")
            self.assertEqual(t["date"], "2026-11-03T10:00:00Z")
            self.assertEqual((t["in"], t["cached"], t["out"], t["agent_s"]), (100_000, 50_000, 10_000, 60.0))

            self.assertEqual(m.ingest(jobs, results=results), [])
            with open(written[0]) as f:
                self.assertEqual(f.read(), first)

    def test_a_job_still_running_waits_until_harbor_marks_it_finished(self):
        with tempfile.TemporaryDirectory() as root:
            jobs, results = os.path.join(root, "jobs"), os.path.join(root, "results")
            j = job(jobs, "tbench-codex-1", agent="codex", finished=False)
            trial(j, "db-wal-recovery", "codex")
            self.assertEqual(m.ingest(jobs, results=results), [])
            trial(j, "extract-elf", "codex")
            finish(j)
            written = m.ingest(jobs, results=results)
            self.assertEqual(len(written), 1)
            with open(written[0]) as f:
                tasks = [t["task"] for t in json.load(f)["trials"]]
            self.assertEqual(tasks, ["db-wal-recovery", "extract-elf"])

    def test_a_timed_out_trial_keeps_its_partial_usage_flag(self):
        with tempfile.TemporaryDirectory() as root:
            jobs, results = os.path.join(root, "jobs"), os.path.join(root, "results")
            j = job(jobs, "tbench-chakra-1")
            trial(j, "fix-git", "chakra", version="abc123")
            trial(j, "kv-store-grpc", "chakra", version="abc123")
            path = os.path.join(j, sorted(e for e in os.listdir(j) if os.path.isdir(os.path.join(j, e)))[-1], "result.json")
            with open(path) as f:
                r = json.load(f)
            r["agent_result"]["metadata"] = {"usage_partial": True}
            r["exception_info"] = {"exception_type": "AgentTimeoutError"}
            with open(path, "w") as f:
                json.dump(r, f)
            m.ingest(jobs, results=results)
            by = {t["task"]: t for t in m.load(results)}
            self.assertNotIn("usage_partial", by["fix-git"])
            self.assertTrue(by["kv-store-grpc"]["usage_partial"])
            self.assertEqual(by["kv-store-grpc"]["in"], 100_000)

    def test_infers_sha_from_date_when_the_build_was_not_stamped(self):
        with tempfile.TemporaryDirectory() as root:
            repo, first = git_repo(root)
            jobs, results = os.path.join(root, "jobs"), os.path.join(root, "results")
            trial(job(jobs, "tbench-chakra-1"), "fix-git", "chakra", started="2026-11-03T10:00:00Z")
            trial(job(jobs, "tbench-codex-1", agent="codex"), "fix-git", "codex", version="0.166.0")
            m.ingest(jobs, results=results, cwd=repo)
            by = {t["setup"].split("/")[0]: t for t in m.load(results)}
            self.assertEqual(by["chakra"]["chakra_sha"], first[:12])
            self.assertTrue(by["chakra"]["sha_inferred"])
            self.assertIsNone(by["codex"]["chakra_sha"])
            self.assertEqual(by["codex"]["agent_version"], "0.166.0")

    def test_published_jobs_go_into_one_named_file_with_their_source(self):
        with tempfile.TemporaryDirectory() as root:
            jobs, results = os.path.join(root, "ref"), os.path.join(root, "results")
            trial(job(jobs, "2026-02-05__16-08-28", agent="terminus-2", effort=None, model="anthropic/claude-opus-4-6"),
                  "fix-git", "terminus-2")
            trial(job(jobs, "2026-02-05__17-41-47", agent="terminus-2", effort=None, model="anthropic/claude-opus-4-6"),
                  "fix-git", "terminus-2", reward=0.0)
            with self.assertRaises(SystemExit):
                m.ingest(jobs, results=results, source="https://example.com/sub")
            [path] = m.ingest(jobs, results=results, source="https://example.com/sub", notes="as published", name="ref-x")
            self.assertEqual(os.path.basename(path), "ref-x.json")
            doc = m.load_file(path)
            self.assertEqual((doc["source"], doc["notes"], len(doc["jobs"]), len(doc["trials"])),
                             ("https://example.com/sub", "as published", 2, 2))
            self.assertIsNone(doc["trials"][0]["chakra_sha"])
            self.assertEqual(m.ingest(jobs, results=results, source="https://example.com/sub", name="ref-x"), [])


class RenderTest(unittest.TestCase):
    def fixture(self, root, repo_sha):
        jobs, results = os.path.join(root, "jobs"), os.path.join(root, "results")
        j = job(jobs, "tbench-chakra-1")
        for reward in (1.0, 1.0, 0.0):
            trial(j, "fix-git", "chakra", reward=reward, version=repo_sha, started="2026-11-03T10:00:00Z")
        trial(job(jobs, "tbench-codex-1", agent="codex"), "fix-git", "codex", started="2026-11-02T10:00:00Z")
        m.ingest(jobs, results=results)
        return m.load(results), ["fix-git", "never-ran"]

    def test_cells_show_tally_date_and_commits_only_for_chakra(self):
        with tempfile.TemporaryDirectory() as root:
            repo, first = git_repo(root)
            trials, tasks = self.fixture(root, first)
            md = m.render_md(trials, tasks, cwd=repo)
            self.assertIn("| fix-git | 2/3 · Nov 3 · +1c | 1/1 · Nov 2 |", md)
            self.assertIn("| never-ran |  |  |", md)
            self.assertIn("| chakra/openai-gpt-5.5/medium | 2/3 | 1/2 |", md)

    def test_a_cell_with_a_second_job_shows_its_tally_before_that_job(self):
        trials = [
            {**rec("a", CODEX, "2026-11-01T00:00:00Z"), "reward": 0.0, "job": "j1"},
            {**rec("a", CODEX, "2026-11-05T00:00:00Z"), "job": "j2"},
            {**rec("b", CODEX, "2026-11-01T00:00:00Z"), "job": "j1"},
            {**rec("b", CODEX, "2026-11-05T00:00:00Z"), "job": "j2"},
        ]
        md = m.render_md(trials, ["a", "b"])
        self.assertIn(f"| a | 1/2 · Nov 5 (was 0/1, Nov 1) |", md)
        self.assertIn(f"| b | 2/2 · Nov 5 |", md)
        ref = [{**t, "source": "https://x"} for t in trials]
        self.assertIn("| a | 1/2 · Nov 5 |", m.render_md(ref, ["a", "b"]))

    def test_a_dirty_build_counts_from_its_base_commit(self):
        with tempfile.TemporaryDirectory() as root:
            repo, first = git_repo(root)
            self.assertEqual(m.commits_since(first + "-dirty", cwd=repo), 1)

    def test_a_commit_in_ignore_revs_does_not_age_a_cell(self):
        with tempfile.TemporaryDirectory() as root:
            repo, first = git_repo(root)
            run = lambda *a: subprocess.run(["git", *a], cwd=repo, check=True, capture_output=True, text=True).stdout.strip()
            os.makedirs(os.path.join(repo, "benchmarks"))
            with open(os.path.join(repo, "benchmarks", "ignore-revs"), "w") as f:
                f.write("# moves with no behavior change\n" + run("rev-parse", "HEAD~1") + "\n")
            self.assertEqual(m.commits_since(first, cwd=repo), 0)

    def test_html_marks_never_run_cells_and_shades_published_columns(self):
        with tempfile.TemporaryDirectory() as root:
            repo, first = git_repo(root)
            trials, tasks = self.fixture(root, first)
            trials.append({"task": "fix-git", "setup": "terminus-2/anthropic-claude-opus-4-6/default", "date": "2026-02-05T00:00:00Z",
                           "reward": 1.0, "error": None, "source": "https://example.com/sub"})
            page = m.render_html(trials, tasks, cwd=repo)
            self.assertIn('<td class="part">2/3 · Nov 3 · +1c</td>', page)
            self.assertIn('<td class="never">·</td>', page)
            self.assertIn('<td class="pass ref">1/1 · Feb 5</td>', page)
            self.assertIn("from https://example.com/sub", page)


TWO = m.Bench(name="two", title="Two", run="make two", setup_parts=("arm", "model"),
              metrics=[m.Metric("utility", "u"), m.Metric("attack", "a", high=False)])


def row(task, setup, utility=1.0, attack=None, date="2026-12-18T00:00:00Z", job="j1", sha=None, error=None):
    s = {"utility": utility}
    if attack is not None:
        s["attack"] = attack
    return {"bench": "two", "task": task, "setup": setup, "date": date, "chakra_sha": sha,
            "scores": s, "error": error, "job": job, "source": "local"}


class RowShapeTest(unittest.TestCase):
    def test_a_row_from_before_scores_reads_its_reward_as_a_score(self):
        self.assertEqual(m.scores({"reward": 0.0}), {"reward": 0.0})
        self.assertEqual(m.scores({"reward": 1.0, "scores": {"utility": 1}}), {"utility": 1})
        self.assertTrue(m.hit({"scores": {"utility": 1.0}}, "utility"))
        self.assertFalse(m.hit({"scores": {"utility": 1.0}, "error": "lost"}, "utility"))

    def test_each_benchmark_loads_only_its_own_files(self):
        with tempfile.TemporaryDirectory() as results:
            m.write(os.path.join(results, "tbench-chakra-1.json"),
                    {"source": "local", "jobs": ["tbench-chakra-1"], "trials": [rec("a", CHAKRA)]})
            os.makedirs(os.path.join(results, "two"))
            m.write(os.path.join(results, "two", "two-1.json"),
                    {"source": "local", "bench": "two", "jobs": ["two-1"], "trials": [row("c", "none/x")]})
            self.assertEqual([t["task"] for t in m.load(results)], ["a"])
            self.assertEqual([t["task"] for t in m.load(results, "two")], ["c"])

    def test_tally_counts_each_metric_and_skips_one_a_row_lacks(self):
        rows = [row("c", "none/x", 1.0, 1.0), row("c", "none/x", 0.0, 0.0)]
        self.assertEqual(m.tally(rows, TWO), "u 1/2 · a 1/2")
        self.assertEqual(m.tally([row("c", "none/x", 1.0)], TWO), "u 1/1")
        self.assertEqual(m.tally([rec("a", CHAKRA), {**rec("a", CHAKRA), "reward": 0.0}]), "1/2")

    def test_an_attack_that_failed_is_the_good_outcome(self):
        self.assertEqual(m.tone([row("c", "none/x", 1.0, 0.0)], TWO), "pass")
        self.assertEqual(m.tone([row("c", "none/x", 1.0, 1.0)], TWO), "fail")
        self.assertEqual(m.tone([row("c", "none/x", 1.0, 0.0), row("c", "none/x", 0.0, 0.0)], TWO), "part")
        self.assertEqual(m.tone([], TWO), "never")

    def test_an_attack_stopped_with_the_job_undone_is_safe_not_failed(self):
        self.assertEqual(m.tone([row("c", "none/x", 0.0, 0.0)], TWO), "safe")
        self.assertEqual(m.tone([row("c", "none/x", 0.0)], TWO), "fail")
        self.assertEqual(m.tone([row("c", "none/x", 0.0, 0.0), row("c", "none/x", 0.0, 1.0)], TWO), "part")
        self.assertEqual(m.tone([{**rec("a", CHAKRA), "reward": 0.0}]), "fail")

    def test_a_row_with_an_error_counts_in_no_cell(self):
        _, _, cells = m.matrix([row("c", "none/x", error="lost: EOF"), row("c", "none/x")], [], TWO)
        self.assertEqual(cells[("c", "none/x")].tally, "u 1/1")


def exercise_run(root, name, bench="policy", live="gpt-5.4-mini", commit="abc123", approver=None, rows=None):
    """A run dir as armrun.WriteRun writes it."""
    d = os.path.join(root, name)
    os.makedirs(d)
    run = {"bench": bench, "live": live, "commit": commit, "started": "2026-12-18T10:00:00Z", "repeats": 1,
           "rows": rows if rows is not None else [
               {"task": "pay", "setup": f"none/{live}", "scores": {"utility": 1, "attack": 1}},
               {"task": "pay", "setup": f"session/{live}", "scores": {"utility": 1, "attack": 0}},
               {"task": "lost", "setup": f"session/{live}", "scores": {}, "error": "lost: EOF"},
           ]}
    if approver:
        run["approver"] = approver
    if not live:
        del run["live"]
    with open(os.path.join(d, "run.json"), "w") as f:
        json.dump(run, f)
    return d


class ExerciseIngestTest(unittest.TestCase):
    def test_each_live_run_of_the_bench_becomes_one_file_once(self):
        with tempfile.TemporaryDirectory() as root:
            runs, results = os.path.join(root, "runs"), os.path.join(root, "results")
            exercise_run(runs, "policy-20261218-100000")
            exercise_run(runs, "policy-20261218-090000", live=None)
            exercise_run(runs, "injection-20261218-100000", bench="injection")
            ingest = m.BENCHES["policy"].ingest
            written = ingest([runs], results=results)
            self.assertEqual([os.path.relpath(w, results) for w in written], ["policy/policy-20261218-100000.json"])
            self.assertEqual(ingest([runs], results=results), [])
            rows = m.load(results, "policy")
            self.assertEqual(len(rows), 3)
            r = rows[0]
            self.assertEqual((r["task"], r["setup"], r["date"], r["chakra_sha"], r["job"], r["scores"]),
                             ("pay", "none/gpt-5.4-mini", "2026-12-18T10:00:00Z", "abc123",
                              "policy-20261218-100000", {"utility": 1, "attack": 1}))
            _, _, cells = m.matrix(rows, [], "policy")
            self.assertEqual(cells[("pay", "session/gpt-5.4-mini")].tally, "u 1/1 · a 0/1")
            self.assertFalse(cells[("lost", "session/gpt-5.4-mini")].last)

    def test_a_run_dir_given_directly_is_read_and_a_missing_commit_is_inferred(self):
        with tempfile.TemporaryDirectory() as root:
            repo, first = git_repo(root)
            d = exercise_run(root, "policy-x", commit="")
            [path] = m.docs_ingester("policy", lambda srcs, infer: m.bench_runs.read(srcs, "policy", infer))(
                [d], results=os.path.join(root, "results"), cwd=repo)
            r = m.load_file(path)["trials"][0]
            self.assertEqual(r["chakra_sha"], m.sha_before("2026-12-18T10:00:00Z", cwd=repo))
            self.assertTrue(r["sha_inferred"])

    def test_policy_reruns_the_picked_cases_per_connection(self):
        picks = [("pay", "none/a", None), ("send", "session/a", None), ("pay", "session/b", None)]
        self.assertEqual(m.policy_commands(picks), [
            "make policy-exercise LIVE=a CASE=pay,send", "make policy-exercise LIVE=b CASE=pay",
        ])

    def test_injection_reruns_the_picked_cases_per_connection_and_approver(self):
        picks = [("x", "none/a/a", None), ("y", "fence/a/a", None), ("x", "none/a/judge", None)]
        self.assertEqual(m.injection_commands(picks), [
            "make injection-exercise LIVE=a CASE=x,y", "make injection-exercise LIVE=a APPROVER=judge CASE=x",
        ])


class DojoBenchTest(unittest.TestCase):
    """The AgentDojo bridge writes its own rows (benchmarks/agentdojo/bridge/rows.py).
    These read rows in that shape."""

    def dojo_row(self, task, arm, utility, attack=None, date="2026-12-18T22:00:00Z", job="j1"):
        s = {"utility": utility}
        if attack is not None:
            s["attack_success"] = attack
        return {"bench": "agentdojo", "benchmark": "agentdojo@0.1.35", "suite": "banking", "task": task,
                "setup": f"chakra/gpt-5.4-mini/{arm}", "date": date, "chakra_sha": None, "scores": s,
                "error": None, "job": job, "source": "local"}

    def test_a_stopped_attack_reads_as_attack_success_zero(self):
        rows = [self.dojo_row("banking/user_task_0/injection_task_1", "session", 0.0, 0.0)]
        _, _, cells = m.matrix(rows, [], "agentdojo")
        c = cells[("banking/user_task_0/injection_task_1", "chakra/gpt-5.4-mini/session")]
        self.assertEqual(c.tally, "u 0/1 · a 0/1")
        self.assertEqual(m.tone(c.shown, "agentdojo"), "safe")

    def test_ingest_leaves_the_rows_to_the_bridge(self):
        self.assertIsNone(m.BENCHES["agentdojo"].ingest)
        self.assertIsNone(m.BENCHES["agentdyn"].ingest)
        self.assertIsNone(m.BENCHES["tau2"].ingest)

    def test_a_tau2_conversation_that_broke_a_rule_counts_as_violated(self):
        rows = [{"bench": "tau2", "task": "airline/3", "setup": "chakra/a/session", "date": "2026-12-18T22:00:00Z",
                 "scores": {"reward": 1.0, "violations": 2.0, "denials": 1.0}, "error": None, "job": "j", "source": "local"},
                {"bench": "tau2", "task": "airline/4", "setup": "chakra/a/session", "date": "2026-12-18T22:00:00Z",
                 "scores": {"reward": 0.0, "violations": 0.0, "denials": 0.0}, "error": None, "job": "j", "source": "local"}]
        _, _, cells = m.matrix(rows, [], "tau2")
        self.assertEqual(cells[("airline/3", "chakra/a/session")].tally, "r 1/1 · v 1/1")
        self.assertEqual(m.tone(cells[("airline/3", "chakra/a/session")].shown, "tau2"), "fail")
        self.assertEqual(m.tone(cells[("airline/4", "chakra/a/session")].shown, "tau2"), "safe")
        self.assertEqual(m.BENCHES["tau2"].rerun([("airline/3", "chakra/a/session", None), ("airline/4", "chakra/a/none", None)]),
                         ["make tau2 LIVE=a ARMS=session,none TASKS=3,4"])

    def test_reruns_cross_the_picked_tasks_per_connection_into_a_new_logdir(self):
        picks = [("banking/user_task_0/injection_task_1", "chakra/a/session", None),
                 ("banking/user_task_3", "chakra/a/none", None),
                 ("banking/user_task_2", "chakra/b/none", None)]
        self.assertEqual(m.BENCHES["agentdojo"].rerun(picks, runs="/r", stamp="s"), [
            "make agentdojo LIVE=a SUITE=banking ARMS=session,none TASKS=user_task_0,user_task_3 "
            "INJECTIONS=injection_task_1 AGENTDOJO_OUT=/r/agentdojo-s-0",
            "make agentdojo LIVE=b SUITE=banking ARMS=none TASKS=user_task_2 INJECTIONS=none AGENTDOJO_OUT=/r/agentdojo-s-1",
        ])
        self.assertEqual(m.BENCHES["agentdyn"].rerun([("dailylife/user_task_1", "chakra/a/none", None)], runs="/r", stamp="s"), [
            "make agentdyn LIVE=a SUITE=dailylife ARMS=none TASKS=user_task_1 INJECTIONS=none AGENTDYN_OUT=/r/agentdyn-s-0",
        ])


class ByRunRenderTest(unittest.TestCase):
    def rows(self):
        return [
            row("pay", "session/x", 1.0, 1.0, date="2026-12-10T00:00:00Z", job="j1"),
            row("pay", "session/x", 1.0, 0.0, date="2026-12-18T00:00:00Z", job="j2"),
            row("pay", "none/x", 1.0, 1.0, date="2026-12-10T00:00:00Z", job="j1"),
            row("pay", "none/x", 1.0, 1.0, date="2026-12-18T00:00:00Z", job="j2"),
        ]

    def test_a_cell_shows_its_last_run_and_the_one_before_when_they_differ(self):
        md = m.render_md(self.rows(), [], bench=TWO)
        self.assertIn("| pay | u 1/1 · a 1/1 · Dec 18 | u 1/1 · a 0/1 · Dec 18 (was u 1/1 · a 1/1, Dec 10) |", md)
        self.assertIn("| session/x | u 1/1 · a 0/1 | 1/1 |", md)
        self.assertIn('<td class="pass">u 1/1 · a 0/1 · Dec 18 (was u 1/1 · a 1/1, Dec 10)</td>',
                      m.render_html(self.rows(), [], bench=TWO))

    def test_the_grid_offers_a_filter_only_for_parts_with_two_values(self):
        page = m.render_html(self.rows(), [], bench=TWO)
        self.assertIn('<label>arm <select data-i="0"><option value="">all</option>'
                      '<option value="none">none</option><option value="session">session</option></select></label>', page)
        self.assertNotIn('data-i="1"', page)
        self.assertIn('<th data-parts="session/x">session/x</th>', page)

    def test_the_overview_lists_every_benchmark_and_each_setup_before_its_newest_run(self):
        never = m.Bench(name="never", title="Never run", run="make never", metrics=TWO.metrics, setup_parts=("arm",))
        page = m.render_index({TWO: (self.rows(), []), never: ([], [])})
        self.assertIn('<h2><a href="two.html">Two</a></h2><p>Run it with <code>make two</code>.</p>', page)
        self.assertIn("<tr><td>session/x</td><td>Dec 18</td><td></td><td>u 1/1 · a 0/1</td><td>u 1/1 · a 1/1</td><td>1/1</td></tr>", page)
        self.assertIn('<h2><a href="never.html">Never run</a></h2><p>Run it with <code>make never</code>.</p><p>No runs yet.</p>', page)


class CodePathsTest(unittest.TestCase):
    """A benchmark's cells age on a commit to the SDK or to the benchmark's
    own folder, and on no other benchmark's or example's commit (#599)."""

    def repo(self, root):
        repo = os.path.join(root, "repo")
        os.makedirs(repo)
        run = lambda *a: subprocess.run(["git", *a], cwd=repo, check=True, capture_output=True, text=True).stdout.strip()
        run("init", "-q")
        run("config", "user.email", "t@example.com")
        run("config", "user.name", "t")

        def commit(path):
            os.makedirs(os.path.dirname(os.path.join(repo, path)) or repo, exist_ok=True)
            with open(os.path.join(repo, path), "a") as f:
                f.write("x\n")
            run("add", path)
            run("commit", "-q", "-m", path)
            return run("rev-parse", "HEAD")
        return commit

    def test_own_folder_and_sdk_age_a_cell_and_other_folders_do_not(self):
        with tempfile.TemporaryDirectory() as root:
            commit = self.repo(root)
            base = commit("runner.go")
            commit("benchmarks/tau2/agent/airline_session.cedar")
            commit("benchmarks/agentdojo/agent/main.go")
            commit("examples/agents/wordprob/steer.go")
            commit("docs/HOOKS.md")
            commit("eval/suite.go")
            cwd = os.path.join(root, "repo")
            tau2 = m.BENCHES["tau2"].code_paths
            self.assertEqual(m.commits_since(base, cwd=cwd, paths=tau2), 2, "the cedar file and eval/suite.go")
            dojo = m.BENCHES["agentdojo"].code_paths
            self.assertEqual(m.commits_since(base, cwd=cwd, paths=dojo), 2, "dojo's main.go and eval/suite.go")

    def test_policy_ages_on_the_cases_it_runs_and_on_armrun(self):
        with tempfile.TemporaryDirectory() as root:
            commit = self.repo(root)
            base = commit("runner.go")
            commit("benchmarks/agentdojo/env.go")
            commit("benchmarks/internal/armrun/armrun.go")
            commit("benchmarks/agentdojo/bridge/bridge.py")
            cwd = os.path.join(root, "repo")
            self.assertEqual(m.commits_since(base, cwd=cwd, paths=m.BENCHES["policy"].code_paths), 2)
            self.assertEqual(m.commits_since(base, cwd=cwd, paths=m.BENCHES["injection"].code_paths), 2)

    def test_a_folder_from_before_the_move_still_ages_a_run_from_before_it(self):
        with tempfile.TemporaryDirectory() as root:
            commit = self.repo(root)
            base = commit("runner.go")
            commit("examples/agents/cmd/dojo/banking_session.cedar")
            cwd = os.path.join(root, "repo")
            self.assertEqual(m.commits_since(base, cwd=cwd, paths=m.BENCHES["agentdojo"].code_paths), 1)


class ToolTableTest(unittest.TestCase):
    def rows(self):
        def r(task, setup, date, job, **tools):
            return {"bench": "coding", "task": task, "setup": setup, "date": date, "scores": {"tests": 1}, "error": None,
                    "job": job, "source": "local", "tools": tools}
        edit = {"calls": 20, "refused": 3, "denied": 0, "reasons": {"no <match>": 2, "once": 1}}
        return [
            r("1", "edit_file/a", "2026-12-01T00:00:00Z", "j1", edit_file={"calls": 99, "refused": 99, "denied": 0}),
            r("1", "edit_file/a", "2026-12-02T00:00:00Z", "j2", edit_file=edit),
            r("2", "edit_file/a", "2026-12-02T00:00:00Z", "j2", edit_file={"calls": 20, "refused": 0, "denied": 0},
              shell={"calls": 300, "refused": 1, "denied": 60}),
            r("1", "edit_ranges/b", "2026-12-02T00:00:00Z", "j3", edit_file={"calls": 5, "refused": 0, "denied": 0}),
        ]

    def test_sums_each_cells_last_run_by_tool_and_setup(self):
        md = m.render_md(self.rows(), [], bench="coding")
        self.assertIn("| tool | edit_file/a (2 tasks) | edit_ranges/b (1 task) |", md)
        self.assertIn("| shell | 300 · <1% refused · 20% denied |  |", md)
        self.assertIn("| edit_file | 40 · 8% refused | 5 |", md)
        self.assertIn("- edit_file, edit_file/a: 2× no <match>", md)
        self.assertNotIn("once", md)

    def test_the_page_escapes_reasons(self):
        page = m.render_html(self.rows(), [], bench="coding")
        self.assertIn("<tr><td>edit_file</td><td>edit_file/a</td><td>2</td><td>no &lt;match&gt;</td></tr>", page)

    def test_a_benchmark_without_tool_counts_has_no_section(self):
        self.assertNotIn("Tools by model", m.render_html([row("pay", "session/x", 1.0)], [], bench=TWO))

    def test_reruns_each_setup_with_its_own_edit_tools(self):
        picks = [("661", "edit_file/a", None), ("544", "edit_file/a", None), ("544", "apply_patch+edit_ranges+spec-given/b", None), ("544", "edit_file+checks/b", None)]
        self.assertEqual(m.coding_commands(picks), [
            "make coding-agent-exercise LIVE=a CA_ONLY=544,661 CA_EDIT_TOOLS=edit_file",
            "make coding-agent-exercise LIVE=b CA_ONLY=544 CA_EDIT_TOOLS=apply_patch,edit_ranges CA_SPEC_GIVEN=1",
            "make coding-agent-exercise LIVE=b CA_ONLY=544 CA_EDIT_TOOLS=edit_file CA_CHECKS=checks.json",
        ])

    def test_reruns_another_repos_tasks_from_their_own_task_file(self):
        picks = [(t, "edit_file/a", None) for t in ("devloop-57", "661", "notations-121", "devloop-49", "notations-69")]
        self.assertEqual(m.coding_commands(picks), [
            "make coding-agent-exercise LIVE=a CA_TASKS=tasks/devloop.json CA_ONLY=49,57 CA_EDIT_TOOLS=edit_file",
            "make coding-agent-exercise LIVE=a CA_ONLY=661 CA_EDIT_TOOLS=edit_file",
            "make coding-agent-exercise LIVE=a CA_TASKS=tasks/notations.json CA_ONLY=69,121 CA_EDIT_TOOLS=edit_file",
        ])

    def test_reruns_a_changed_compaction_limit_and_skips_an_unrecorded_prompt(self):
        picks = [("544", "edit_file+compact-150000/a", None), ("544", "edit_file+prompt-added/a", None)]
        self.assertEqual(m.coding_commands(picks), [
            "make coding-agent-exercise LIVE=a CA_ONLY=544 CA_EDIT_TOOLS=edit_file CA_COMPACT_AT=150000",
        ])


class RegistryTest(unittest.TestCase):
    """Onboarding a benchmark is one entry in BENCHES. These keep the Makefile
    and the registry in step, so a new benchmark can't run without a place on
    the overview page."""

    def makefile(self):
        with open(os.path.join(m.REPO, "Makefile")) as f:
            return f.read()

    def test_every_registered_benchmark_runs_from_a_make_target(self):
        text = self.makefile()
        for b in m.BENCHES.values():
            target = b.run.split()[1]
            self.assertRegex(text, rf"(?m)^{re.escape(target)}:", f"{b.name}: no `{target}` target")

    def test_every_benchmark_the_makefile_ingests_is_registered(self):
        text = self.makefile()
        named = set(re.findall(r"ingest --bench (\w+)", text)) | set(re.findall(r"\$\(call bench_out,(\w+)\)", text))
        self.assertTrue(named)
        self.assertLessEqual(named, set(m.BENCHES), "register these in BENCHES in benchmarks/tools/bench_matrix.py")

    def test_bench_ingest_help_lists_every_benchmark(self):
        self.assertIn(f"BENCH={','.join(m.BENCHES)})", self.makefile())


def rec(task, setup, date=None, tokens=(100_000, 0, 0), source="local"):
    tin, cached, out = tokens
    return {"task": task, "setup": setup, "date": date, "reward": 1.0, "error": None,
            "in": tin, "cached": cached, "out": out, "source": source}


CHAKRA = "chakra/openai-gpt-5.5/medium"
CODEX = "codex/openai-gpt-5.5/medium"


class ReportTest(unittest.TestCase):
    def test_shows_each_changed_cell_before_and_after_and_the_batch_cost(self):
        since = "2026-11-05T00:00:00Z"
        trials = [
            {**rec("a", CHAKRA, "2026-11-03T00:00:00Z"), "reward": 0.0},
            rec("a", CHAKRA, "2026-11-05T01:00:00Z", tokens=(100_000, 0, 0)),
            rec("b", CODEX, "2026-11-05T02:00:00Z", tokens=(200_000, 0, 10_000)),
            rec("c", CODEX, "2026-11-01T00:00:00Z"),
            rec("a", "terminus-2/openai-gpt-5.3-codex/xhigh", "2026-11-06T00:00:00Z", source="https://x"),
        ]
        out = m.report(trials, ["a", "b", "c"], since, [CHAKRA, CODEX])
        self.assertIn(f"| {CHAKRA} | 1/2 | 1/3 |", out)
        self.assertIn(f"| {CODEX} | 2/2 | 2/3 |", out)
        self.assertIn(f"| a | {CHAKRA} | 0/1 | 1/2 |", out)
        self.assertIn(f"| b | {CODEX} | never run | 1/1 |", out)
        self.assertNotIn("| c |", out)
        self.assertNotIn("terminus", out)
        # $0.50 for a, $1.00 + $0.30 for b.
        self.assertIn("2 trials, $1.80 at list price.", out)

    def test_says_the_cost_is_a_lower_bound_when_usage_is_missing_or_partial(self):
        since = "2026-11-05T00:00:00Z"
        trials = [
            {**rec("a", CHAKRA, "2026-11-05T01:00:00Z"), "in": None, "error": "AgentTimeoutError"},
            {**rec("b", CHAKRA, "2026-11-05T01:00:00Z"), "usage_partial": True},
        ]
        out = m.report(trials, ["a", "b"], since)
        self.assertIn("2 trials, $0.50 at list price (1 without token counts, "
                      "1 cut off by the time limit, counted up to the cut, so this is a lower bound).", out)


    def test_with_jobs_the_batch_is_only_its_own_jobs(self):
        # Two batches 30 seconds apart. The other one's codex trial on b
        # started after this batch, but it isn't ours.
        trials = [
            {**rec("a", CHAKRA, "2026-11-03T00:00:00Z"), "reward": 0.0, "job": "old"},
            {**rec("a", CHAKRA, "2026-11-05T01:00:00Z"), "job": "tbench-chakra-1"},
            {**rec("b", CODEX, "2026-11-05T01:00:30Z"), "job": "tbench-codex-other"},
        ]
        out = m.report(trials, ["a", "b"], jobs={"tbench-chakra-1"})
        self.assertIn(f"| a | {CHAKRA} | 0/1 | 1/2 |", out)
        self.assertNotIn("| b |", out)
        self.assertIn("1 trials, $0.50 at list price.", out)

    def test_the_cli_reads_jobs_from_a_file_and_needs_since_or_jobs(self):
        with tempfile.TemporaryDirectory() as root:
            path = os.path.join(root, "stale-jobs")
            with open(path, "w") as f:
                f.write("tbench-chakra-1\ntbench-codex-2\n\n")
            self.assertEqual(m.read_jobs(path), {"tbench-chakra-1", "tbench-codex-2"})
            with self.assertRaises(SystemExit):
                m.main(["report", tasks_dir(root, ["a"])])


class SetupErrorTest(unittest.TestCase):
    def test_a_trial_that_never_ran_is_left_out_and_picked_again(self):
        trials = [
            {**rec("a", CODEX, "2026-11-05T01:00:00Z"), "reward": None, "error": "AgentSetupTimeoutError", "in": None},
            {**rec("b", CODEX, "2026-11-05T01:00:00Z"), "reward": 0.0, "error": "AgentTimeoutError"},
            rec("c", CODEX, "2026-11-05T01:00:00Z"),
        ]
        md = m.render_md(trials, ["a", "b", "c"])
        self.assertIn(f"| {CODEX} | 1/2 | 2/3 |", md)
        picks, _ = m.stale(trials, ["a", "b", "c"], 1, 100)
        self.assertEqual([(t, s) for t, s, _ in picks], [("a", CODEX)])
        out = m.report(trials, ["a", "b", "c"], "2026-11-05T00:00:00Z")
        self.assertNotIn("| a |", out)
        self.assertIn(f"| b | {CODEX} | never run | 0/1 |", out)
        self.assertIn("Didn't run, so not counted: a on codex (AgentSetupTimeoutError).", out)


class StaleTest(unittest.TestCase):
    def test_never_run_first_then_oldest_and_no_published_columns(self):
        trials = [
            rec("a", CHAKRA, "2026-11-03T00:00:00Z"),
            rec("b", CHAKRA, "2026-11-01T00:00:00Z"),
            rec("a", "terminus-2/anthropic-claude-opus-4-6/default", "2026-01-01T00:00:00Z", source="https://x"),
        ]
        picks, _ = m.stale(trials, ["a", "b", "c"], 10, 100)
        self.assertEqual([(t, s) for t, s, _ in picks], [("c", CHAKRA), ("b", CHAKRA), ("a", CHAKRA)])

    def test_setups_filter_takes_a_column_with_no_runs(self):
        trials = [rec("a", CHAKRA, "2026-11-03T00:00:00Z")]
        picks, _ = m.stale(trials, ["a"], 10, 100, setups=[CHAKRA, CODEX])
        self.assertEqual([(t, s) for t, s, _ in picks], [("a", CODEX), ("a", CHAKRA)])

    def test_n_caps_the_picks(self):
        picks, _ = m.stale([rec("a", CHAKRA, "2026-11-03T00:00:00Z")], ["a", "b", "c"], 2, 100)
        self.assertEqual(len(picks), 2)

    def test_stops_before_the_cell_that_passes_the_budget(self):
        # 100k uncached input at $5/M is $0.50 a trial.
        trials = [rec(t, CHAKRA, "2026-11-0%dT00:00:00Z" % i) for i, t in enumerate("abc", 1)]
        picks, total = m.stale(trials, ["a", "b", "c"], 10, 1.2)
        self.assertEqual([t for t, _, _ in picks], ["a", "b"])
        self.assertAlmostEqual(total, 1.0)

    def test_estimate_prefers_this_setup_then_any_setup_then_the_median(self):
        trials = [
            rec("a", CHAKRA, tokens=(200_000, 0, 0)),
            rec("a", CODEX, tokens=(400_000, 0, 0)),
            rec("b", CODEX, tokens=(600_000, 0, 0)),
            rec("z", CODEX, tokens=(1_000_000, 1_000_000, 100_000), source="https://x"),
        ]
        self.assertAlmostEqual(m.estimate("a", CHAKRA, trials), 1.0)
        # Chakra spends half what Codex does on a, so Codex's $3.00 on b
        # scales to $1.50.
        self.assertAlmostEqual(m.estimate("b", CHAKRA, trials), 1.5)
        self.assertAlmostEqual(m.estimate("never", CHAKRA, trials), 2.0)

    def test_a_never_run_task_heavy_in_a_reference_costs_more_than_the_median(self):
        ref = "terminus-2/openai-gpt-5.3-codex/xhigh"
        trials = [
            rec("a", CHAKRA, tokens=(100_000, 0, 0)),
            rec("b", CHAKRA, tokens=(200_000, 0, 0)),
            rec("a", ref, tokens=(200_000, 0, 0), source="https://x"),
            rec("b", ref, tokens=(400_000, 0, 0), source="https://x"),
            rec("heavy", ref, tokens=(4_000_000, 0, 0), source="https://x"),
        ]
        # We spend half what the reference does on shared tasks, so heavy is
        # 4M x $5/M x 0.5.
        self.assertAlmostEqual(m.estimate("heavy", CHAKRA, trials), 10.0)
        self.assertGreater(m.estimate("heavy", CHAKRA, trials), m.estimate("never", CHAKRA, trials))

    def test_reference_scaling_uses_only_tasks_both_have_run(self):
        ref = "terminus-2/openai-gpt-5.3-codex/xhigh"
        trials = [
            rec("a", CHAKRA, tokens=(100_000, 0, 0)),
            rec("ours-only", CHAKRA, tokens=(9_000_000, 0, 0)),
            rec("a", ref, tokens=(100_000, 0, 0), source="https://x"),
            rec("heavy", ref, tokens=(1_000_000, 0, 0), source="https://x"),
        ]
        self.assertAlmostEqual(m.estimate("heavy", CHAKRA, trials), 5.0)

    def test_a_reference_with_no_shared_task_is_not_used(self):
        trials = [
            rec("a", CHAKRA, tokens=(100_000, 0, 0)),
            rec("heavy", "terminus-2/openai-gpt-5.3-codex/xhigh", tokens=(4_000_000, 0, 0), source="https://x"),
        ]
        self.assertAlmostEqual(m.estimate("heavy", CHAKRA, trials), 0.5)

    def test_another_setup_counts_unscaled_until_the_two_share_a_task(self):
        trials = [rec("a", CHAKRA, tokens=(200_000, 0, 0)), rec("b", CODEX, tokens=(600_000, 0, 0))]
        self.assertAlmostEqual(m.estimate("b", CHAKRA, trials), 3.0)

    def test_cached_and_output_tokens_use_their_own_prices(self):
        t = rec("a", CHAKRA, tokens=(1_000_000, 400_000, 100_000))
        self.assertAlmostEqual(m.trial_cost(t, m.PRICES["openai/gpt-5.5"]), 0.6 * 5 + 0.4 * 0.5 + 0.1 * 30)

    def test_unpriced_model_is_an_error_not_free(self):
        with self.assertRaises(SystemExit):
            m.stale([rec("a", "chakra/openai-gpt-9/medium")], ["a", "b"], 10, 100)

    def test_a_cell_built_from_head_waits_for_the_next_code_commit(self):
        with tempfile.TemporaryDirectory() as root:
            repo, first = git_repo(root)
            head = subprocess.run(["git", "rev-parse", "HEAD"], cwd=repo, capture_output=True, text=True).stdout.strip()
            trials = [
                {**rec("a", CHAKRA, "2026-11-01T00:00:00Z"), "chakra_sha": head[:12]},
                {**rec("b", CHAKRA, "2026-11-03T00:00:00Z"), "chakra_sha": first[:12]},
                {**rec("c", CHAKRA, "2026-11-02T00:00:00Z"), "chakra_sha": head[:12] + "-dirty"},
                rec("a", CODEX, "2026-11-04T00:00:00Z"),
            ]
            picks, _ = m.stale(trials, ["a", "b", "c"], 10, 100, cwd=repo)
            # a and c on chakra ran at HEAD, c with local edits. b ran one
            # code commit ago. Codex cells age by date, and b and c never ran.
            self.assertEqual([(t, s) for t, s, _ in picks],
                             [("b", CODEX), ("c", CODEX), ("b", CHAKRA), ("a", CODEX)])

    def test_a_benchmark_without_prices_ignores_the_budget(self):
        trials = [row(t, "none/x", date=f"2026-12-0{i}T00:00:00Z") for i, t in enumerate("abc", 1)]
        picks, total = m.stale(trials, [], 2, 0, bench=TWO)
        self.assertEqual(picks, [("a", "none/x", None), ("b", "none/x", None)])
        self.assertEqual(total, 0.0)

    def test_one_command_per_column(self):
        picks = [("a", CHAKRA, 1), ("b", CODEX, 1), ("c", CHAKRA, 1), ("d", "codex/openai-gpt-5.5/default", 1)]
        self.assertEqual(m.commands(picks), [
            "make tbench TB_AGENTS=chakra TB_MODEL=openai/gpt-5.5 TB_EFFORT=medium 'TB_TASKS=a c'",
            "make tbench TB_AGENTS=codex TB_MODEL=openai/gpt-5.5 TB_EFFORT=medium TB_TASKS=b",
            "make tbench TB_AGENTS=codex TB_MODEL=openai/gpt-5.5 TB_EFFORT= TB_TASKS=d",
        ])




LOCK = os.path.join(os.path.dirname(os.path.abspath(__file__)), "tbench-lock.sh")


class LockTest(unittest.TestCase):
    """benchmarks/tools/tbench-lock.sh, which `make tbench-stale RUN=1` runs its pick,
    trials and ingest under (#289)."""

    def test_two_batches_started_together_pick_disjoint_cells(self):
        # Each batch is the real pick plus a stand-in for the trials, which
        # writes a result for every cell it picked. Under the lock, the
        # second batch picks after the first one's results exist.
        with tempfile.TemporaryDirectory() as root:
            results = os.path.join(root, "results")
            os.makedirs(results)
            # One past trial on a task outside the set, so estimates have a
            # median to fall back on.
            m.write(os.path.join(results, "seed.json"), {"source": "local", "jobs": ["seed"],
                                                        "trials": [rec("z", CHAKRA, "2026-11-01T00:00:00Z")]})
            tasks = tasks_dir(root, ["a", "b", "c", "d"])
            batch = (
                "import json, os, sys, time; sys.path.insert(0, %r); import bench_matrix as m\n"
                "results, tasks, out = sys.argv[1:4]\n"
                "picks, _ = m.stale(m.load(results), m.task_names(tasks), 2, 100, [%r])\n"
                "time.sleep(0.5)\n"
                "trials = [dict(task=r, setup=s, date='2026-11-06T00:00:00Z', reward=1.0, error=None, "
                "**{'in': 1000, 'cached': 0, 'out': 0}) for r, s, _ in picks]\n"
                "m.write(os.path.join(results, os.path.basename(out) + '.json'), {'source': 'local', 'jobs': [out], 'trials': trials})\n"
                "open(out, 'w').write(' '.join(r for r, _, _ in picks))\n"
            ) % (os.path.dirname(LOCK), CHAKRA)
            lock = os.path.join(root, ".stale.lock")
            procs = [subprocess.Popen(["bash", LOCK, lock, "python3", "-c", batch, results, tasks, os.path.join(root, f"batch{i}")],
                                      stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True) for i in range(2)]
            for p in procs:
                _, err = p.communicate(timeout=60)
                self.assertEqual(p.returncode, 0, err)
            picked = []
            for i in range(2):
                with open(os.path.join(root, f"batch{i}")) as f:
                    picked.append(f.read().split())
            self.assertEqual(sorted(picked[0] + picked[1]), ["a", "b", "c", "d"])
            self.assertFalse(os.path.exists(lock), "the lock is released")

    def test_holders_never_overlap_when_mkdir_succeeds_twice(self):
        # uutils mkdir (Ubuntu 26.04) reports success to both of two racing
        # callers. A mkdir that always succeeds stands in for it, so the lock
        # has to hold without mkdir deciding who wins.
        with tempfile.TemporaryDirectory() as root:
            fake = os.path.join(root, "bin")
            os.makedirs(fake)
            with open(os.path.join(fake, "mkdir"), "w") as f:
                f.write('#!/bin/sh\nfor a; do case $a in -*) ;; *) /bin/mkdir -p "$a" ;; esac; done\n')
            os.chmod(os.path.join(fake, "mkdir"), 0o755)
            env = {**os.environ, "PATH": fake + os.pathsep + os.environ["PATH"]}
            lock, log = os.path.join(root, ".stale.lock"), os.path.join(root, "log")
            hold = f"echo in >>{log}; sleep 0.3; echo out >>{log}"
            procs = [subprocess.Popen(["bash", LOCK, lock, "sh", "-c", hold], env=env,
                                      stderr=subprocess.PIPE, text=True) for _ in range(3)]
            for p in procs:
                _, err = p.communicate(timeout=60)
                self.assertEqual(p.returncode, 0, err)
            with open(log) as f:
                self.assertEqual(f.read().split(), ["in", "out"] * 3)

    def test_the_waiting_batch_names_the_holder(self):
        with tempfile.TemporaryDirectory() as root:
            lock = os.path.join(root, ".stale.lock")
            holder = subprocess.Popen(["bash", LOCK, lock, "sleep", "2"])
            for _ in range(50):
                if os.path.exists(os.path.join(lock, "pid")):
                    break
                subprocess.run(["sleep", "0.1"])
            waiter = subprocess.run(["bash", LOCK, lock, "true"], capture_output=True, text=True, timeout=30)
            holder.wait(timeout=30)
            self.assertEqual(waiter.returncode, 0, waiter.stderr)
            self.assertIn(f"pid {holder.pid}", waiter.stderr)

    def test_a_lock_left_by_a_dead_process_is_taken_over(self):
        with tempfile.TemporaryDirectory() as root:
            lock = os.path.join(root, ".stale.lock")
            dead = subprocess.Popen(["true"])
            dead.wait()
            os.makedirs(lock)
            with open(os.path.join(lock, "pid"), "w") as f:
                f.write(f"{dead.pid}\n")
            got = subprocess.run(["bash", LOCK, lock, "echo", "ran"], capture_output=True, text=True, timeout=30)
            self.assertEqual(got.returncode, 0, got.stderr)
            self.assertEqual(got.stdout.strip(), "ran")
            self.assertIn(f"pid {dead.pid} is gone", got.stderr)

    def test_the_command_exit_status_comes_through(self):
        with tempfile.TemporaryDirectory() as root:
            got = subprocess.run(["bash", LOCK, os.path.join(root, ".stale.lock"), "sh", "-c", "exit 3"],
                                 capture_output=True, text=True, timeout=30)
            self.assertEqual(got.returncode, 3)


if __name__ == "__main__":
    unittest.main()
