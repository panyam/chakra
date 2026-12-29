import { createSignal, type Accessor } from "solid-js";
import { createStore, reconcile } from "solid-js/store";
import { timestampMs } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError, type Client } from "@connectrpc/connect";
import { SessionStatus, type HostService, type Session } from "@panyam/chakra-web";
import { loadSettings, saveSettings, type ProviderEntry, type SessionEntry, type Settings, type SettingsStorage } from "./settings.js";

// Problem is why the page can't show a session yet, which the Sessions panel
// explains and the layouts use to open it: the server wants an access token,
// there's no session yet, or the active one is gone (the server restarted, and
// sessions live in its memory).
export type Problem = "" | "token" | "no-session" | "gone";

// DEFAULT_ID is the server's own session, which the chat page shows when no
// other one is active. Requests reach it with an empty session_id.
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
  // kind is the profile ("" for chat), and path the page that shows it.
  kind: string;
  path: string;
  // provider is the browser's provider that the session runs on, on a server
  // that keeps sessions private.
  provider: string;
}

export interface SessionsStore {
  settings: Accessor<Settings>;
  // rows is the list. A row object lives as long as its session is listed, so
  // a row that is being edited survives a refresh.
  rows: SessionRow[];
  source: Accessor<ListSource>;
  // stale is true when the last refresh failed. The rows are then the ones
  // from before it.
  stale: Accessor<boolean>;
  // showing says whether the page shows session id.
  showing: (id: string) => boolean;
  problem: Accessor<Problem>;
  error: Accessor<string>;
  busy: Accessor<boolean>;
  // diagnose turns the page's first status call's failure into a Problem.
  diagnose: (err: unknown) => void;
  setToken: (token: string) => void;
  saveProvider: (p: ProviderEntry) => void;
  removeProvider: (id: string) => void;
  // start opens a new session of this page's kind on the server's own model.
  start: () => Promise<void>;
  // create does so on one of the browser's providers. A server with its own
  // model refuses that.
  create: (label: string, providerId: string) => Promise<void>;
  switchTo: (id: string) => void;
  // rename sets a session's title for every client. It returns false, and sets
  // error, when the server refuses.
  rename: (id: string, title: string) => Promise<boolean>;
  // remove deletes a session and its history for good.
  remove: (id: string) => Promise<void>;
  // activeId is the session this page shows: the chat page's active one, or
  // on a profile's page (/code/) that profile's.
  activeId: () => string;
  // ensureProfile creates a session of this page's profile when the page has
  // none, makes it active and reloads. It does nothing on the chat page.
  ensureProfile: () => Promise<void>;
  // refresh reads the server's list, so every client shows the same one.
  refresh: () => Promise<void>;
}

// PageInfo says which page this is: the chat page has no profile, and a
// profile's page (such as /code/ for "coding") names it.
export interface PageInfo {
  profile: string;
  path: string;
}

// createSessionsStore manages the browser's settings and the session lifecycle.
// client must carry the token but no session scope. Changing the active session
// or the token reloads the page (reload), so every panel and the Watch stream
// start over against the new session: simpler than rebinding them live, and a
// session's Watch replays its whole history anyway.
export function createSessionsStore(
  client: Client<typeof HostService>,
  storage: SettingsStorage | null,
  reload: () => void = () => location.reload(),
  page: PageInfo = { profile: "", path: "/" },
  navigate: (path: string) => void = (p) => location.assign(p),
): SessionsStore {
  const [settings, setSettings] = createSignal(loadSettings(storage));
  const [problem, setProblem] = createSignal<Problem>("");
  const [error, setError] = createSignal("");
  const [busy, setBusy] = createSignal(false);
  const [source, setSource] = createSignal<ListSource>("");
  const [stale, setStale] = createSignal(false);
  const [rows, setRows] = createStore<SessionRow[]>([]);

  const update = (fn: (s: Settings) => Settings): Settings => {
    const next = fn(settings());
    setSettings(next);
    saveSettings(storage, next);
    if (source() !== "server") showOwn();
    return next;
  };
  const show = (next: SessionRow[]) => setRows(reconcile(next, { key: "id" }));
  const showOwn = () => show(settings().sessions.map(ownRow));
  showOwn();

  const report = (e: unknown) => {
    const ce = ConnectError.from(e);
    if (ce.code === Code.Unauthenticated) setProblem("token");
    setError(ce.rawMessage || ce.message);
  };

  // activeOf is the active session for a profile ("" is chat).
  const activeOf = (s: Settings, profile: string): string => (profile ? (s.activeProfiles[profile] ?? "") : s.active);
  const withActive = (s: Settings, profile: string, id: string): Settings =>
    profile ? { ...s, activeProfiles: { ...s.activeProfiles, [profile]: id } } : { ...s, active: id };
  const activeId = () => activeOf(settings(), page.profile);

  const ensureProfile = async (): Promise<void> => {
    if (!page.profile || activeId()) return;
    setBusy(true);
    setError("");
    try {
      const resp = await client.createSession({ profile: page.profile });
      const id = resp.sessionId;
      update((s) =>
        withActive(
          {
            ...s,
            sessions: [
              ...s.sessions,
              { id, label: `${page.profile} ${s.sessions.filter((x) => x.profile === page.profile).length + 1}`, provider: page.profile, created: Date.now(), profile: page.profile, path: page.path },
            ],
          },
          page.profile,
          id,
        ),
      );
      reload();
    } catch (e) {
      report(e);
      setProblem("no-session");
    } finally {
      setBusy(false);
    }
  };

  const diagnose = (e: unknown): void => {
    const code = ConnectError.from(e).code;
    if (code === Code.Unauthenticated) {
      setProblem("token");
    } else if (code === Code.NotFound && page.profile) {
      // A profile's page starts a fresh session of its own kind rather than
      // asking: the server restarted, and the browser has nothing to pick.
      const gone = activeId();
      update((s) => withActive({ ...s, sessions: s.sessions.filter((x) => x.id !== gone) }, page.profile, ""));
      void ensureProfile();
    } else if (code === Code.NotFound) {
      if (settings().active) {
        const gone = settings().active;
        update((s) => ({ ...s, active: "", sessions: s.sessions.filter((x) => x.id !== gone) }));
        setProblem("gone");
      } else {
        setProblem("no-session");
      }
    }
  };

  const start = async (): Promise<void> => {
    setBusy(true);
    setError("");
    try {
      const { sessionId } = await client.createSession({ profile: page.profile });
      update((s) => withActive(s, page.profile, sessionId));
      reload();
    } catch (e) {
      report(e);
    } finally {
      setBusy(false);
    }
  };

  const create = async (label: string, providerId: string): Promise<void> => {
    const p = settings().providers.find((x) => x.id === providerId);
    if (!p) {
      setError("pick a provider first");
      return;
    }
    setBusy(true);
    setError("");
    try {
      const resp = await client.createSession({
        provider: { type: p.type, baseUrl: p.baseUrl, model: p.model, apiKey: p.apiKey },
      });
      const id = resp.sessionId;
      update((s) => ({
        ...s,
        active: id,
        sessions: [...s.sessions, { id, label: label.trim() || `${p.label} ${s.sessions.length + 1}`, provider: p.label, created: Date.now() }],
      }));
      reload();
    } catch (e) {
      report(e);
    } finally {
      setBusy(false);
    }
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
    const wasActive = activeId() === id;
    const next = rows.find((x) => x.id !== id && x.kind === page.profile)?.id ?? "";
    update((s) => {
      s = { ...s, sessions: s.sessions.filter((x) => x.id !== id) };
      return wasActive ? withActive(s, page.profile, next === DEFAULT_ID ? "" : next) : s;
    });
    if (wasActive) reload();
    else await refresh();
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
    const active = activeId();
    if (active && !problem() && !list.some((x) => x.sessionId === active)) setProblem("gone");
  };

  const showing = (id: string) => !problem() && id === (activeId() || (page.profile ? "" : DEFAULT_ID));

  return {
    settings,
    rows,
    source,
    stale,
    showing,
    problem,
    error,
    busy,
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
    switchTo: (id) => {
      // A session of another kind lives on its own page, so switching to it
      // opens that page with it active.
      if (showing(id)) return;
      const row = rows.find((x) => x.id === id);
      const kind = row?.kind ?? "";
      update((s) => withActive(s, kind, id === DEFAULT_ID ? "" : id));
      if (kind === page.profile) reload();
      else navigate(row?.path ?? "/");
    },
    rename,
    remove,
    activeId,
    ensureProfile,
    refresh,
  };
}

function serverRow(s: Session): SessionRow {
  return {
    id: s.sessionId,
    title: s.title || (s.sessionId === DEFAULT_ID ? "Default session" : "(no title)"),
    status: s.status === SessionStatus.RUNNING ? "running" : s.status === SessionStatus.WAITING ? "waiting" : "",
    updated: s.updatedAt ? timestampMs(s.updatedAt) : 0,
    kind: s.profile,
    path: s.path || "/",
    provider: "",
  };
}

function ownRow(s: SessionEntry): SessionRow {
  return { id: s.id, title: s.label, status: "", updated: 0, kind: s.profile ?? "", path: s.path ?? "/", provider: s.provider };
}

// ago is how long before now ms was, as short as "5m".
export function ago(ms: number, now = Date.now()): string {
  const min = Math.floor((now - ms) / 60_000);
  if (min < 1) return "now";
  if (min < 60) return `${min}m`;
  if (min < 24 * 60) return `${Math.floor(min / 60)}h`;
  return `${Math.floor(min / (24 * 60))}d`;
}
