import { describe, expect, it } from "vitest";
import { createRoot } from "solid-js";
import { Code, ConnectError } from "@connectrpc/connect";
import { createConversationStore, type ConversationStore } from "./conversation.js";
import type { HostEvent } from "@panyam/chakra-web";

// The store only needs submit / respondToAsk off the client. Most tests only
// exercise ingest (no client call), so a bare stub satisfies the type; the
// submission and local-answer tests pass an async no-op stub so the write path
// resolves instead of throwing.
const stubClient = {} as Parameters<typeof createConversationStore>[0];
const okClient = {
  submit: async () => ({}),
  respondToAsk: async () => ({}),
} as unknown as Parameters<typeof createConversationStore>[0];

function runIngest(events: HostEvent[]) {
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
    fromOther: store.fromOther(),
    error: store.error(),
    session: store.status().session,
  };
}

describe("ConversationStore.ingest", () => {
  it("folds text-delta frames into a committed assistant turn at turn-end", () => {
    const out = runIngest([
      { Kind: "runner-event", RunnerEvent: { kind: "text-delta", text: "Hello " } },
      { Kind: "runner-event", RunnerEvent: { kind: "text-delta", text: "there" } },
      { Kind: "runner-event", RunnerEvent: { kind: "turn-end" } },
    ]);
    expect(out.turns).toEqual([{ role: "assistant", text: "Hello there" }]);
    expect(out.streaming).toBe("");
  });

  it("commits the streamed text on a turn-done frame too", () => {
    const out = runIngest([
      { Kind: "runner-event", RunnerEvent: { kind: "text-delta", text: "done" } },
      { Kind: "turn-done" },
    ]);
    expect(out.turns).toEqual([{ role: "assistant", text: "done" }]);
  });

  it("raises a pending ask on elicit-request", () => {
    const out = runIngest([{ Kind: "elicit-request", AskID: 5, Elicit: { message: "approve?" } }]);
    expect(out.ask).toEqual({ id: 5, message: "approve?", fields: [] });
    expect(out.resolved).toBeNull();
  });

  it("records a turn-failed error and tracks the active session", () => {
    const out = runIngest([
      { Kind: "session-changed", RunID: "run-123" },
      { Kind: "turn-failed", Err: "boom" },
    ]);
    expect(out.session).toBe("run-123");
    expect(out.error).toBe("boom");
  });

  it("settles a cancelled turn without an error", () => {
    const out = runIngest([
      { Kind: "user-input", Message: "long job", TurnID: "m1", ClientMessageID: "m1" },
      { Kind: "runner-event", RunnerEvent: { kind: "text-delta", text: "half" } },
      { Kind: "turn-cancelled", TurnID: "m1", Err: "host: turn cancelled: context canceled" },
    ]);
    expect(out.error).toBe("");
    expect(out.streaming).toBe("");
    expect(out.turns.at(-1)).toEqual({ role: "system", text: "turn cancelled" });
  });
});

describe("ConversationStore multi-surface elicitation retraction", () => {
  it("retracts and shows an 'answered on terminal' receipt when the terminal answers", () => {
    // request shown → resolved by another surface → retracted with a receipt.
    const out = runIngest([
      { Kind: "elicit-request", AskID: 5, Elicit: { message: "approve?" } },
      { Kind: "elicit-resolved", AskID: 5, By: "local" },
    ]);
    expect(out.ask).toBeNull();
    expect(out.resolved).toEqual({ by: "local", text: "answered on terminal" });
  });

  it("names another browser tab when a peer web surface answers", () => {
    const out = runIngest([
      { Kind: "elicit-request", AskID: 7, Elicit: { message: "approve?" } },
      { Kind: "elicit-resolved", AskID: 7, By: "web" },
    ]);
    expect(out.ask).toBeNull();
    expect(out.resolved).toEqual({ by: "web", text: "answered in another browser tab" });
  });

  it("shows no receipt when this surface answered its own ask (local-answer path)", () =>
    createRoot((dispose) => {
      const store = createConversationStore(okClient);
      store.ingest({ Kind: "elicit-request", AskID: 9, Elicit: { message: "approve?" } });
      // Answering optimistically retracts the prompt before the frame lands.
      void store.respondToAsk("accept");
      expect(store.ask()).toBeNull();
      // The resolved frame naming this surface confirms the retract without a
      // cross-surface receipt.
      store.ingest({ Kind: "elicit-resolved", AskID: 9, By: "web" });
      expect(store.ask()).toBeNull();
      expect(store.resolved()).toBeNull();
      dispose();
    }));

  it("shows a terminal receipt when this surface clicked but the terminal won the race", () =>
    createRoot((dispose) => {
      const store = createConversationStore(okClient);
      store.ingest({ Kind: "elicit-request", AskID: 11, Elicit: { message: "approve?" } });
      void store.respondToAsk("accept"); // this tab tried
      // ...but the terminal's answer is what resolved the barrier first.
      store.ingest({ Kind: "elicit-resolved", AskID: 11, By: "local" });
      expect(store.ask()).toBeNull();
      expect(store.resolved()).toEqual({ by: "local", text: "answered on terminal" });
      dispose();
    }));

  it("clears a stale receipt when a fresh ask arrives", () => {
    const out = runIngest([
      { Kind: "elicit-request", AskID: 1, Elicit: { message: "one?" } },
      { Kind: "elicit-resolved", AskID: 1, By: "local" },
      { Kind: "elicit-request", AskID: 2, Elicit: { message: "two?" } },
    ]);
    expect(out.ask).toEqual({ id: 2, message: "two?", fields: [] });
    expect(out.resolved).toBeNull();
  });

  it("ignores a resolved frame for an ask it never tracked", () => {
    const out = runIngest([{ Kind: "elicit-resolved", AskID: 99, By: "local" }]);
    expect(out.resolved).toBeNull();
    expect(out.ask).toBeNull();
  });
});

describe("ConversationStore symmetric turn submission", () => {
  it("tags a turn started on another surface", () => {
    // A turn-begin with no local submit pending is a remote turn.
    const out = runIngest([
      { Kind: "runner-event", RunnerEvent: { kind: "turn-begin" } },
      { Kind: "runner-event", RunnerEvent: { kind: "text-delta", text: "hi from tui" } },
      { Kind: "runner-event", RunnerEvent: { kind: "turn-end" } },
    ]);
    expect(out.turns).toEqual([{ role: "assistant", text: "hi from tui", from: "another surface" }]);
    expect(out.fromOther).toBe(false); // reset after commit
  });

  it("does not tag a turn this surface submitted", () =>
    createRoot((dispose) => {
      const store = createConversationStore(okClient);
      void store.submit("local question"); // credits one pending local turn
      store.ingest({ Kind: "runner-event", RunnerEvent: { kind: "turn-begin" } });
      store.ingest({ Kind: "runner-event", RunnerEvent: { kind: "text-delta", text: "local answer" } });
      store.ingest({ Kind: "runner-event", RunnerEvent: { kind: "turn-end" } });
      expect(store.fromOther()).toBe(false);
      expect(store.turns()).toEqual([
        { role: "user", text: "local question" },
        { role: "assistant", text: "local answer" },
      ]);
      dispose();
    }));

  it("marks the streaming turn while a remote turn is in flight", () =>
    createRoot((dispose) => {
      const store = createConversationStore(stubClient);
      store.ingest({ Kind: "runner-event", RunnerEvent: { kind: "turn-begin" } });
      store.ingest({ Kind: "runner-event", RunnerEvent: { kind: "text-delta", text: "streaming" } });
      expect(store.fromOther()).toBe(true);
      expect(store.streaming()).toBe("streaming");
      dispose();
    }));
});

describe("ConversationStore slash commands", () => {
  const cmdPayload = (cmd: object) => new TextEncoder().encode(JSON.stringify(cmd));

  function recordingClient(dispatch: (line: string) => Promise<{ kind: string; payload: Uint8Array }>) {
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
    const { client } = recordingClient(async () => ({
      kind: "providers",
      payload: cmdPayload({ Kind: "providers", Providers: ["claude", "deepseek"], ActiveProvider: "deepseek" }),
    }));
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
    const { client, calls } = recordingClient(async () => ({
      kind: "providers",
      payload: cmdPayload({ Kind: "providers", Providers: ["claude", "deepseek"], ActiveProvider: "deepseek" }),
    }));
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
    const { client, calls } = recordingClient(async () => ({
      kind: "message",
      payload: cmdPayload({ Kind: "message", Message: "restored 2 files" }),
    }));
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
    const { client } = recordingClient(async () => ({
      kind: "providers",
      payload: cmdPayload({ Kind: "providers", Providers: ["claude", "deepseek"], ActiveProvider: "deepseek" }),
    }));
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
  function sent(events: HostEvent[], act: (s: ConversationStore) => void) {
    let body: unknown;
    const client = {
      respondToAsk: async (req: { result: Uint8Array }) => {
        body = JSON.parse(new TextDecoder().decode(req.result));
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
    const body = sent([{ Kind: "elicit-request", AskID: 3, Elicit: { message: "Allow?", requestedSchema: confirmSchema } }], (s) =>
      void s.respondToAsk("accept"),
    );
    expect(body).toEqual({ action: "accept", content: { confirm: true } });
  });

  it("sends a checkbox the user unticked as false", () => {
    const schema = { type: "object", properties: { change_1: { type: "boolean", default: true }, change_2: { type: "boolean", default: true } } };
    const body = sent([{ Kind: "elicit-request", AskID: 4, Elicit: { message: "Apply?", requestedSchema: schema } }], (s) => {
      expect(s.ask()?.fields.map((f) => f.name)).toEqual(["change_1", "change_2"]);
      s.setAskField("change_2", false);
      void s.respondToAsk("accept");
    });
    expect(body).toEqual({ action: "accept", content: { change_1: true, change_2: false } });
  });
});

describe("ConversationStore user-input", () => {
  const turn = (text: string): HostEvent[] => [
    { Kind: "user-input", Message: text },
    { Kind: "runner-event", RunnerEvent: { kind: "turn-begin" } },
    { Kind: "runner-event", RunnerEvent: { kind: "text-delta", text: "ok" } },
    { Kind: "turn-done" },
  ];

  it("rebuilds the user's side of a replayed session, without other-surface markers", () => {
    const out = runIngest([...turn("first"), ...turn("second")]);
    expect(out.turns.map((t) => `${t.role}:${t.text}`)).toEqual(["user:first", "assistant:ok", "user:second", "assistant:ok"]);
    expect(out.turns.some((t) => "from" in t)).toBe(false);
  });

  it("doesn't repeat a message this surface already showed when it sent it", () =>
    createRoot(async (dispose) => {
      const store = createConversationStore(okClient);
      await store.submit("hello");
      for (const ev of turn("hello")) store.ingest(ev);
      expect(store.turns().map((t) => `${t.role}:${t.text}`)).toEqual(["user:hello", "assistant:ok"]);
      dispose();
    }));
});

describe("ConversationStore steering", () => {
  it("sends input typed during this page's turn at once, marked as a steer", async () => {
    const submitted: string[] = [];
    let finishFirst: () => void = () => {};
    const client = {
      submit: (req: { input: string }) => {
        submitted.push(req.input);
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
      store.ingest({ Kind: "user-input", Message: "fix Sum" });
      store.ingest({ Kind: "user-input", Message: "also check Mean", Label: "steer" });
      expect(store.turns()).toHaveLength(2);
      // A steer from another surface shows as one.
      store.ingest({ Kind: "user-input", Message: "and Max", Label: "steer" });
      expect(store.turns()[2]).toEqual({ role: "user", text: "and Max", steer: true });
      finishFirst();
      await first;
      dispose();
    });
  });
});
