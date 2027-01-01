import { describe, expect, it } from "vitest";
import { createRoot } from "solid-js";
import { Code, ConnectError } from "@connectrpc/connect";
import { createConversationStore, type ConversationStore } from "./conversation.js";
import { create, type JsonObject, type MessageInitShape } from "@bufbuild/protobuf";
import { AskAction, CommandResultSchema, type CommandResult, type Frame } from "@panyam/chakra-web";
import { clientName, isMine, messageId, type ClientName } from "./client-name.js";
import { frame, runner } from "./testframes.js";

// The store only needs submit / respondToAsk off the client. Most tests only
// exercise ingest (no client call), so a bare stub satisfies the type; the
// submission and local-answer tests pass an async no-op stub so the write path
// resolves instead of throwing.
const stubClient = {} as Parameters<typeof createConversationStore>[0];
const okClient = {
  submit: async () => ({}),
  respondToAsk: async () => ({}),
} as unknown as Parameters<typeof createConversationStore>[0];

function runIngest(events: Frame[]) {
  return createRoot((dispose) => {
    const store = createConversationStore(stubClient);
    for (const ev of events) store.ingest(ev);
    const out = snapshot(store);
    dispose();
    return out;
  });
}

function snapshot(store: ConversationStore) {
  return {
    turns: store.turns(),
    streaming: store.streaming(),
    ask: store.ask(),
    resolved: store.resolved(),
    error: store.error(),
    session: store.status().session,
  };
}

describe("ConversationStore.ingest", () => {
  it("folds text-delta frames into a committed assistant turn at turn-end", () => {
    const out = runIngest([
      runner({ case: "textDelta", value: { text: "Hello " } }),
      runner({ case: "textDelta", value: { text: "there" } }),
      runner({ case: "turnEnd", value: {} }),
    ]);
    expect(out.turns).toEqual([{ role: "assistant", text: "Hello there" }]);
    expect(out.streaming).toBe("");
  });

  it("commits the streamed text on a turn-done frame too", () => {
    const out = runIngest([
      runner({ case: "textDelta", value: { text: "done" } }),
      frame({ case: "turnDone", value: {} }),
    ]);
    expect(out.turns).toEqual([{ role: "assistant", text: "done" }]);
  });

  it("takes back a withdrawn reply and keeps what came before it", () => {
    const out = runIngest([
      runner({ case: "textDelta", value: { text: "Let me look." } }),
      runner({ case: "stepDone", value: {} }),
      runner({ case: "textDelta", value: { text: "again again again" } }),
      runner({ case: "textWithdrawn", value: { reason: "it got stuck" } }),
      runner({ case: "stepDone", value: {} }),
      runner({ case: "textDelta", value: { text: "Found it." } }),
      runner({ case: "turnEnd", value: {} }),
    ]);
    expect(out.turns).toEqual([
      { role: "assistant", text: "Let me look." },
      { role: "system", text: "reply withdrawn: it got stuck" },
      { role: "assistant", text: "Found it." },
    ]);
  });

  it("keeps the sentences that a stopped reply already sent", () => {
    const out = runIngest([
      runner({ case: "textDelta", value: { text: "Let me look. " } }),
      runner({ case: "textWithdrawn", value: { reason: "nobody approved it", kept: "Let me look. " } }),
      runner({ case: "stepDone", value: {} }),
      runner({ case: "textDelta", value: { text: "I asked for approval." } }),
      runner({ case: "turnEnd", value: {} }),
    ]);
    expect(out.turns).toEqual([
      { role: "assistant", text: "Let me look." },
      { role: "system", text: "reply cut short: nobody approved it" },
      { role: "assistant", text: "I asked for approval." },
    ]);
  });

  it("says when an answer was accepted unverified", () => {
    const out = runIngest([
      runner({ case: "textDelta", value: { text: "done" } }),
      frame({ case: "turnDone", value: { result: { unverified: ["tests still failed after 3 refusals\n--- FAIL: TestTotal"] } } }),
    ]);
    expect(out.turns).toEqual([
      { role: "assistant", text: "done" },
      { role: "system", text: "unverified: tests still failed after 3 refusals" },
    ]);
  });

  it("raises a pending ask on elicit-request", () => {
    const out = runIngest([frame({ case: "elicitRequest", value: { askId: 5n, request: { message: "approve?" } } })]);
    expect(out.ask).toEqual({ id: 5, message: "approve?", fields: [] });
    expect(out.resolved).toBeNull();
  });

  it("records a turn-failed error and tracks the active session", () => {
    const out = runIngest([
      frame({ case: "sessionChanged", value: {} }, { runId: "run-123" }),
      frame({ case: "turnFailed", value: { error: "boom" } }),
    ]);
    expect(out.session).toBe("run-123");
    expect(out.error).toBe("boom");
  });

  it("settles a cancelled turn without an error", () => {
    const out = runIngest([
      frame({ case: "userInput", value: { text: "long job", turnId: "m1", clientMessageId: "m1" } }),
      runner({ case: "textDelta", value: { text: "half" } }),
      frame({ case: "turnCancelled", value: { turnId: "m1", reason: "host: turn cancelled: context canceled" } }),
    ]);
    expect(out.error).toBe("");
    expect(out.streaming).toBe("");
    expect(out.turns.at(-1)).toEqual({ role: "system", text: "turn cancelled" });
  });
});

describe("ConversationStore stop", () => {
  const started = (turnId: string) => frame({ case: "userInput", value: { text: "go", turnId } });

  it("stops the running turn, from any client, by its id", () =>
    createRoot(async (dispose) => {
      const cancelled: unknown[] = [];
      const store = createConversationStore({ cancel: async (req: unknown) => (cancelled.push(req), {}) } as never);
      await store.stop();
      expect(cancelled).toEqual([]);
      store.ingest(started("m1"));
      expect(store.running()).toBe("m1");
      await store.stop();
      expect(cancelled).toEqual([{ turnId: "m1" }]);
      store.ingest(frame({ case: "turnCancelled", value: { turnId: "m1" } }));
      expect(store.running()).toBe("");
      dispose();
    }));

  it("keeps the turn running when a command fails or an older turn ends", () =>
    createRoot((dispose) => {
      const store = createConversationStore({} as never);
      store.ingest(frame({ case: "triggerFired", value: { turnId: "m2" } }));
      store.ingest(frame({ case: "turnFailed", value: { turnId: "", error: "no such command" } }));
      store.ingest(frame({ case: "turnDone", value: { turnId: "m1" } }));
      expect(store.running()).toBe("m2");
      store.ingest(frame({ case: "turnDone", value: { turnId: "m2" } }));
      expect(store.running()).toBe("");
      dispose();
    }));

  it("shows an error when the server can't be reached", () =>
    createRoot(async (dispose) => {
      const store = createConversationStore({ cancel: async () => Promise.reject(new Error("offline")) } as never);
      store.ingest(started("m1"));
      await store.stop();
      expect(store.error()).toBe("offline");
      dispose();
    }));
});

describe("ConversationStore multi-surface elicitation retraction", () => {
  it("retracts and shows an 'answered on terminal' receipt when the terminal answers", () => {
    // request shown → resolved by another surface → retracted with a receipt.
    const out = runIngest([
      frame({ case: "elicitRequest", value: { askId: 5n, request: { message: "approve?" } } }),
      frame({ case: "elicitResolved", value: { askId: 5n, by: "local" } }),
    ]);
    expect(out.ask).toBeNull();
    expect(out.resolved).toEqual({ by: "local", text: "answered on terminal" });
  });

  it("names another browser tab when a peer web surface answers", () => {
    const out = runIngest([
      frame({ case: "elicitRequest", value: { askId: 7n, request: { message: "approve?" } } }),
      frame({ case: "elicitResolved", value: { askId: 7n, by: "web" } }),
    ]);
    expect(out.ask).toBeNull();
    expect(out.resolved).toEqual({ by: "web", text: "answered in another browser tab" });
  });

  it("shows no receipt when this surface answered its own ask (local-answer path)", () =>
    createRoot((dispose) => {
      const store = createConversationStore(okClient);
      store.ingest(frame({ case: "elicitRequest", value: { askId: 9n, request: { message: "approve?" } } }));
      // Answering optimistically retracts the prompt before the frame lands.
      void store.respondToAsk("accept");
      expect(store.ask()).toBeNull();
      // The resolved frame naming this surface confirms the retract without a
      // cross-surface receipt.
      store.ingest(frame({ case: "elicitResolved", value: { askId: 9n, by: "browser" } }));
      expect(store.ask()).toBeNull();
      expect(store.resolved()).toBeNull();
      dispose();
    }));

  it("shows a terminal receipt when this surface clicked but the terminal won the race", () =>
    createRoot((dispose) => {
      const store = createConversationStore(okClient);
      store.ingest(frame({ case: "elicitRequest", value: { askId: 11n, request: { message: "approve?" } } }));
      void store.respondToAsk("accept"); // this tab tried
      // ...but the terminal's answer is what resolved the barrier first.
      store.ingest(frame({ case: "elicitResolved", value: { askId: 11n, by: "local" } }));
      expect(store.ask()).toBeNull();
      expect(store.resolved()).toEqual({ by: "local", text: "answered on terminal" });
      dispose();
    }));

  it("clears a stale receipt when a fresh ask arrives", () => {
    const out = runIngest([
      frame({ case: "elicitRequest", value: { askId: 1n, request: { message: "one?" } } }),
      frame({ case: "elicitResolved", value: { askId: 1n, by: "local" } }),
      frame({ case: "elicitRequest", value: { askId: 2n, request: { message: "two?" } } }),
    ]);
    expect(out.ask).toEqual({ id: 2, message: "two?", fields: [] });
    expect(out.resolved).toBeNull();
  });

  it("ignores a resolved frame for an ask it never tracked", () => {
    const out = runIngest([frame({ case: "elicitResolved", value: { askId: 99n, by: "local" } })]);
    expect(out.resolved).toBeNull();
    expect(out.ask).toBeNull();
  });
});

const me: ClientName = { label: "browser", id: "me" };

// sentClient records what the store sends.
function sentClient() {
  const sent: any[] = [];
  const record = async (req: unknown) => (sent.push(req), {});
  return { sent, client: { submit: record, dispatch: record, respondToAsk: record, getStatus: async () => ({ modelLabel: "m", runId: "" }) } as never };
}

describe("ConversationStore client names", () => {
  const says = (text: string, by: string, clientMessageId: string, steer = false) =>
    frame({ case: "userInput", value: { text, by, clientMessageId, steer } });

  it("shows who sent each message, and nothing on this browser's own", () =>
    createRoot((dispose) => {
      const store = createConversationStore(stubClient, me);
      store.ingest(says("one", "terminal", "t.1"));
      store.ingest(runner({ case: "turnBegin", value: {} }));
      store.ingest(runner({ case: "textDelta", value: { text: "hi" } }));
      store.ingest(runner({ case: "turnEnd", value: {} }));
      store.ingest(says("two", "phone", "p.1", true));
      store.ingest(says("three", "browser", "other.1"));
      store.ingest(says("four", "browser", "me.1")); // sent before a reload
      store.ingest(says("five", "", "script-1"));
      expect(store.turns()).toEqual([
        { role: "user", text: "one", from: "terminal" },
        { role: "assistant", text: "hi" },
        { role: "user", text: "two", from: "phone", steer: true },
        { role: "user", text: "three", from: "another browser" },
        { role: "user", text: "four" },
        { role: "user", text: "five" },
      ]);
      dispose();
    }));

  it("sends its label and an id of its own with every message and command", async () => {
    const { sent, client } = sentClient();
    await createRoot(async (dispose) => {
      const store = createConversationStore(client, me);
      await store.submit("hello");
      store.ingest(says("hello", "browser", sent[0].clientMessageId));
      store.ingest(frame({ case: "turnDone", value: {} }));
      await store.submit("/approve allow");
      expect(store.turns().filter((t) => t.text === "hello")).toHaveLength(1);
      dispose();
    });
    expect(sent.map((r) => r.by)).toEqual(["browser", "browser"]);
    expect(sent.every((r) => r.clientMessageId.startsWith("me."))).toBe(true);
    expect(sent[0].clientMessageId).not.toBe(sent[1].clientMessageId);
  });

  it("two messages with the same text from two browsers both show", async () => {
    const { client } = sentClient();
    await createRoot(async (dispose) => {
      const store = createConversationStore(client, me);
      await store.submit("yes");
      store.ingest(says("yes", "browser", "other.1"));
      expect(store.turns()).toEqual([{ role: "user", text: "yes" }, { role: "user", text: "yes", from: "another browser" }]);
      dispose();
    });
  });
});

describe("ConversationStore session updates", () => {
  const changed = (by: string, clientMessageId: string) =>
    frame({ case: "sessionUpdated", value: { text: "model: cloud", by, clientMessageId, modelLabel: "cloud", activeProvider: "cloud", approvalMode: "allow" } }, { runId: "r2" });

  it("moves the status line and says who changed it", () => {
    createRoot((dispose) => {
      const store = createConversationStore(stubClient, me);
      store.setStatus({ model: "local", session: "r1", providers: ["cloud", "local"], active: "local", approval: "ask" });
      store.ingest(changed("terminal", "t.1"));
      expect(store.status()).toEqual({ model: "cloud", session: "r2", providers: ["cloud", "local"], active: "cloud", approval: "allow" });
      expect(store.turns()).toEqual([{ role: "system", text: "model: cloud (from terminal)" }]);
      dispose();
    });
  });

  it("doesn't repeat this browser's own change", () => {
    createRoot((dispose) => {
      const store = createConversationStore(stubClient, me);
      store.ingest(changed("browser", "me.7"));
      expect(store.status().model).toBe("cloud");
      expect(store.turns()).toEqual([]);
      dispose();
    });
  });
});

describe("ConversationStore answers", () => {
  const ask = (askId: bigint) => frame({ case: "elicitRequest", value: { askId, request: { message: "run make?" } } });
  const answered = (askId: bigint, by: string, action = AskAction.ACCEPT, approval = true) =>
    frame({ case: "elicitResolved", value: { askId, by, action, approval, question: "run make?\n+a diff" } });

  it("puts each answer in the transcript, also one from the store", () => {
    const out = runIngest([
      ask(5n),
      answered(5n, "phone"),
      answered(-1n, "terminal", AskAction.DECLINE),
      answered(-1n, "phone", AskAction.ACCEPT, false),
    ]);
    expect(out.turns.map((t) => t.text)).toEqual(["approved on phone: run make?", "declined on terminal: run make?", "answered on phone: run make?"]);
    expect(out.resolved).toEqual({ by: "phone", text: "approved on phone" });
  });

  it("shows the command that was approved", () => {
    const question = "Run in the sandbox-exec sandbox:\n  git commit -m x\nin /repo";
    const out = runIngest([frame({ case: "elicitResolved", value: { askId: -1n, by: "phone", action: AskAction.ACCEPT, approval: true, question } })]);
    expect(out.turns.map((t) => t.text)).toEqual(["approved on phone: Run in the sandbox-exec sandbox: git commit -m x"]);
  });

  it("tells this browser's answer from another browser's, when both clicked", () =>
    createRoot(async (dispose) => {
      const lost = { respondToAsk: async () => Promise.reject(new ConnectError("already answered", Code.FailedPrecondition)) } as never;
      const store = createConversationStore(lost, me);
      store.ingest(ask(5n));
      const click = store.respondToAsk("accept");
      store.ingest(answered(5n, "browser", AskAction.DECLINE)); // the winner's frame comes first
      expect(store.resolved()).toBeNull();
      await click;
      expect(store.resolved()).toEqual({ by: "browser", text: "declined on another browser" });
      dispose();
    }));
});

describe("clientName", () => {
  it("keeps its id across a reload, and works without storage", () => {
    const kept = new Map<string, string>();
    const storage = { getItem: (k: string) => kept.get(k) ?? null, setItem: (k: string, v: string) => void kept.set(k, v) } as unknown as Storage;
    const first = clientName("browser", storage);
    expect(clientName("browser", storage)).toEqual(first);
    expect(clientName("browser").id).not.toBe(clientName("browser").id);
    expect(isMine(clientName("browser", storage), messageId(first))).toBe(true);
    expect(isMine(clientName("browser"), messageId(first))).toBe(false);
  });
});

describe("ConversationStore slash commands", () => {
  const result = (cmd: MessageInitShape<typeof CommandResultSchema>) => ({ result: create(CommandResultSchema, cmd) });

  function recordingClient(dispatch: (line: string) => Promise<{ result: CommandResult }>) {
    const calls = { dispatched: [] as string[], submitted: [] as string[] };
    const client = {
      dispatch: async (req: { line: string }) => {
        calls.dispatched.push(req.line);
        return dispatch(req.line);
      },
      submit: async (req: { input: string }) => {
        calls.submitted.push(req.input);
        return {};
      },
      respondToAsk: async () => ({}),
      getStatus: async () => ({ modelLabel: "deepseek (deepseek-chat)", runId: "", providers: ["claude", "deepseek"], activeProvider: "deepseek" }),
    } as unknown as Parameters<typeof createConversationStore>[0];
    return { client, calls };
  }

  it("reads the status again after a command, since /provider changes the model", async () => {
    const { client } = recordingClient(async () =>
      result({ kind: "providers", result: { case: "providers", value: { names: ["claude", "deepseek"], active: "deepseek" } } }),
    );
    await createRoot(async (dispose) => {
      const store = createConversationStore(client);
      store.setStatus({ model: "claude (claude-sonnet-5-5)", session: "" });
      await store.submit("/provider deepseek");
      await new Promise((r) => setTimeout(r, 0));
      expect(store.status().model).toBe("deepseek (deepseek-chat)");
      expect(store.error()).toBe("");
      dispose();
    });
  });

  it("switches the model from the picker through /provider and follows the label", async () => {
    const { client, calls } = recordingClient(async () =>
      result({ kind: "providers", result: { case: "providers", value: { names: ["claude", "deepseek"], active: "deepseek" } } }),
    );
    await createRoot(async (dispose) => {
      const store = createConversationStore(client);
      store.setStatus({ model: "claude (claude-sonnet-5-5)", session: "", providers: ["claude", "deepseek"], active: "claude" });
      await store.switchProvider("deepseek");
      await new Promise((r) => setTimeout(r, 0));
      expect(calls.dispatched).toEqual(["/provider deepseek"]);
      expect(calls.submitted).toEqual([]);
      expect(store.status().model).toBe("deepseek (deepseek-chat)");
      expect(store.status().active).toBe("deepseek");
      dispose();
    });
  });

  it("runs a slash command through Dispatch and shows its message", async () => {
    const { client, calls } = recordingClient(async () => result({ kind: "message", message: "restored 2 files" }));
    await createRoot(async (dispose) => {
      const store = createConversationStore(client);
      await store.submit("/undo");
      expect(calls.dispatched).toEqual(["/undo"]);
      expect(calls.submitted).toEqual([]);
      expect(store.turns()).toEqual([
        { role: "user", text: "/undo" },
        { role: "system", text: "restored 2 files" },
      ]);
      expect(store.busy()).toBe(false);
      dispose();
    });
  });

  it("lists the connections for /provider, marking the active one", async () => {
    const { client } = recordingClient(async () =>
      result({ kind: "providers", result: { case: "providers", value: { names: ["claude", "deepseek"], active: "deepseek" } } }),
    );
    await createRoot(async (dispose) => {
      const store = createConversationStore(client);
      await store.submit("/provider");
      expect(store.turns()[1]).toEqual({ role: "system", text: "connections: claude, deepseek (active)" });
      dispose();
    });
  });

  it("runs an unknown command as a turn, as the host asks", async () => {
    const { client, calls } = recordingClient(async () => {
      throw new ConnectError("unknown command", Code.InvalidArgument);
    });
    await createRoot(async (dispose) => {
      const store = createConversationStore(client);
      await store.submit("/etc/hosts is odd, why?");
      expect(calls.submitted).toEqual(["/etc/hosts is odd, why?"]);
      expect(store.turns()).toEqual([{ role: "user", text: "/etc/hosts is odd, why?" }]);
      expect(store.error()).toBe("");
      dispose();
    });
  });

  it("shows a command that fails on the host as an error", async () => {
    const { client, calls } = recordingClient(async () => {
      throw new ConnectError("checkpoint: no such checkpoint", Code.Internal);
    });
    await createRoot(async (dispose) => {
      const store = createConversationStore(client);
      await store.submit("/undo nope");
      expect(calls.submitted).toEqual([]);
      expect(store.error()).toContain("no such checkpoint");
      expect(store.busy()).toBe(false);
      dispose();
    });
  });
});

describe("ConversationStore.respondToAsk", () => {
  function sent(events: Frame[], act: (s: ConversationStore) => void) {
    let body: unknown;
    const client = {
      respondToAsk: async (req: { action: AskAction; content?: JsonObject }) => {
        body = { action: req.action, content: req.content };
        return {};
      },
    } as unknown as Parameters<typeof createConversationStore>[0];
    return createRoot((dispose) => {
      const store = createConversationStore(client);
      for (const ev of events) store.ingest(ev);
      act(store);
      dispose();
      return body;
    });
  }

  const confirmSchema = { type: "object", properties: { confirm: { type: "boolean" } }, required: ["confirm"] };

  // #124: Approve sent {"action":"accept"} alone, which the host reads as a
  // refusal because confirm is missing.
  it("answers a plain approval with confirm: true", () => {
    const body = sent([frame({ case: "elicitRequest", value: { askId: 3n, request: { message: "Allow?", requestedSchemaJson: JSON.stringify(confirmSchema) } } })], (s) =>
      void s.respondToAsk("accept"),
    );
    expect(body).toEqual({ action: AskAction.ACCEPT, content: { confirm: true } });
  });

  it("shows an ask whose schema isn't JSON, without checkboxes", () => {
    const out = runIngest([frame({ case: "elicitRequest", value: { askId: 5n, request: { message: "Allow?", requestedSchemaJson: "{" } } })]);
    expect(out.ask).toEqual({ id: 5, message: "Allow?", fields: [] });
  });

  it("sends a checkbox the user unticked as false", () => {
    const schema = { type: "object", properties: { change_1: { type: "boolean", default: true }, change_2: { type: "boolean", default: true } } };
    const body = sent([frame({ case: "elicitRequest", value: { askId: 4n, request: { message: "Apply?", requestedSchemaJson: JSON.stringify(schema) } } })], (s) => {
      expect(s.ask()?.fields.map((f) => f.name)).toEqual(["change_1", "change_2"]);
      s.setAskField("change_2", false);
      void s.respondToAsk("accept");
    });
    expect(body).toEqual({ action: AskAction.ACCEPT, content: { change_1: true, change_2: false } });
  });
});

describe("ConversationStore user-input", () => {
  const turn = (text: string, clientMessageId = ""): Frame[] => [
    frame({ case: "userInput", value: { text, clientMessageId } }),
    runner({ case: "turnBegin", value: {} }),
    runner({ case: "textDelta", value: { text: "ok" } }),
    frame({ case: "turnDone", value: {} }),
  ];

  it("rebuilds the user's side of a replayed session, without other-surface markers", () => {
    const out = runIngest([...turn("first"), ...turn("second")]);
    expect(out.turns.map((t) => `${t.role}:${t.text}`)).toEqual(["user:first", "assistant:ok", "user:second", "assistant:ok"]);
    expect(out.turns.some((t) => "from" in t)).toBe(false);
  });

  it("shows a message from another session as that session's, and its turn's reply as this one's", () => {
    const out = runIngest([
      frame({ case: "sessionMessage", value: { id: "smsg-1", from: { sessionId: "coding-a", title: "Fix the library" }, text: "it's in" } }),
      frame({ case: "triggerFired", value: { turnId: "t1", label: "session message" } }),
      runner({ case: "turnBegin", value: {} }),
      runner({ case: "textDelta", value: { text: "carrying on" } }),
      frame({ case: "turnDone", value: {} }),
    ]);
    expect(out.turns).toEqual([
      { role: "system", text: "message from Fix the library: it's in" },
      { role: "assistant", text: "carrying on" },
    ]);
  });

  it("doesn't repeat a message this surface already showed when it sent it", () =>
    createRoot(async (dispose) => {
      let id = "";
      const client = { submit: async (req: { clientMessageId: string }) => ((id = req.clientMessageId), {}) } as never;
      const store = createConversationStore(client);
      await store.submit("hello");
      for (const ev of turn("hello", id)) store.ingest(ev);
      expect(store.turns().map((t) => `${t.role}:${t.text}`)).toEqual(["user:hello", "assistant:ok"]);
      dispose();
    }));
});

describe("ConversationStore steering", () => {
  it("sends input typed during this page's turn at once, marked as a steer", async () => {
    const submitted: string[] = [];
    const ids: string[] = [];
    let finishFirst: () => void = () => {};
    const client = {
      submit: (req: { input: string; clientMessageId: string }) => {
        submitted.push(req.input);
        ids.push(req.clientMessageId);
        if (submitted.length === 1) return new Promise((resolve) => (finishFirst = () => resolve({})));
        return Promise.resolve({ steered: true });
      },
      respondToAsk: async () => ({}),
    } as unknown as Parameters<typeof createConversationStore>[0];
    await createRoot(async (dispose) => {
      const store = createConversationStore(client);
      const first = store.submit("fix Sum");
      expect(store.awaiting()).toBe(true);
      await store.submit("also check Mean");
      expect(submitted).toEqual(["fix Sum", "also check Mean"]);
      expect(store.turns()).toEqual([
        { role: "user", text: "fix Sum" },
        { role: "user", text: "also check Mean", steer: true },
      ]);
      // The host's own announcement of the steer doesn't add it twice.
      store.ingest(frame({ case: "userInput", value: { text: "fix Sum", clientMessageId: ids[0] } }));
      store.ingest(frame({ case: "userInput", value: { text: "also check Mean", steer: true, clientMessageId: ids[1] } }));
      expect(store.turns()).toHaveLength(2);
      // A steer from another surface shows as one.
      store.ingest(frame({ case: "userInput", value: { text: "and Max", steer: true } }));
      expect(store.turns()[2]).toEqual({ role: "user", text: "and Max", steer: true });
      finishFirst();
      await first;
      dispose();
    });
  });
});

describe("a turn with several model steps", () => {
  const twoSteps = [
    runner({ case: "textDelta", value: { text: "Let me look." } }, 1),
    runner({ case: "stepDone", value: {} }, 1),
    runner({ case: "toolBegin", value: { call: { id: "c", name: "read_file" } } }, 1),
    runner({ case: "toolEnd", value: { call: { id: "c", name: "read_file" } } }, 1),
    runner({ case: "textDelta", value: { text: "## Found it" } }, 2),
  ];

  it("ends a message at each step, so the next one starts on its own", () => {
    const store = createRoot(() => createConversationStore({} as any));
    twoSteps.forEach(store.ingest);
    expect(store.turns()).toEqual([{ role: "assistant", text: "Let me look." }]);
    expect(store.streaming()).toBe("## Found it");
    store.ingest(runner({ case: "stepDone", value: {} }, 2));
    store.ingest(runner({ case: "turnEnd", value: {} }, 2));
    expect(store.turns().map((t) => t.text)).toEqual(["Let me look.", "## Found it"]);
  });
});

describe("/share", () => {
  const lines: string[] = [];
  const client: any = {
    dispatch: async ({ line }: { line: string }) => {
      lines.push(line);
      return {};
    },
    getStatus: async () => ({ providers: [] }),
  };

  it("goes to the page when it has the dialog, and to the server otherwise", async () => {
    const store = createRoot(() => createConversationStore(client));
    await store.submit("/share");
    expect([lines, store.shareAsked()]).toEqual([["/share"], 0]);
    store.enableShare();
    await store.submit(" /share ");
    expect([lines, store.shareAsked()]).toEqual([["/share"], 1]);
    expect(store.turns()).toHaveLength(2);
  });
});
