import { describe, expect, it } from "vitest";
import { Code, ConnectError } from "@connectrpc/connect";
import { createRoot } from "solid-js";
import { ago, createSessionsStore, type PageInfo } from "./sessions.js";
import { loadSettings, maskKey, saveSettings, SETTINGS_KEY, type Settings } from "./settings.js";
import { SessionStatus, scoped } from "@panyam/chakra-web";

class MemStorage {
  data = new Map<string, string>();
  getItem(k: string) {
    return this.data.get(k) ?? null;
  }
  setItem(k: string, v: string) {
    this.data.set(k, v);
  }
}

const provider = { id: "p1", label: "anthro", type: "anthropic", baseUrl: "", model: "m", apiKey: "sk-secret-1234" };

function seed(storage: MemStorage, s: Partial<Settings>) {
  saveSettings(storage, { token: "", providers: [], sessions: [], ...s });
}

const chatList: PageInfo = { page: "list", product: "", base: "/chat/", sessionId: "", query: "" };
const codeList: PageInfo = { ...chatList, product: "coding", base: "/code/" };
const home: PageInfo = { ...chatList, page: "home", base: "/" };
const at = (list: PageInfo, sessionId: string): PageInfo => ({ ...list, page: "session", sessionId });

// newStore records where the store navigates and how often it reloads.
function newStore(client: any, st: MemStorage | null, page: PageInfo = chatList) {
  const went: string[] = [];
  let reloads = 0;
  const store = createRoot(() => createSessionsStore(client, st, page, (p) => went.push(p), () => reloads++));
  return { store, went, reloads: () => reloads };
}

// fakeClient records calls; createSession mints ids, deleteSession can fail.
function fakeClient(opts: { deleteErr?: ConnectError } = {}) {
  const calls: { method: string; req: any }[] = [];
  let n = 0;
  const client: any = {
    createSession: async (req: any) => {
      calls.push({ method: "createSession", req });
      return { sessionId: `s${++n}` };
    },
    updateSession: async (req: any) => {
      calls.push({ method: "updateSession", req });
      return {};
    },
    deleteSession: async (req: any) => {
      calls.push({ method: "deleteSession", req });
      if (opts.deleteErr) throw opts.deleteErr;
      return {};
    },
  };
  return { client, calls };
}

describe("settings", () => {
  it("round-trips and survives garbage", () => {
    const st = new MemStorage();
    expect(loadSettings(st).providers).toEqual([]);
    seed(st, { token: "t", providers: [provider] });
    expect(loadSettings(st).providers[0].apiKey).toBe("sk-secret-1234");
    st.setItem(SETTINGS_KEY, "{not json");
    expect(loadSettings(st)).toEqual({ token: "", providers: [], sessions: [] });
    expect(loadSettings(null).sessions).toEqual([]);
  });

  it("masks keys", () => {
    expect(maskKey("sk-secret-1234")).toBe("••••1234");
    expect(maskKey("short")).toBe("••••");
    expect(maskKey("")).toBe("no key");
  });
});

describe("sessions store", () => {
  it("creates a session with the provider's key, keeps it, and opens its page", async () => {
    const st = new MemStorage();
    seed(st, { providers: [provider] });
    const { client, calls } = fakeClient();
    const { store, went } = newStore(client, st);
    await store.create("", "p1");
    expect(calls[0].req.provider).toEqual({ type: "anthropic", baseUrl: "", model: "m", apiKey: "sk-secret-1234" });
    expect(loadSettings(st).sessions.map((s) => [s.id, s.label])).toEqual([["s1", "anthro 1"]]);
    expect(went).toEqual(["/chat/sessions/s1"]);
  });

  it("deletes a session that the server no longer has from the browser's list too", async () => {
    const st = new MemStorage();
    seed(st, {
      sessions: [
        { id: "a", label: "A", provider: "x", created: 1 },
        { id: "b", label: "B", provider: "x", created: 2 },
      ],
    });
    const { client } = fakeClient({ deleteErr: new ConnectError("gone", Code.NotFound) });
    client.listSessions = async () => {
      throw new ConnectError("private", Code.PermissionDenied);
    };
    const { store } = newStore(client, st);
    await store.remove("a");
    expect(store.rows.map((s) => s.id)).toEqual(["b"]);
    expect(loadSettings(st).sessions.map((s) => s.id)).toEqual(["b"]);
  });

  it("says why the page can't show its session", () => {
    const st = new MemStorage();
    seed(st, { sessions: [{ id: "x", label: "X", provider: "p", created: 1 }] });
    const { store } = newStore(fakeClient().client, st, at(chatList, "x"));
    store.diagnose(new ConnectError("", Code.NotFound));
    expect(store.problem()).toBe("gone");
    expect(loadSettings(st).sessions).toEqual([]);
    store.diagnose(new ConnectError("", Code.Unauthenticated));
    expect(store.problem()).toBe("token");

    const down = newStore(fakeClient().client, st, at(chatList, "x")).store;
    down.diagnose(new ConnectError("no route", Code.Unavailable));
    expect(down.problem()).toBe("");
    expect(down.error()).toBe("no route");
  });

  it("saves a token and reloads", () => {
    const st = new MemStorage();
    const { store, reloads } = newStore(fakeClient().client, st);
    store.setToken(" t ");
    expect(loadSettings(st).token).toBe("t");
    expect(reloads()).toBe(1);
  });
});

describe("links (#728)", () => {
  it("are the product's pages, and keep a forced layout", () => {
    const { client } = fakeClient();
    expect(newStore(client, null).store.sessionHref("default")).toBe("/chat/sessions/default");
    const { store } = newStore(client, null, { ...at(codeList, "coding-1"), query: "?layout=mobile" });
    expect(store.listHref).toBe("/code/sessions?layout=mobile");
    expect(store.sessionHref("coding-2")).toBe("/code/sessions/coding-2?layout=mobile");
    expect(store.sessionHref("a/b?c")).toBe("/code/sessions/a%2Fb%3Fc?layout=mobile");
  });
});

describe("the server's list (#722)", () => {
  const time = (ms: number) => ({ seconds: BigInt(Math.floor(ms / 1000)), nanos: 0 });
  const session = (sessionId: string, more: object = {}) => ({ sessionId, title: "", product: "", path: `/chat/sessions/${sessionId}`, status: SessionStatus.IDLE, ...more });
  const coding = (sessionId: string, more: object = {}) => session(sessionId, { product: "coding", path: `/code/sessions/${sessionId}`, ...more });
  // listing serves what sessions() returns, or throws what it throws.
  const listing = (st: MemStorage, sessions: () => any[], page?: PageInfo) => {
    const { client, calls } = fakeClient();
    client.listSessions = async () => ({ sessions: sessions() });
    return { client, calls, ...newStore(client, st, page) };
  };

  it("shows the server's sessions with title, status, kind and time", async () => {
    const st = new MemStorage();
    seed(st, { sessions: [{ id: "mine", label: "Mine", provider: "x", created: 1 }] });
    const { store } = listing(
      st,
      () => [
        session("a", { title: "Fix the flaky test", status: SessionStatus.WAITING, updatedAt: time(5000) }),
        coding("coding-1", { title: "Sum", status: SessionStatus.RUNNING }),
        session("b"),
        session("default"),
      ],
      home,
    );
    await store.refresh();
    expect(store.source()).toBe("server");
    expect(store.rows.map((r) => [r.id, r.title, r.status, r.kind, r.updated])).toEqual([
      ["a", "Fix the flaky test", "waiting", "", 5000],
      ["coding-1", "Sum", "running", "coding", 0],
      ["b", "(no title)", "", "", 0],
      ["default", "Default session", "", "", 0],
    ]);
    expect(loadSettings(st).sessions).toEqual([]);
  });

  it("lists each product's own sessions, and chat's has the ones with no pages", async () => {
    const all = () => [session("a"), coding("coding-1"), session("element-1", { product: "element", path: "" })];
    const chat = listing(new MemStorage(), all).store;
    await chat.refresh();
    expect(chat.rows.map((r) => r.id)).toEqual(["a", "element-1"]);
    const code = listing(new MemStorage(), all, codeList).store;
    await code.refresh();
    expect(code.rows.map((r) => r.id)).toEqual(["coding-1"]);
  });

  it("counts the other sessions that wait", async () => {
    const waiting = { status: SessionStatus.WAITING };
    const { store } = listing(new MemStorage(), () => [session("a", waiting), session("b", waiting), session("c"), coding("coding-1", waiting)], at(chatList, "a"));
    await store.refresh();
    expect(store.waiting()).toBe(1);
  });

  it("shows a rename, and keeps the row object", async () => {
    let title = "old";
    const { store } = listing(new MemStorage(), () => [session("a", { title })]);
    await store.refresh();
    const row = store.rows[0];
    title = "new";
    await store.refresh();
    expect(store.rows[0].title).toBe("new");
    expect(store.rows[0]).toBe(row);
  });

  it("keeps the last list when a refresh fails, and says so", async () => {
    let down = false;
    const { store } = listing(new MemStorage(), () => {
      if (down) throw new ConnectError("down", Code.Unavailable);
      return [session("a")];
    });
    await store.refresh();
    down = true;
    await store.refresh();
    expect(store.rows.map((r) => r.id)).toEqual(["a"]);
    expect(store.stale()).toBe(true);
    down = false;
    await store.refresh();
    expect(store.stale()).toBe(false);
  });

  it("keeps the browser's own list when the server keeps sessions private, and asks once", async () => {
    const st = new MemStorage();
    seed(st, { sessions: [{ id: "mine", label: "Mine", provider: "anthro", created: 1 }] });
    let asked = 0;
    const { store } = listing(st, () => {
      asked++;
      throw new ConnectError("private", Code.PermissionDenied);
    });
    await store.refresh();
    await store.refresh();
    expect(asked).toBe(1);
    expect(store.source()).toBe("browser");
    expect(store.rows.map((r) => [r.id, r.title, r.provider])).toEqual([["mine", "Mine", "anthro"]]);
    expect(loadSettings(st).sessions.length).toBe(1);
  });

  it("starts a session of the page's product without a provider, and opens it", async () => {
    const chat = listing(new MemStorage(), () => []);
    await chat.store.start();
    expect(chat.calls).toEqual([{ method: "createSession", req: { product: "" } }]);
    expect(chat.went).toEqual(["/chat/sessions/s1"]);

    const code = listing(new MemStorage(), () => [], codeList);
    await code.store.start();
    expect(code.calls[0].req).toEqual({ product: "coding" });
    expect(code.went).toEqual(["/code/sessions/s1"]);
  });

  it("offers the product's sources, and starts a session on the picked ones", async () => {
    const { store, client, calls } = listing(new MemStorage(), () => [coding("coding-1", { sources: [{ id: "/w/a", name: "a" }, { id: "/w/b", name: "b" }] })], codeList);
    const a = { id: "/w/a", name: "a", detail: "/w/a", branch: "main" };
    let asked = 0;
    client.listProducts = async () => {
      if (++asked === 1) throw new ConnectError("down", Code.Unavailable);
      return { products: [{ name: "chat", sources: [] }, { name: "coding", sources: [a] }] };
    };
    expect(store.sources()).toBe(null);
    await store.refresh();
    expect(store.sources()).toBe(null);
    expect(store.stale()).toBe(true);
    await store.refresh();
    await store.refresh();
    expect(store.stale()).toBe(false);
    expect(store.sources()).toEqual([a]);
    expect(asked).toBe(2);
    expect(store.rows[0].sources).toBe("a, b");
    await store.start(["/w/a"]);
    expect(calls[0].req).toEqual({ product: "coding", sourceIds: ["/w/a"] });
  });

  it("says which sessions work in a source now", async () => {
    const on = (id: string, title: string, status: SessionStatus, ...ids: string[]) => coding(id, { title, status, sources: ids.map((x) => ({ id: x, name: x })) });
    const { store } = listing(new MemStorage(), () => [
      on("coding-1", "Fix sum", SessionStatus.RUNNING, "/w/a", "/w/b"),
      on("coding-2", "Fix max", SessionStatus.WAITING, "/w/b"),
      on("coding-3", "Last week", SessionStatus.IDLE, "/w/a", "/w/c"),
    ], codeList);
    await store.refresh();
    expect(store.workingIn("/w/a")).toEqual(["Fix sum"]);
    expect(store.workingIn("/w/b")).toEqual(["Fix sum", "Fix max"]);
    expect(store.workingIn("/w/c")).toEqual([]);
  });

  it("doesn't ask what a new session can have on a session's page", async () => {
    const { store, client } = listing(new MemStorage(), () => [coding("coding-1")], at(codeList, "coding-1"));
    let asked = 0;
    client.listProducts = async () => (asked++, { products: [], presets: [] });
    await store.refresh();
    expect(asked).toBe(0);
  });

  it("offers the server's presets on every list, and starts a session with the picked one", async () => {
    for (const page of [chatList, codeList]) {
      const { store, client } = listing(new MemStorage(), () => [coding("coding-1", { preset: { name: "reviewer" } })], page);
      const reviewer = { name: "reviewer", description: "Can't edit" };
      const created: any[] = [];
      client.listProducts = async () => ({ products: [{ name: "coding", sources: [] }], presets: [reviewer] });
      client.createSession = async (req: any) => (created.push(req), { sessionId: "x" });
      expect(store.presets()).toEqual([]);
      await store.refresh();
      expect(store.presets()).toEqual([reviewer]);
      await store.start([], "reviewer");
      await store.start();
      expect(created.map((r) => r.preset?.name)).toEqual(["reviewer", undefined]);
      if (page === codeList) expect(store.rows[0].preset).toBe("reviewer");
    }
  });

  it("takes a server without ListProducts as one with nothing to pick", async () => {
    const { store, client } = listing(new MemStorage(), () => [], codeList);
    client.listProducts = async () => {
      throw new ConnectError("no such method", Code.Unimplemented);
    };
    await store.refresh();
    expect(store.stale()).toBe(false);
    expect(store.sources()).toEqual([]);
  });

  it("stays put and says why when a session can't start", async () => {
    const { store, client, went } = listing(new MemStorage(), () => []);
    client.createSession = async () => {
      throw new ConnectError("no model", Code.FailedPrecondition);
    };
    await store.start();
    expect(went).toEqual([]);
    expect(store.error()).toBe("no model");
    expect(store.busy()).toBe(false);
  });

  it("says when another client deleted the session on the page", async () => {
    let list = [session("a"), session("default")];
    const { store } = listing(new MemStorage(), () => list, at(chatList, "a"));
    await store.refresh();
    expect(store.problem()).toBe("");
    list = [session("default")];
    await store.refresh();
    expect(store.problem()).toBe("gone");
  });

  it("deletes a session on the server", async () => {
    let list = [session("a"), session("b"), session("default")];
    const { store, client } = listing(new MemStorage(), () => list);
    client.deleteSession = async ({ sessionId }: any) => {
      list = list.filter((x) => x.sessionId !== sessionId);
    };
    await store.refresh();
    await store.remove("b");
    expect(store.rows.map((r) => r.id)).toEqual(["a", "default"]);
  });

  it("keeps a session that the server couldn't delete", async () => {
    const { store, client } = listing(new MemStorage(), () => [session("a")]);
    client.deleteSession = async () => {
      throw new ConnectError("this store can't delete", Code.Unimplemented);
    };
    await store.refresh();
    await store.remove("a");
    expect(store.rows.length).toBe(1);
    expect(store.error()).toContain("can't delete");
  });

  it("shows a session again that an older page had hidden", async () => {
    const st = new MemStorage();
    st.setItem(SETTINGS_KEY, JSON.stringify({ closed: ["a"] }));
    const { store } = listing(st, () => [session("a")]);
    await store.refresh();
    expect(store.rows.length).toBe(1);
  });

  it("renames on the server, and only the title", async () => {
    const { store, client, calls } = listing(new MemStorage(), () => [session("a", { title: "old" })]);
    await store.refresh();
    expect(await store.rename("a", "  new ")).toBe(true);
    expect(calls).toEqual([{ method: "updateSession", req: { sessionId: "a", session: { title: "new" }, updateMask: { paths: ["title"] } } }]);
    expect(store.rows[0].title).toBe("new");
    expect(await store.rename("a", "  ")).toBe(false);
    client.updateSession = async () => {
      throw new ConnectError("no", Code.PermissionDenied);
    };
    expect(await store.rename("a", "other")).toBe(false);
    expect(store.rows[0].title).toBe("new");
    expect(store.error()).toBe("no");
  });

  it("asks for the token when the server wants one", async () => {
    const { store } = listing(new MemStorage(), () => {
      throw new ConnectError("", Code.Unauthenticated);
    });
    await store.refresh();
    expect(store.problem()).toBe("token");
  });

  it("says how long ago in one unit", () => {
    expect([0, 59, 60, 3599, 3600, 86400 * 2].map((s) => ago(0, s * 1000))).toEqual(["now", "now", "1m", "59m", "1h", "2d"]);
  });
});

describe("scoped", () => {
  it("adds the session id to session calls only, keeping an explicit one", async () => {
    const seen: Record<string, any> = {};
    const client: any = {
      submit: async (req: any) => (seen.submit = req),
      closeSession: async (req: any) => (seen.close = req),
      createSession: async (req: any) => (seen.create = req),
      resizeProcess: async (req: any) => (seen.resize = req),
      writeProcess: async (req: any) => (seen.write = req),
    };
    const c: any = scoped(client, "s9");
    await c.submit({ input: "hi" });
    await c.closeSession({ sessionId: "other" });
    await c.createSession({});
    expect(seen.submit).toEqual({ input: "hi", sessionId: "s9" });
    expect(seen.close).toEqual({ sessionId: "other" });
    expect(seen.create).toEqual({});
    await c.resizeProcess({ processId: "p1", cols: 80, rows: 24 });
    await c.writeProcess({ processId: "p1", data: "q" });
    expect(seen.resize.sessionId).toBe("s9");
    expect(seen.write.sessionId).toBe("s9");
  });
});
