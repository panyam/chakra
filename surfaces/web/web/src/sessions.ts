import { createSignal, type Accessor } from "solid-js";
import { createStore, reconcile } from "solid-js/store";
import { timestampMs } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError, type Client } from "@connectrpc/connect";
import { SessionStatus, type HostService, type Preset, type Session, type SessionSource } from "@panyam/chakra-web";
import { loadSettings, saveSettings, type ProviderEntry, type SessionEntry, type Settings, type SettingsStorage } from "./settings.js";

// Problem is why the page can't show its sessions: the server wants an access
// token, or the session in the URL is gone (someone deleted it, or the server
// restarted without a session store).
export type Problem = "" | "token" | "gone";

// DEFAULT_ID is the session the server starts with. It can't be deleted.
export const DEFAULT_ID = "default";

// ListSource says where the list comes from. A server that keeps sessions
// private refuses to list them, and the browser then shows the ones it made.
// It is "" until the server has answered.
export type ListSource = "" | "server" | "browser";

// SessionRow is one line of the list.
export interface SessionRow {
  id: string;
  title: string;
  status: "" | "running" | "waiting";
  // updated is when the session last had a turn, in ms, or 0 when unknown.
  updated: number;
  // kind is the product that built the session, or "" for chat.
  kind: string;
  // product is the one whose pages show the session. It is kind, or "" for
  // a kind with no pages, which chat shows.
  product: string;
  // provider is the browser's provider that the session runs on, on a server
  // that keeps sessions private.
  provider: string;
  // sources names what the session works on, such as "chakra/main, mcpkit".
  sources: string;
  // sourceIds and sourceNames go together, primary first.
  sourceIds: string[];
  sourceNames: string[];
  // preset is how the session's agent behaves, or "" for the server's default.
  preset: string;
}

// PageInfo is what the server wrote on the page: which page it is, and the
// product and session it shows. query is the ?layout= to keep on links.
export interface PageInfo {
  page: "home" | "list" | "session";
  // product is whose page this is, or "" for chat and on the home page.
  product: string;
  // base is where the product's pages are, such as "/code/".
  base: string;
  sessionId: string;
  query: string;
}

export interface SessionsStore {
  page: PageInfo;
  settings: Accessor<Settings>;
  // rows is the list: this product's sessions, or every one on the home page.
  // A row object lives as long as its session is listed, so a row that is
  // being edited survives a refresh.
  rows: SessionRow[];
  source: Accessor<ListSource>;
  // stale is true when the last refresh failed. The rows are then the ones
  // from before it.
  stale: Accessor<boolean>;
  problem: Accessor<Problem>;
  error: Accessor<string>;
  busy: Accessor<boolean>;
  // sources is what a new session of this product can work on. It is null
  // until the server has said, and empty when there is nothing to pick.
  sources: Accessor<SessionSource[] | null>;
  // presets are how a new session's agent can behave. Empty until the server
  // has said, and when there is nothing to pick.
  presets: Accessor<Preset[]>;
  // workingIn is the titles of the listed sessions that are running on a
  // source, or waiting for an answer there.
  workingIn: (sourceId: string) => string[];
  // waiting counts the listed sessions that wait for an answer, without the
  // one on this page.
  waiting: () => number;
  // listHref and sessionHref are the product's pages.
  listHref: string;
  sessionHref: (id: string) => string;
  // diagnose turns the session page's failed first call into a Problem.
  diagnose: (err: unknown) => void;
  setToken: (token: string) => void;
  saveProvider: (p: ProviderEntry) => void;
  removeProvider: (id: string) => void;
  // start makes a session of this product on the server's own model, and opens
  // its page. sourceIds are the picked sources, primary first, and preset is the
  // picked preset, or "" for the server's default.
  start: (sourceIds?: string[], preset?: string) => Promise<void>;
  // create does so on one of the browser's providers. A server with its own
  // model refuses that.
  create: (label: string, providerId: string) => Promise<void>;
  // rename sets a session's title for every client. It returns false, and sets
  // error, when the server refuses.
  rename: (id: string, title: string) => Promise<boolean>;
  // remove deletes a session and its history for good.
  remove: (id: string) => Promise<void>;
  // refresh reads the server's list, so every client shows the same one.
  refresh: () => Promise<void>;
}

// createSessionsStore manages the browser's settings and the session lifecycle.
// client must have the token but no session scope. A new session opens with
// navigate, and a new token reloads the page.
export function createSessionsStore(
  client: Client<typeof HostService>,
  storage: SettingsStorage | null,
  page: PageInfo,
  navigate: (path: string) => void = (p) => location.assign(p),
  reload: () => void = () => location.reload(),
): SessionsStore {
  const [settings, setSettings] = createSignal(loadSettings(storage));
  const [problem, setProblem] = createSignal<Problem>("");
  const [error, setError] = createSignal("");
  const [busy, setBusy] = createSignal(false);
  const [source, setSource] = createSignal<ListSource>("");
  const [stale, setStale] = createSignal(false);
  const [sources, setSources] = createSignal<SessionSource[] | null>(page.product ? null : []);
  const [presets, setPresets] = createSignal<Preset[]>([]);
  const [rows, setRows] = createStore<SessionRow[]>([]);

  const listHref = `${page.base}sessions${page.query}`;
  const sessionHref = (id: string) => `${page.base}sessions/${encodeURIComponent(id)}${page.query}`;

  const update = (fn: (s: Settings) => Settings): void => {
    const next = fn(settings());
    setSettings(next);
    saveSettings(storage, next);
    if (source() !== "server") showOwn();
  };
  const show = (all: SessionRow[]) =>
    setRows(reconcile(page.page === "home" ? all : all.filter((r) => r.product === page.product), { key: "id" }));
  const showOwn = () => show(settings().sessions.map(ownRow));
  showOwn();

  const report = (e: unknown) => {
    const ce = ConnectError.from(e);
    if (ce.code === Code.Unauthenticated) setProblem("token");
    setError(ce.rawMessage || ce.message);
  };

  const forget = (id: string) => update((s) => ({ ...s, sessions: s.sessions.filter((x) => x.id !== id) }));

  const diagnose = (e: unknown): void => {
    const code = ConnectError.from(e).code;
    if (code === Code.Unauthenticated) setProblem("token");
    else if (code === Code.NotFound) {
      forget(page.sessionId);
      setProblem("gone");
    } else report(e);
  };

  // open makes a session with create and goes to its page.
  const open = async (create: () => Promise<string>): Promise<void> => {
    setBusy(true);
    setError("");
    try {
      navigate(sessionHref(await create()));
    } catch (e) {
      report(e);
    } finally {
      setBusy(false);
    }
  };

  const start = (sourceIds: string[] = [], preset = "") =>
    open(
      async () =>
        (await client.createSession({ product: page.product, ...(sourceIds.length ? { sourceIds } : {}), ...(preset ? { preset: { name: preset } } : {}) })).sessionId,
    );

  // readChoices asks once what a new session can have. The next refresh asks
  // again after a failure.
  let asked = false;
  const readChoices = async (): Promise<void> => {
    if (page.page !== "list" || asked) return;
    try {
      const { products, presets } = await client.listProducts({});
      asked = true;
      setPresets(presets ?? []);
      setSources(products.find((p) => p.name === page.product)?.sources ?? []);
    } catch (e) {
      // A server from before ListProducts has nothing to pick.
      asked = ConnectError.from(e).code === Code.Unimplemented;
      if (asked) setSources([]);
      // Without the sources a session can't start. Without presets it can.
      else if (sources() === null) setStale(true);
    }
  };

  const create = async (label: string, providerId: string): Promise<void> => {
    const p = settings().providers.find((x) => x.id === providerId);
    if (!p) {
      setError("pick a provider first");
      return;
    }
    await open(async () => {
      const { sessionId: id } = await client.createSession({
        provider: { type: p.type, baseUrl: p.baseUrl, model: p.model, apiKey: p.apiKey },
      });
      update((s) => ({
        ...s,
        sessions: [...s.sessions, { id, label: label.trim() || `${p.label} ${s.sessions.length + 1}`, provider: p.label, created: Date.now() }],
      }));
      return id;
    });
  };

  const rename = async (id: string, title: string): Promise<boolean> => {
    title = title.trim();
    if (!title) return false;
    setError("");
    try {
      await client.updateSession({ sessionId: id, session: { title }, updateMask: { paths: ["title"] } });
    } catch (e) {
      report(e);
      return false;
    }
    update((s) => ({ ...s, sessions: s.sessions.map((x) => (x.id === id ? { ...x, label: title } : x)) }));
    setRows((r) => r.id === id, "title", title);
    return true;
  };

  const remove = async (id: string): Promise<void> => {
    setError("");
    try {
      await client.deleteSession({ sessionId: id });
    } catch (e) {
      // Already gone on the server is fine: drop it here too.
      if (ConnectError.from(e).code !== Code.NotFound) {
        report(e);
        return;
      }
    }
    forget(id);
    await refresh();
  };

  let refreshing: Promise<void> | null = null;
  const refresh = (): Promise<void> => (refreshing ??= readList().finally(() => (refreshing = null)));

  const readList = async (): Promise<void> => {
    if (source() === "browser") return;
    let list: Session[];
    try {
      list = (await client.listSessions({})).sessions;
    } catch (e) {
      const code = ConnectError.from(e).code;
      if (code === Code.PermissionDenied) {
        setSource("browser");
        showOwn();
      } else if (code === Code.Unauthenticated) {
        setProblem("token");
      } else {
        setStale(true);
      }
      return;
    }
    setSource("server");
    setStale(false);
    // The server has the list now, so the browser's copy can go.
    if (settings().sessions.length) update((s) => ({ ...s, sessions: [] }));
    show(list.map(serverRow));
    await readChoices();
    if (page.sessionId && !problem() && !list.some((x) => x.sessionId === page.sessionId)) setProblem("gone");
  };

  return {
    page,
    settings,
    rows,
    source,
    stale,
    problem,
    error,
    busy,
    sources,
    presets,
    workingIn: (id) => rows.filter((r) => r.status !== "" && r.sourceIds.includes(id)).map((r) => r.title),
    waiting: () => rows.filter((r) => r.status === "waiting" && r.id !== page.sessionId).length,
    listHref,
    sessionHref,
    diagnose,
    setToken: (token) => {
      update((s) => ({ ...s, token: token.trim() }));
      reload();
    },
    saveProvider: (p) =>
      update((s) => ({
        ...s,
        providers: s.providers.some((x) => x.id === p.id) ? s.providers.map((x) => (x.id === p.id ? p : x)) : [...s.providers, p],
      })),
    removeProvider: (id) => update((s) => ({ ...s, providers: s.providers.filter((x) => x.id !== id) })),
    start,
    create,
    rename,
    remove,
    refresh,
  };
}

function serverRow(s: Session): SessionRow {
  return {
    id: s.sessionId,
    title: s.title || (s.sessionId === DEFAULT_ID ? "Default session" : "(no title)"),
    status: s.status === SessionStatus.RUNNING ? "running" : s.status === SessionStatus.WAITING ? "waiting" : "",
    updated: s.updatedAt ? timestampMs(s.updatedAt) : 0,
    kind: s.product,
    product: s.path ? s.product : "",
    provider: "",
    sources: (s.sources ?? []).map((x) => x.name).join(", "),
    sourceIds: (s.sources ?? []).map((x) => x.id),
    sourceNames: (s.sources ?? []).map((x) => x.name),
    preset: s.preset?.name ?? "",
  };
}

function ownRow(s: SessionEntry): SessionRow {
  const kind = s.product ?? "";
  return { id: s.id, title: s.label, status: "", updated: 0, kind, product: kind, provider: s.provider, sources: "", sourceIds: [], sourceNames: [], preset: "" };
}

// ago is how long before now ms was, as short as "5m".
export function ago(ms: number, now = Date.now()): string {
  const min = Math.floor((now - ms) / 60_000);
  if (min < 1) return "now";
  if (min < 60) return `${min}m`;
  if (min < 24 * 60) return `${Math.floor(min / 60)}h`;
  return `${Math.floor(min / (24 * 60))}d`;
}
