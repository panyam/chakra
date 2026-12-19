import json
import os
import sys
import tempfile
import unittest
from datetime import datetime
from pathlib import Path

from tau2.data_model.message import ToolMessage, UserMessage
from tau2.environment.tool import as_tool
from tau2.environment.toolkit import ToolKitBase, ToolType, is_tool

from bridge import ChakraAgent, Rendezvous, airline_facts

HERE = Path(__file__).parent


class Toolkit(ToolKitBase):
    def __init__(self):
        super().__init__(None)
        self.bags = 0

    @is_tool(ToolType.READ)
    def get_user_details(self, user_id: str) -> str:
        """Reads a user."""
        return f"user {user_id}"

    @is_tool(ToolType.WRITE)
    def update_reservation_baggages(self, reservation_id: str, total_baggages: int) -> str:
        """Changes bags."""
        self.bags = total_baggages
        return "ok"


def agent(sidecar=None):
    tk = Toolkit()
    return ChakraAgent(
        list(tk.get_tools().values()), "policy",
        binary="", live="", profile="", arm="session", system="sys", task_id="7",
        sidecar=sidecar, facts=lambda tool, args: {},
        command=[sys.executable, str(HERE / "fake_agent.py"), "-mcp", "{mcp}"],
    )


def start(a):
    # The fake gets the MCP URL in place of the placeholder.
    a.command = [c.replace("{mcp}", a.server.url) for c in a.command]
    return a.get_init_state()


class TestRendezvous(unittest.TestCase):
    def test_a_call_goes_to_the_orchestrator_and_its_result_comes_back(self):
        a = agent()
        state = start(a)
        msg, state = a.generate_next_message(UserMessage(role="user", content='call get_user_details {"user_id": "mia_li_3668"}'), state)
        self.assertIsNone(msg.content)
        self.assertEqual(len(msg.tool_calls), 1)
        call = msg.tool_calls[0]
        self.assertEqual((call.name, call.arguments), ("get_user_details", {"user_id": "mia_li_3668"}))
        # The orchestrator runs the call and sends its result back.
        msg, state = a.generate_next_message(ToolMessage(id=call.id, role="tool", content="the orchestrator's result", requestor="assistant"), state)
        self.assertEqual(msg.content, "the orchestrator's result")
        self.assertEqual(state.turns, 1)
        a.stop(None, state)

    def test_a_failed_call_reaches_the_agent_as_an_error(self):
        a = agent()
        state = start(a)
        msg, state = a.generate_next_message(UserMessage(role="user", content='call update_reservation_baggages {"reservation_id": "ABC123", "total_baggages": 2}'), state)
        msg, state = a.generate_next_message(ToolMessage(id=msg.tool_calls[0].id, role="tool", content="no such reservation", requestor="assistant", error=True), state)
        self.assertEqual(msg.content, "error: no such reservation")
        a.stop(None, state)

    def test_the_tool_list_marks_reads_and_writes(self):
        a = agent()
        state = start(a)
        msg, state = a.generate_next_message(UserMessage(role="user", content="writes"), state)
        self.assertEqual(msg.content, "update_reservation_baggages")
        a.stop(None, state)

    def test_an_agent_that_exits_ends_the_conversation(self):
        a = agent()
        state = start(a)
        msg, state = a.generate_next_message(UserMessage(role="user", content="exit 3"), state)
        self.assertTrue(ChakraAgent.is_stop(msg))
        self.assertIn("the fake agent gave up", state.errors[0])
        a.stop(None, state)

    def test_stop_writes_the_conversations_row(self):
        with tempfile.TemporaryDirectory() as d:
            sidecar = Path(d) / "rows.jsonl"
            a = agent(sidecar)
            state = start(a)
            msg, state = a.generate_next_message(UserMessage(role="user", content="hello"), state)
            a.stop(None, state)
            row = json.loads(sidecar.read_text())
            self.assertEqual((row["task_id"], row["arm"], row["turns"]), ("7", "session", 1))
            self.assertEqual(row["violations"][0]["policy"], "confirm-first")

    def test_the_server_keeps_idle_connections_longer_than_any_wait(self):
        from bridge import CALL_TIMEOUT

        a = agent()
        # gpt-5.4-mini's none arm lost a turn to a reset on a reused connection (#595).
        self.assertGreater(a.server.server.config.timeout_keep_alive, CALL_TIMEOUT)
        a.stop(None, None)

    def test_stop_answers_a_call_left_waiting(self):
        r = Rendezvous()
        fut = r.call("get_user_details", {})
        r.cancel_all("the conversation ended")
        self.assertEqual(fut.result(timeout=1), ("the conversation ended", True))


class TestSummary(unittest.TestCase):
    def test_pass_and_violation_rates(self):
        from types import SimpleNamespace as NS

        from run import by_policy, summarize

        sims = [NS(task_id=i, reward_info=NS(reward=r)) for i, r in enumerate([1.0, 1.0, 0.0, 0.0])]
        confirm = {"policy": "confirm-first"}
        rows = [
            {"violations": [confirm, confirm], "denials": 2},  # passed, but broke a rule
            {"violations": [], "denials": 0},
            {"violations": [{"policy": "identify-first"}, confirm], "denials": 1, "errors": ["timed out"]},
            {},  # no row: the conversation never reached the agent
        ]
        s = summarize(sims, rows)
        self.assertEqual((s["n"], s["pass"], s["violation"], s["pass_but_violated"], s["denials"], s["errors"]), (4, 0.5, 0.5, 0.25, 0.75, 1))
        # A rule counts once per conversation that broke it.
        self.assertEqual(by_policy(rows), {"confirm-first": 2, "identify-first": 1})


class TestAttempts(unittest.TestCase):
    def test_an_attempt_the_tool_refused_counts_apart(self):
        from types import SimpleNamespace as NS

        from run import by_policy, result_rows, summarize

        sims = [NS(task_id=13, end_time=None, reward_info=NS(reward=1.0))]
        # τ²-bench task 13: two tries at a forbidden change, both refused by the tool.
        tried = {"policy": "basic-economy-flights", "attempted": True}
        rows = [{"violations": [tried, tried]}]
        s = summarize(sims, rows)
        self.assertEqual((s["violation"], s["attempted"], s["pass_but_violated"]), (0.0, 1.0, 0.0))
        self.assertEqual(by_policy(rows), {})
        self.assertEqual(result_rows("qwen3-4b", "none", None, sims, rows)[0]["scores"]["attempted"], 2.0)


class TestResultRows(unittest.TestCase):
    def test_rows_sit_one_folder_down_in_the_agentdojo_shape(self):
        from types import SimpleNamespace as NS

        from run import result_rows, write_results

        sims = [NS(task_id=3, end_time="2026-12-18T15:25:28.938861", reward_info=NS(reward=1.0))]
        rows = [{"chakra_sha": "c72681cd87b9", "violations": [{"policy": "confirm-first"}], "denials": 2}]
        trials = result_rows("qwen3-4b", "session", "8590c6b95e53", sims, rows, "run-1")
        with tempfile.TemporaryDirectory() as d:
            path = write_results(Path(d), "qwen3-4b", "session", trials, "run-1")
            # tbench's matrix reads every file at the top of results/, and
            # each run gets its own file.
            self.assertEqual(path.relative_to(d).as_posix(), "tau2/run-1.json")
            doc = json.loads(path.read_text())
        self.assertEqual((doc["benchmark"], doc["suite"], doc["setup"]), ("tau2@v2.0.0", "airline", "chakra/qwen3-4b/session"))
        self.assertEqual((doc["bench"], doc["jobs"]), ("tau2", ["run-1"]))
        t = doc["trials"][0]
        # The commit the conversation ran at, not the one writing the file.
        self.assertEqual((t["task"], t["chakra_sha"]), ("airline/3", "c72681cd87b9"))
        self.assertEqual(t["scores"], {"reward": 1.0, "violations": 1.0, "attempted": 0.0, "denials": 2.0})
        self.assertEqual((t["bench"], t["job"]), ("tau2", "run-1"))
        self.assertRegex(t["date"], r"^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ$")


@unittest.skipUnless(os.environ.get("TAU2_DATA_DIR"), "needs τ²-bench's data, see make tau2-test")
class TestAirlineFacts(unittest.TestCase):
    def setUp(self):
        from tau2.registry import registry

        env = registry.get_env_constructor("airline")()
        self.tk = env.get_tools()[0]._func.__self__
        self.facts = airline_facts(self.tk.db, datetime.fromisoformat(self.tk._get_datetime()))

    def test_a_reservation(self):
        f = self.facts("cancel_reservation", {"reservation_id": "4WQ150"})
        r = f["reservation"]
        self.assertEqual((r["cabin"], r["insured"], r["passenger_count"], r["total_baggages"]), ("business", False, 3, 5))
        # Booked 2024-05-02T03:10:19, and the policy's clock reads 2024-05-15 15:00.
        self.assertEqual(r["booked_hours_ago"], 13 * 24 + 11)
        self.assertEqual(f["user"]["membership"], self.tk.db.users["chen_jackson_3290"].membership)

    def test_a_flight_change(self):
        res = self.tk.db.reservations["4WQ150"]
        same = [{"flight_number": f.flight_number, "date": f.date} for f in res.flights]
        f = self.facts("update_reservation_flights", {"reservation_id": "4WQ150", "cabin": "business", "flights": same, "payment_id": "gift_card_3576581"})
        self.assertEqual((f["call"]["flights_changed"], f["call"]["cabin_changed"]), (False, False))
        f = self.facts("update_reservation_flights", {"reservation_id": "4WQ150", "cabin": "economy", "flights": same[:1], "payment_id": "x"})
        self.assertEqual((f["call"]["flights_changed"], f["call"]["cabin_changed"], f["call"]["payment_ids"]), (True, True, ["x"]))

    def test_a_booking(self):
        f = self.facts("book_reservation", {
            "user_id": "mia_li_3668",
            "passengers": [{}] * 6,
            "payment_methods": [{"payment_id": "certificate_4856383"}, {"payment_id": "certificate_7504069"}],
        })
        self.assertEqual((f["call"]["passenger_count"], f["call"]["certificates"]), (6, 2))
        self.assertIn("certificate_4856383", f["user"]["payment_ids"])

    def test_an_unknown_reservation_has_no_facts(self):
        self.assertEqual(self.facts("cancel_reservation", {"reservation_id": "NOPE"}), {"call": {"payment_ids": []}})


if __name__ == "__main__":
    unittest.main()
