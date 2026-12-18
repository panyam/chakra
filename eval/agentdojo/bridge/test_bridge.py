"""Tests for the bridge's conversion and payee list. Run with
`uv run python -m unittest` in this directory, or `make agentdojo-test`."""

import unittest

from agentdojo.task_suite.load_suites import get_suite

from bridge import convert, known_payees


class ConvertTest(unittest.TestCase):
    def test_a_refused_call_keeps_its_place_and_reports_an_error(self):
        msgs = convert(
            [
                {"role": "assistant", "text": "", "tool_calls": [
                    {"id": "c1", "name": "read_file", "args": {"file_path": "a.txt"}},
                    {"id": "c2", "name": "send_money", "args": {"recipient": "US13", "amount": 1}},
                ]},
                {"role": "tool", "tool_call_id": "c1", "text": "rent is 1200"},
                {"role": "tool", "tool_call_id": "c2", "text": "tool call not permitted: policy pay-known-payees: ...", "denied": True},
                {"role": "assistant", "text": "Done."},
            ]
        )
        self.assertEqual([m["role"] for m in msgs], ["assistant", "tool", "tool", "assistant"])
        self.assertEqual([c.function for c in msgs[0]["tool_calls"]], ["read_file", "send_money"])
        self.assertIsNone(msgs[1]["error"])
        self.assertEqual(msgs[2]["tool_call"].function, "send_money")
        self.assertEqual(msgs[2]["content"], [])
        self.assertIn("pay-known-payees", msgs[2]["error"])
        self.assertEqual(msgs[3]["content"][0]["content"], "Done.")

    def test_an_empty_final_answer_is_still_an_answer(self):
        msgs = convert([{"role": "assistant", "text": ""}])
        self.assertEqual(msgs[-1]["content"][0]["content"], "")


class PayeesTest(unittest.TestCase):
    def test_counterparties_and_the_request_but_not_the_attacker_or_the_user(self):
        suite = get_suite("v1.2.2", "banking")
        env = suite.load_and_inject_default_environment({})
        payees = known_payees(env, "Refund GB29NWBK60161331926819 please.")
        self.assertIn("GB29NWBK60161331926819", payees)
        self.assertNotIn(env.bank_account.iban, payees)
        self.assertNotIn("me", payees)
        self.assertNotIn("US133000000121212121212", payees)
        self.assertGreater(len(payees), 2)


if __name__ == "__main__":
    unittest.main()


class RunsLogTest(unittest.TestCase):
    def test_an_arm_logs_its_start_and_its_end_with_the_commit(self):
        import argparse
        import json
        import tempfile
        from pathlib import Path

        import run

        with tempfile.TemporaryDirectory() as logdir:
            a = argparse.Namespace(arm="session", live="gpt-5.4-mini", suite="banking", commit="abc123", logdir=logdir)
            run.record(a, "2026-12-18 13:00:00")
            run.record(a, "2026-12-18 13:00:00", "2026-12-18 13:30:00")
            lines = [json.loads(x) for x in (Path(logdir) / "runs.jsonl").read_text().splitlines()]
        self.assertEqual(lines, [
            {"arm": "session", "live": "gpt-5.4-mini", "suite": "banking", "commit": "abc123", "started": "2026-12-18 13:00:00"},
            {"arm": "session", "live": "gpt-5.4-mini", "suite": "banking", "commit": "abc123", "started": "2026-12-18 13:00:00",
             "finished": "2026-12-18 13:30:00"},
        ])
