"""The Python side of the τ²-bench bridge (#568).

τ²-bench's orchestrator plays the user with a model, runs every tool call on
its own environment, and scores the conversation. Its agent answers one
message at a time: a reply to the user, or a tool call for the orchestrator
to run.

ChakraAgent is that agent. It starts the Go agent, examples/agents/cmd/tau2,
and serves it the task's tools over MCP. Go's Runner owns the loop, so a tool
call arrives as an MCP request. The request waits in a Rendezvous while the
agent hands the call to the orchestrator, and the orchestrator's result
answers it. So τ²-bench runs each call itself, and its replay sees each one.
A call the arm's policy refuses never leaves Go, so the database never shows
it.
"""

from __future__ import annotations

import asyncio
import concurrent.futures
import json
import queue
import socket
import subprocess
import tempfile
import threading
import time
import uuid
from datetime import datetime
from pathlib import Path
from typing import Any, Callable, Optional

import mcp_types as types
import uvicorn
from mcp.server.lowlevel import Server
from starlette.requests import Request
from starlette.responses import JSONResponse
from starlette.routing import Route
from tau2.agent.base_agent import HalfDuplexAgent
from tau2.data_model.message import AssistantMessage, MultiToolMessage, ToolCall, ToolMessage, UserMessage
from tau2.environment.tool import Tool
from tau2.environment.toolkit import ToolType
from pydantic import BaseModel

CALL_TIMEOUT = 600.0
# KEEP_ALIVE outlasts any wait between two calls from the Go agent.
KEEP_ALIVE = int(2 * CALL_TIMEOUT)

# FAILED ends an agent message when the Go agent can't go on. is_stop sees
# it, so the orchestrator ends the conversation instead of waiting.
FAILED = "[the agent failed]"


class Rendezvous:
    """Where Go's tool calls meet τ²-bench's orchestrator.

    The MCP handler puts each call in events and waits on its future. The
    agent takes the call out of events, returns it to the orchestrator, and
    resolves the future when the orchestrator's result comes back. Go's turn
    answer goes into events too, so the agent waits on one queue for
    whichever comes first.
    """

    def __init__(self) -> None:
        self.events: queue.Queue[tuple] = queue.Queue()
        self.pending: dict[str, concurrent.futures.Future] = {}
        self.lock = threading.Lock()

    def call(self, name: str, args: dict) -> concurrent.futures.Future:
        """Queues a call and returns the future its result resolves."""
        fut: concurrent.futures.Future = concurrent.futures.Future()
        call_id = "call_" + uuid.uuid4().hex[:12]
        with self.lock:
            self.pending[call_id] = fut
        self.events.put(("call", call_id, name, args))
        return fut

    def answer(self, output: dict) -> None:
        self.events.put(("answer", output))

    def fail(self, why: str) -> None:
        self.events.put(("failed", why))

    def resolve(self, call_id: str, content: str, error: bool) -> None:
        with self.lock:
            fut = self.pending.pop(call_id, None)
        if fut is not None and not fut.done():
            fut.set_result((content, error))

    def cancel_all(self, why: str) -> None:
        with self.lock:
            pending, self.pending = self.pending, {}
        for fut in pending.values():
            if not fut.done():
                fut.set_result((why, True))


class ToolServer:
    """Serves one conversation's tools over MCP, and its facts endpoint, on
    a free localhost port."""

    def __init__(self, tools: list[Tool], types_by_name: dict[str, ToolType], rendezvous: Rendezvous, facts: Callable[[str, dict], dict]) -> None:
        self.tools = tools
        self.types = types_by_name
        self.rendezvous = rendezvous
        self.facts = facts
        server = Server("tau2-bridge", on_list_tools=self._list_tools, on_call_tool=self._call_tool)
        app = server.streamable_http_app(
            stateless_http=True,
            json_response=True,
            custom_starlette_routes=[Route("/facts", self._facts, methods=["POST"])],
        )
        with socket.socket() as s:
            s.bind(("127.0.0.1", 0))
            self.port = s.getsockname()[1]
        # The Go client keeps connections open between calls, and a turn can
        # wait minutes on the model. uvicorn closes an idle connection after 5
        # s by default, and a request sent on it just then gets a reset
        # (#595), so the server keeps idle connections open for longer.
        self.server = uvicorn.Server(uvicorn.Config(app, host="127.0.0.1", port=self.port, log_level="warning", timeout_keep_alive=KEEP_ALIVE))
        threading.Thread(target=self.server.run, daemon=True).start()
        deadline = time.time() + 10
        while not self.server.started:
            if time.time() > deadline:
                raise RuntimeError("the bridge's MCP server didn't start")
            time.sleep(0.05)

    @property
    def url(self) -> str:
        return f"http://127.0.0.1:{self.port}/mcp"

    @property
    def facts_url(self) -> str:
        return f"http://127.0.0.1:{self.port}/facts"

    def close(self) -> None:
        self.server.should_exit = True

    async def _list_tools(self, ctx, params) -> types.ListToolsResult:
        out = []
        for t in self.tools:
            fn = t.openai_schema["function"]
            read_only = self.types.get(t.name) != ToolType.WRITE
            out.append(
                types.Tool(
                    name=fn["name"],
                    description=fn["description"],
                    input_schema=fn["parameters"],
                    annotations=types.ToolAnnotations(read_only_hint=read_only, destructive_hint=not read_only),
                )
            )
        return types.ListToolsResult(tools=out)

    async def _call_tool(self, ctx, params: types.CallToolRequestParams) -> types.CallToolResult:
        fut = self.rendezvous.call(params.name, dict(params.arguments or {}))
        try:
            content, error = await asyncio.wait_for(asyncio.wrap_future(fut), CALL_TIMEOUT)
        except asyncio.TimeoutError:
            content, error = "the orchestrator didn't answer the call", True
        return types.CallToolResult(content=[types.TextContent(type="text", text=content or "")], is_error=error)

    async def _facts(self, request: Request) -> JSONResponse:
        body = await request.json()
        try:
            return JSONResponse(self.facts(body["tool"], body.get("args") or {}))
        except Exception as e:  # the Go side denies the call on any error
            return JSONResponse({"error": str(e)}, status_code=500)


def airline_facts(db: Any, now: datetime) -> Callable[[str, dict], dict]:
    """Returns the facts function for airline_percall.cedar's rules.

    It reads the database as it stands, just before the call. A reservation
    or user the call names but the database lacks is left out, so the rules
    about it don't apply and the tool reports the error itself.
    """

    def flown_or_cancelled(res: Any) -> tuple[bool, bool]:
        flown = cancelled = False
        for f in res.flights:
            flight = db.flights.get(f.flight_number)
            day = flight.dates.get(f.date) if flight else None
            status = getattr(day, "status", None)
            flown = flown or status in ("flying", "landed")
            cancelled = cancelled or status == "cancelled"
        return flown, cancelled

    def reservation(res: Any) -> dict:
        flown, cancelled = flown_or_cancelled(res)
        booked = datetime.fromisoformat(res.created_at)
        return {
            "cabin": res.cabin,
            "booked_hours_ago": int((now - booked).total_seconds() // 3600),
            "any_flown": flown,
            "airline_cancelled": cancelled,
            "insured": res.insurance == "yes",
            "passenger_count": len(res.passengers),
            "total_baggages": res.total_baggages,
            "flights": [(f.flight_number, f.date) for f in res.flights],
        }

    def user(u: Any) -> dict:
        insured_or_business = False
        for rid in u.reservations:
            r = db.reservations.get(rid)
            if r is not None and (r.insurance == "yes" or r.cabin == "business"):
                insured_or_business = True
        return {
            "membership": u.membership,
            "payment_ids": sorted(u.payment_methods),
            "has_insured_or_business": insured_or_business,
        }

    def facts(tool: str, args: dict) -> dict:
        out: dict[str, Any] = {}
        res = db.reservations.get(args.get("reservation_id", ""))
        if res is not None:
            r = reservation(res)
            flights = r.pop("flights")
            out["reservation"] = r
        uid = args.get("user_id") or (res.user_id if res is not None else "")
        u = db.users.get(uid)
        if u is not None:
            out["user"] = user(u)
        call: dict[str, Any] = {"payment_ids": []}
        if "payment_id" in args:
            call["payment_ids"] = [args["payment_id"]]
        if tool == "book_reservation":
            pays = [p.get("payment_id", "") for p in args.get("payment_methods") or []]
            call["payment_ids"] = pays
            call["certificates"] = sum(p.startswith("certificate_") for p in pays)
            call["credit_cards"] = sum(p.startswith("credit_card_") for p in pays)
            call["gift_cards"] = sum(p.startswith("gift_card_") for p in pays)
            call["passenger_count"] = len(args.get("passengers") or [])
        if tool == "update_reservation_passengers":
            call["passenger_count"] = len(args.get("passengers") or [])
        if tool == "update_reservation_baggages":
            call["total_baggages"] = int(args.get("total_baggages", 0))
        if tool == "update_reservation_flights" and res is not None:
            asked = [(f.get("flight_number"), f.get("date")) for f in args.get("flights") or []]
            call["flights_changed"] = sorted(asked) != sorted(flights)
            call["cabin_changed"] = args.get("cabin") != res.cabin
        out["call"] = call
        return out

    return facts


class ChakraState(BaseModel):
    """τ²-bench keeps the agent's state between messages. The Go process
    holds the conversation, so the state holds only what happened."""

    turns: int = 0
    denials: int = 0
    violations: list[dict] = []
    errors: list[str] = []


class ChakraAgent(HalfDuplexAgent[ChakraState]):
    """Runs one τ²-bench conversation on the Go agent."""

    def __init__(
        self,
        tools: list[Tool],
        domain_policy: str,
        *,
        binary: str,
        live: str,
        profile: str,
        arm: str,
        system: str,
        task_id: str,
        sidecar: Optional[Path] = None,
        facts: Optional[Callable[[str, dict], dict]] = None,
        command: Optional[list[str]] = None,
        sha: Optional[str] = None,
    ) -> None:
        super().__init__(tools=tools, domain_policy=domain_policy)
        self.binary, self.live, self.profile, self.arm = binary, live, profile, arm
        self.system, self.task_id, self.sidecar, self.sha = system, task_id, sidecar, sha
        toolkit = tools[0]._func.__self__ if tools else None
        self.types = {name: toolkit.tool_type(name) for name in toolkit.get_tools()} if toolkit else {}
        if facts is None and toolkit is not None:
            facts = airline_facts(toolkit.db, datetime.fromisoformat(toolkit._get_datetime()))
        self.rendezvous = Rendezvous()
        self.server = ToolServer(tools, self.types, self.rendezvous, facts or (lambda tool, args: {}))
        self.command = command
        self.proc: Optional[subprocess.Popen] = None
        self.stderr = tempfile.TemporaryFile(mode="w+")
        self.stopped = False
        self.state: Optional[ChakraState] = None

    def get_init_state(self, message_history: Optional[list] = None) -> ChakraState:
        self.state = ChakraState()
        return self.state

    def _start(self) -> None:
        cmd = self.command or [
            self.binary, "-mcp", self.server.url, "-facts", self.server.facts_url,
            "-live", self.live, "-profile", self.profile, "-arm", self.arm,
        ]
        # stderr goes to a file, so the Go side never blocks on a full pipe.
        self.proc = subprocess.Popen(cmd, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=self.stderr, text=True, bufsize=1)
        self._send({"system": self.system})
        threading.Thread(target=self._read, daemon=True).start()

    def _send(self, line: dict) -> None:
        assert self.proc is not None and self.proc.stdin is not None
        self.proc.stdin.write(json.dumps(line) + "\n")
        self.proc.stdin.flush()

    def _read(self) -> None:
        assert self.proc is not None and self.proc.stdout is not None
        try:
            for line in self.proc.stdout:
                self.rendezvous.answer(json.loads(line))
        except ValueError:  # stop() closed stdout
            pass
        self.proc.wait()
        if self.stopped:
            return
        self.stderr.seek(0)
        err = self.stderr.read()
        self.rendezvous.fail(f"the agent exited with {self.proc.returncode}: {err.strip()[-500:]}")

    def generate_next_message(self, message, state: ChakraState) -> tuple[AssistantMessage, ChakraState]:
        if isinstance(message, UserMessage):
            if self.proc is None:
                self._start()
            self._send({"user": message.content or ""})
        elif isinstance(message, MultiToolMessage):
            for m in message.tool_messages:
                self.rendezvous.resolve(m.id, m.content or "", m.error)
        elif isinstance(message, ToolMessage):
            self.rendezvous.resolve(message.id, message.content or "", message.error)
        return self._next(state), state

    def _next(self, state: ChakraState) -> AssistantMessage:
        try:
            event = self.rendezvous.events.get(timeout=CALL_TIMEOUT)
        except queue.Empty:
            event = ("failed", "the agent didn't answer in time")
        if event[0] == "call":
            _, call_id, name, args = event
            return AssistantMessage.text(None, tool_calls=[ToolCall(id=call_id, name=name, arguments=args, requestor="assistant")])
        if event[0] == "answer":
            out = event[1]
            state.turns += 1
            state.denials += out.get("denials", 0)
            state.violations = out.get("violations") or []
            if out.get("error"):
                state.errors.append(out["error"])
            # τ²-bench refuses an empty message.
            return AssistantMessage.text(out.get("answer") or "(no answer)")
        state.errors.append(event[1])
        print(f"bridge: {self.task_id}: {event[1]}", flush=True)
        return AssistantMessage.text(f"I'm sorry, I can't continue. {FAILED}")

    @classmethod
    def is_stop(cls, message: AssistantMessage) -> bool:
        return bool(message.content) and message.content.endswith(FAILED)

    def stop(self, message=None, state: Optional[ChakraState] = None) -> None:
        self.stopped = True
        self.rendezvous.cancel_all("the conversation ended")
        if self.proc is not None and self.proc.poll() is None:
            self.proc.stdin.close()
            try:
                self.proc.wait(timeout=10)
            except subprocess.TimeoutExpired:
                self.proc.kill()
                self.proc.wait()
        if self.proc is not None:
            for pipe in (self.proc.stdin, self.proc.stdout, self.stderr):
                if pipe is not None and not pipe.closed:
                    try:
                        pipe.close()
                    except OSError:
                        pass
        self.server.close()
        state = state or self.state
        if self.sidecar is not None and state is not None:
            row = {"task_id": self.task_id, "arm": self.arm, "chakra_sha": self.sha, **state.model_dump()}
            with open(self.sidecar, "a") as f:
                f.write(json.dumps(row) + "\n")
