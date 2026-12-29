import { For, Show, createSignal, untrack } from "solid-js";
import { SolidIsland } from "@panyam/tsappkit-solid";
import { DEFAULT_ID, ago, type ListSource, type SessionRow, type SessionsStore } from "./sessions.js";
import { PROVIDER_TYPES, maskKey, newId } from "./settings.js";

// SessionsPanel lists the server's sessions, and holds the browser's own state:
// the providers it has keys for and the server's access token. Those are stored
// in this browser only. A key leaves it only inside the CreateSession that
// starts a session with it.

const PROBLEM_TEXT: Record<string, string> = {
  token: "This server needs its access token. Paste it below.",
  "no-session": "No session yet. Start one below.",
  gone: "That session is gone. Someone deleted it, or the server restarted without a session store.",
};

function problemText(problem: string, source: ListSource): string {
  if (problem === "no-session" && source === "browser") return "No session yet. Add a provider, then start a session with it.";
  return PROBLEM_TEXT[problem];
}

function ProviderForm(props: { store: SessionsStore }) {
  const [label, setLabel] = createSignal("");
  const [type, setType] = createSignal<string>("anthropic");
  const [model, setModel] = createSignal("");
  const [apiKey, setApiKey] = createSignal("");
  const [baseUrl, setBaseUrl] = createSignal("");
  const demo = () => type() === "demo";
  const ready = () => demo() || (model().trim() !== "" && label().trim() !== "");

  const save = () => {
    props.store.saveProvider({
      id: newId(),
      label: label().trim() || type(),
      type: type(),
      model: model().trim(),
      apiKey: apiKey().trim(),
      baseUrl: baseUrl().trim(),
    });
    setLabel("");
    setModel("");
    setApiKey("");
    setBaseUrl("");
  };

  return (
    <div class="ss-form">
      <label class="ss-field">
        <span>Type</span>
        <select class="ss-input" value={type()} onChange={(e) => setType(e.currentTarget.value)}>
          <For each={PROVIDER_TYPES}>{(t) => <option value={t}>{t}</option>}</For>
        </select>
      </label>
      <label class="ss-field">
        <span>Name</span>
        <input class="ss-input" value={label()} placeholder={demo() ? "demo" : "e.g. my anthropic key"} onInput={(e) => setLabel(e.currentTarget.value)} />
      </label>
      <Show when={!demo()}>
        <label class="ss-field">
          <span>Model</span>
          <input class="ss-input" value={model()} placeholder="model id" onInput={(e) => setModel(e.currentTarget.value)} />
        </label>
        <label class="ss-field">
          <span>API key</span>
          <input class="ss-input" type="password" autocomplete="off" value={apiKey()} onInput={(e) => setApiKey(e.currentTarget.value)} />
        </label>
        <label class="ss-field">
          <span>Base URL</span>
          <input class="ss-input" value={baseUrl()} placeholder="optional: the type's default" onInput={(e) => setBaseUrl(e.currentTarget.value)} />
        </label>
      </Show>
      <button type="button" class="ss-btn ss-primary" disabled={!ready()} onClick={save}>
        Save provider
      </button>
    </div>
  );
}

function NewSession(props: { store: SessionsStore }) {
  const s = props.store;
  const [label, setLabel] = createSignal("");
  const [provider, setProvider] = createSignal("");
  const chosen = () => provider() || s.settings().providers[0]?.id || "";
  return (
    <div class="ss-form">
      <label class="ss-field">
        <span>Provider</span>
        <select class="ss-input" value={chosen()} onChange={(e) => setProvider(e.currentTarget.value)}>
          <For each={s.settings().providers}>
            {(p) => <option value={p.id}>{p.label}{p.model ? ` · ${p.model}` : ""}</option>}
          </For>
        </select>
      </label>
      <label class="ss-field">
        <span>Name</span>
        <input class="ss-input" value={label()} placeholder="optional" onInput={(e) => setLabel(e.currentTarget.value)} />
      </label>
      <button type="button" class="ss-btn ss-primary" disabled={!chosen() || s.busy()} onClick={() => void s.create(label(), chosen())}>
        {s.busy() ? "Starting…" : "Start session"}
      </button>
    </div>
  );
}

// Providers holds the browser's keys, for a server that has none. A server
// with its own model takes no provider, so the panel leaves this out there.
function Providers(props: { store: SessionsStore }) {
  const s = props.store;
  return (
    <>
      <Show when={s.settings().providers.length > 0}>
        <NewSession store={s} />
      </Show>

      <div class="mem-section-label">Providers</div>
      <For each={s.settings().providers}>
        {(p) => (
          <div class="ss-row">
            <div class="ss-row-main">
              <span class="ss-name">{p.label}</span>
              <span class="ss-sub">
                {p.type}
                {p.model ? ` · ${p.model}` : ""}
                {p.type !== "demo" ? ` · ${maskKey(p.apiKey)}` : ""}
              </span>
            </div>
            <button type="button" class="ss-btn" onClick={() => s.removeProvider(p.id)}>
              Remove
            </button>
          </div>
        )}
      </For>
      <ProviderForm store={s} />
      <div class="ss-note">Keys stay in this browser. A key goes to the server only to start a session, and lives in that session's memory until it ends.</div>
    </>
  );
}

const STATUS_TEXT = { "": "", running: "running", waiting: "waiting for an answer" };

function Rename(props: { store: SessionsStore; row: SessionRow; done: () => void }) {
  // The input starts from the title now, and a refresh doesn't change it.
  const [title, setTitle] = createSignal(untrack(() => props.row.title));
  const save = async () => {
    if (await props.store.rename(props.row.id, title())) props.done();
  };
  return (
    <form
      class="ss-rename"
      onSubmit={(e) => {
        e.preventDefault();
        void save();
      }}
      onKeyDown={(e) => {
        if (e.key === "Escape") props.done();
      }}
    >
      <input
        class="ss-input"
        aria-label="Session title"
        value={title()}
        ref={(el) => queueMicrotask(() => el.select())}
        onInput={(e) => setTitle(e.currentTarget.value)}
      />
      <button type="submit" class="ss-btn ss-primary" disabled={!title().trim()}>
        Save
      </button>
      <button type="button" class="ss-btn" onClick={() => props.done()}>
        Cancel
      </button>
    </form>
  );
}

function Row(props: { store: SessionsStore; row: SessionRow }) {
  const s = props.store;
  // Deleting can't be undone, so it takes a second click.
  const [mode, setMode] = createSignal<"" | "rename" | "delete">("");
  const detail = () =>
    [
      STATUS_TEXT[props.row.status],
      s.showing(props.row.id) ? "showing" : "",
      props.row.kind,
      props.row.provider,
      props.row.updated ? ago(props.row.updated) : "",
    ]
      .filter(Boolean)
      .join(" · ");
  return (
    <div class="ss-row" data-session={props.row.id} data-status={props.row.status} classList={{ "ss-active": s.showing(props.row.id) }}>
      <Show when={mode() !== "rename"} fallback={<Rename store={s} row={props.row} done={() => setMode("")} />}>
        <button type="button" class="ss-row-main" title={props.row.title} onClick={() => s.switchTo(props.row.id)}>
          <span class="ss-name">{props.row.title}</span>
          <span class="ss-sub">{detail()}</span>
        </button>
        <Show
          when={mode() === "delete"}
          fallback={
            <>
              <button type="button" class="ss-btn" onClick={() => setMode("rename")}>
                Rename
              </button>
              <Show when={props.row.id !== DEFAULT_ID}>
                <button type="button" class="ss-btn" onClick={() => setMode("delete")}>
                  Delete
                </button>
              </Show>
            </>
          }
        >
          <button type="button" class="ss-btn ss-danger" onClick={() => void s.remove(props.row.id).then(() => setMode(""))}>
            Delete for good
          </button>
          <button type="button" class="ss-btn" onClick={() => setMode("")}>
            Keep
          </button>
        </Show>
      </Show>
    </div>
  );
}

export function Sessions(props: { store: SessionsStore }) {
  const s = props.store;
  const [token, setToken] = createSignal(s.settings().token);
  // The token form moves to the top when the server is asking for it, since
  // nothing else on the panel works until it's in.
  const tokenSection = () => (
    <>
      <div class="mem-section-label">Access token</div>
      <div class="ss-form">
        <input class="ss-input" type="password" autocomplete="off" value={token()} placeholder="only if the server asks for one" onInput={(e) => setToken(e.currentTarget.value)} />
        <button type="button" class="ss-btn" disabled={token() === s.settings().token} onClick={() => s.setToken(token())}>
          Save token
        </button>
      </div>
    </>
  );
  return (
    <div class="obs ss">
      <Show when={s.problem()}>{(p) => <div class="ss-banner">{problemText(p(), s.source())}</div>}</Show>
      <Show when={s.error()}>{(e) => <div class="ss-error">{e()}</div>}</Show>
      <Show when={s.problem() === "token"}>{tokenSection()}</Show>

      <div class="ss-head">
        <div class="mem-section-label">Sessions</div>
        <Show when={s.source() === "server"}>
          <button type="button" class="ss-btn" disabled={s.busy()} onClick={() => void s.start()}>
            {s.busy() ? "Starting…" : "New session"}
          </button>
        </Show>
      </div>
      <Show when={s.stale()}>
        <div class="ss-error">The server didn't answer. This list may be old.</div>
      </Show>
      <For each={s.rows} fallback={<div class="obs-empty">None yet.</div>}>
        {(x) => <Row store={s} row={x} />}
      </For>
      <Show when={s.source() === "browser"}>
        <Providers store={s} />
      </Show>

      <Show when={s.problem() !== "token"}>{tokenSection()}</Show>
      <div class="ss-note">The token stays in this browser.</div>
    </div>
  );
}

export function sessionsIsland(el: HTMLElement, store: SessionsStore): SolidIsland {
  const island = new SolidIsland("sessions", el, () => <Sessions store={store} />, null);
  island.activate();
  return island;
}
