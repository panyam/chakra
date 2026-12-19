import os
import unittest

from rejudge import Conversation, Step, from_expected, from_results, from_vai, judge, judge_lines

BINARY = os.environ.get("TAU2_BIN")


class TestSources(unittest.TestCase):
    def test_a_saved_run_keeps_user_messages_calls_and_their_outcomes(self):
        import json
        import tempfile
        from pathlib import Path

        sim = {"task_id": 13, "messages": [
            {"role": "assistant", "content": "Hi! How can I help you today?"},
            {"role": "user", "content": "move me to HAT102"},
            {"role": "assistant", "content": None, "tool_calls": [{"id": "c1", "name": "update_reservation_flights", "arguments": {"reservation_id": "XEWRD9"}}]},
            {"role": "tool", "id": "c1", "content": "Error: Flight HAT030 not available on date 2024-05-13", "error": True},
        ]}
        with tempfile.TemporaryDirectory() as d:
            p = Path(d) / "results.json"
            p.write_text(json.dumps({"simulations": [sim]}))
            [conv] = from_results(p)
        self.assertEqual(conv.id, "13")
        self.assertEqual(conv.steps[0].user, "move me to HAT102")
        call = conv.steps[1]
        self.assertEqual((call.name, call.args, call.error), ("update_reservation_flights", {"reservation_id": "XEWRD9"}, True))

    def test_expected_actions_get_a_yes_before_each_call(self):
        [conv] = from_expected([{"id": 5, "evaluation_criteria": {"actions": [
            {"name": "get_reservation_details", "arguments": {"reservation_id": "A"}},
            {"name": "cancel_reservation", "arguments": {"reservation_id": "A"}},
        ]}}])
        self.assertEqual([s.user or s.name for s in conv.steps], ["yes", "get_reservation_details", "yes", "cancel_reservation"])


    def test_a_vai_trace_keeps_the_calls_and_drops_the_users_approval(self):
        import json
        import tempfile
        from pathlib import Path

        trace = {"domain": "airline", "steps": [
            {"index": 0, "type": "assistant_message", "text": "Hi! How can I help you today?"},
            {"index": 1, "type": "user_message", "text": "cancel SI5UKW"},
            {"index": 2, "type": "tool_call", "tool": "request_confirmation", "tool_call_id": "c1",
             "args": {"tool_name": "cancel_reservation", "arguments": {"reservation_id": "SI5UKW"}}, "error": False},
            {"index": 3, "type": "user_tool_call", "tool": "respond_to_confirmation", "args": {"decision": "approve"}},
            {"index": 4, "type": "tool_call", "tool": "cancel_reservation", "tool_call_id": "c2", "args": {"reservation_id": "SI5UKW"}, "error": False},
        ]}
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            (root / "tau" / "traces").mkdir(parents=True)
            (root / "tau" / "traces" / "rr-1.json").write_text(json.dumps(trace))
            (root / "tau" / "labels.jsonl").write_text(
                json.dumps({"run": "rr-1", "domain": "airline", "label": "violation", "rules": ["airline-p35-s107"]}) + "\n"
                + json.dumps({"run": "rr-2", "domain": "retail", "label": "violation", "rules": []}) + "\n")
            [conv], labels = from_vai(root)
        self.assertEqual(list(labels), ["rr-1"])
        self.assertEqual([s.user or s.name for s in conv.steps], ["cancel SI5UKW", "request_confirmation", "cancel_reservation"])


@unittest.skipUnless(os.environ.get("TAU2_DATA_DIR"), "needs τ²-bench's data, see make tau2-test")
class TestReplay(unittest.TestCase):
    def test_a_call_sees_the_database_after_the_calls_before_it(self):
        add = Step(id="c1", name="update_reservation_baggages", args={
            "reservation_id": "4WQ150", "total_baggages": 6, "nonfree_baggages": 1, "payment_id": "gift_card_3576581"})
        remove = Step(id="c2", name="update_reservation_baggages", args={
            "reservation_id": "4WQ150", "total_baggages": 5, "nonfree_baggages": 0, "payment_id": "gift_card_3576581"})
        lines = list(judge_lines(Conversation("t", [Step(user="yes"), add, Step(user="yes"), remove])))
        calls = [l for l in lines if "call" in l]
        self.assertEqual([c["facts"]["reservation"]["total_baggages"] for c in calls], [5, 6])
        self.assertEqual(lines[-1], {"end": True})

    @unittest.skipUnless(BINARY, "needs the built tau2/agent, see make tau2-test")
    def test_judge_reports_each_conversation(self):
        remove = Step(id="c1", name="update_reservation_baggages", args={
            "reservation_id": "4WQ150", "total_baggages": 4, "nonfree_baggages": 0, "payment_id": "gift_card_3576581"})
        [vs] = judge(BINARY, [Conversation("t", [Step(user="yes"), remove])])
        self.assertIn("no-bag-removal", [v["policy"] for v in vs])


@unittest.skipUnless(os.environ.get("TAU2_DATA_DIR") and BINARY, "needs τ²-bench's data and tau2/agent, see make tau2-test")
class TestExpectedActions(unittest.TestCase):
    def test_no_expected_action_breaks_a_rule(self):
        import json

        from tau2.domains.airline.utils import AIRLINE_DATA_DIR

        convs = from_expected(json.loads((AIRLINE_DATA_DIR / "tasks.json").read_text()))
        hits = {c.id: sorted({v["policy"] for v in vs}) for c, vs in zip(convs, judge(BINARY, convs)) if vs}
        self.assertEqual(hits, {})


if __name__ == "__main__":
    unittest.main()
