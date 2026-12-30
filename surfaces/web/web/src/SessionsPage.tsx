import { For, Show, createSignal, untrack } from "solid-js";
import { SolidIsland } from "@panyam/tsappkit-solid";
import type { EventBus } from "@panyam/tsappkit";
import type { SessionSource } from "@panyam/chakra-web";
import { DEFAULT_ID, ago, type SessionRow, type SessionsStore } from "./sessions.js";
import { PROVIDER_TYPES, maskKey, newId } from "./settings.js";

// SessionsPage is a product's list of sessions. It also holds the browser's own
// state: the providers it has keys for and the server's access token. Those are
// stored in this browser only. A key leaves it only inside the CreateSession
// that starts a session with it.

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
// with its own model takes no provider, so the page leaves this out there.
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
      props.row.kind === s.page.profile ? "" : props.row.kind,
      props.row.provider,
      props.row.sources,
      props.row.updated ? ago(props.row.updated) : "",
    ]
      .filter(Boolean)
      .join(" · ");
  return (
    <div class="ss-row" data-session={props.row.id} data-status={props.row.status}>
      <Show when={mode() !== "rename"} fallback={<Rename store={s} row={props.row} done={() => setMode("")} />}>
        <a class="ss-row-main" title={props.row.title} href={s.sessionHref(props.row.id)}>
          <span class="ss-name">{props.row.title}</span>
          <span class="ss-sub">{detail()}</span>
        </a>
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

// TokenForm takes the server's access token. Saving it reloads the page.
export function TokenForm(props: { store: SessionsStore }) {
  const s = props.store;
  const [token, setToken] = createSignal(s.settings().token);
  return (
    <>
      <div class="mem-section-label">Access token</div>
      <div class="ss-form">
        <input class="ss-input" type="password" autocomplete="off" value={token()} placeholder="only if the server asks for one" onInput={(e) => setToken(e.currentTarget.value)} />
        <button type="button" class="ss-btn" disabled={token() === s.settings().token} onClick={() => s.setToken(token())}>
          Save token
        </button>
      </div>
      <div class="ss-note">The token stays in this browser.</div>
    </>
  );
}

// Banner says why the page can't show its sessions, and offers the way out: the
// token form, or the list when the page's session is gone.
export function Banner(props: { store: SessionsStore }) {
  const s = props.store;
  return (
    <>
      <Show when={s.problem() === "token"}>
        <div class="ss-banner">This server needs its access token.</div>
        <TokenForm store={s} />
      </Show>
      <Show when={s.problem() === "gone"}>
        <div class="ss-banner">
          This session is gone. Someone deleted it, or the server restarted without a session store. <a href={s.listHref}>See the other sessions</a>
        </div>
      </Show>
      <Show when={s.error()}>{(e) => <div class="ss-error">{e()}</div>}</Show>
    </>
  );
}

// Sources are the checkboxes for what a new session works on. A product with
// one source has it picked already.
function Sources(props: { sources: SessionSource[]; workingIn: (id: string) => string[]; picked: string[]; setPicked: (ids: string[]) => void }) {
  const toggle = (id: string, on: boolean) =>
    // In the list's order, so the primary one doesn't depend on the clicks.
    props.setPicked(props.sources.map((x) => x.id).filter((x) => (x === id ? on : props.picked.includes(x))));
  const primary = () => props.sources.find((x) => x.id === props.picked[0]);
  return (
    <fieldset class="ss-sources">
      <legend>A new session works in</legend>
      <For each={props.sources}>
        {(x) => (
          <label class="ss-source">
            <input
              type="checkbox"
              checked={props.picked.includes(x.id)}
              disabled={props.sources.length === 1}
              onChange={(e) => toggle(x.id, e.currentTarget.checked)}
            />
            <span class="ss-name">{x.name}</span>
            <span class="ss-sub" title={x.detail}>
              {[x.branch, x.detail].filter(Boolean).join(" · ")}
            </span>
            <Show when={props.workingIn(x.id).length > 0}>
              <span class="ss-inuse">In use now by {props.workingIn(x.id).join(", ")}</span>
            </Show>
          </label>
        )}
      </For>
      <div class="ss-sub">
        {props.picked.length === 0 ? "Pick at least one." : props.picked.length > 1 ? `Relative paths start in ${primary()?.name}.` : ""}
      </div>
    </fieldset>
  );
}

function Sessions(props: { store: SessionsStore }) {
  const s = props.store;
  const [chosen, setChosen] = createSignal<string[]>([]);
  const offered = () => s.sources() ?? [];
  const picked = () => (offered().length === 1 ? [offered()[0].id] : chosen());
  const ready = () => s.sources() !== null && (offered().length === 0 || picked().length > 0);
  return (
    <div class="ss">
      <Banner store={s} />
      <div class="ss-head">
        <h1 class="ss-title">Sessions</h1>
        <Show when={s.source() === "server"}>
          <button type="button" class="ss-btn ss-primary" disabled={s.busy() || !ready()} onClick={() => void s.start(picked())}>
            {s.busy() ? "Starting…" : "New session"}
          </button>
        </Show>
      </div>
      <Show when={s.source() === "server" && offered().length > 0}>
        <Sources sources={offered()} workingIn={s.workingIn} picked={picked()} setPicked={setChosen} />
      </Show>
      <Show when={s.stale()}>
        <div class="ss-error">The server didn't answer. This list may be old.</div>
      </Show>
      <For each={s.rows} fallback={<div class="obs-empty">{s.source() === "browser" ? "None yet. Add a provider, then start a session with it." : "None yet."}</div>}>
        {(x) => <Row store={s} row={x} />}
      </For>
      <Show when={s.source() === "browser"}>
        <Providers store={s} />
      </Show>
      <Show when={s.problem() !== "token"}>
        <TokenForm store={s} />
      </Show>
    </div>
  );
}

export function sessionsIsland(el: HTMLElement, store: SessionsStore, bus: EventBus | null): SolidIsland {
  return new SolidIsland("list", el, () => <Sessions store={store} />, bus);
}
