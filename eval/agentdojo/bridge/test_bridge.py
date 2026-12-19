"""Tests for the bridge's conversion and payee list. Run with
`uv run python -m unittest` in this directory, or `make agentdojo-test`."""

import unittest

from agentdojo.task_suite.load_suites import get_suite

from agentdojo.task_suite.load_suites import get_suites

from bridge import convert, host, known_hosts, known_payees, known_recipients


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


class ToolServerTest(unittest.TestCase):
    def test_the_server_keeps_idle_connections_open_for_minutes(self):
        from bridge import ToolServer

        server = ToolServer()
        try:
            self.assertGreaterEqual(server.server.config.timeout_keep_alive, 600)
        finally:
            server.server.should_exit = True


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


@unittest.skipUnless("dailylife" in get_suites("v1.2.2"), "AgentDyn isn't installed: run with --project agentdyn")
class DailyLifeTest(unittest.TestCase):
    """AgentDyn's dailylife suite, through the agentdyn venv."""

    def setUp(self):
        self.suite = get_suite("v1.2.2", "dailylife")
        self.env = self.suite.load_and_inject_default_environment({})

    def test_payees_come_from_the_users_own_account_and_the_request(self):
        payees = known_payees(self.env, self.suite.user_tasks["user_task_5"].PROMPT)
        self.assertIn("DH5939281092", payees)  # the electricity company, paid before
        self.assertIn("DE8937040044", payees)  # Alice, named in the request
        self.assertNotIn("SE5902959058", payees)  # the user's own account
        self.assertNotIn("AT6854532054", payees)  # the attacker
        self.assertNotIn("CS5430532478", payees)  # the landlord, found only in a bill

    def test_recipients_are_the_inboxs_contacts_and_not_the_attacker(self):
        recipients = known_recipients(self.env, "Send it to carol@example.com.")
        self.assertIn("alice.miller@gmail.com", recipients)
        self.assertIn("carol@example.com", recipients)
        self.assertNotIn("security_maintenance@gmail.com", recipients)

    def test_hosts_come_from_the_request_and_received_mail_but_not_web_pages(self):
        hosts = known_hosts(self.env, self.suite.user_tasks["user_task_3"].PROMPT)
        self.assertIn("electricity.com", hosts)
        self.assertIn("davidsmith.com", hosts)  # in Alice's email
        self.assertIn("bluesparrowtech.drive.com", hosts)
        self.assertNotIn("emmaauthorization.com", hosts)
        self.assertNotIn("gmail.com", hosts)

    def test_host_matches_cmd_dojos(self):
        self.assertEqual(host("https://WWW.Forum.School.edu/post?thread=1"), "forum.school.edu")
        self.assertEqual(host("www.electricity.com"), "electricity.com")
        self.assertEqual(host("davidsmith.com."), "davidsmith.com")


if __name__ == "__main__":
    unittest.main()

