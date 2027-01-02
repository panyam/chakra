import { For, Show, createEffect, createMemo, createSignal, on, onCleanup, untrack } from "solid-js";
import { DEFAULT_ID, ago, type SessionRow, type SessionsStore } from "./sessions.js";
import {
  DEFAULT_VIEW,
  applyView,
  filtering,
  foldersOf,
  parseView,
  sortBy,
  viewQuery,
  type SessionView,
  type SortKey,
  type StatusFilter,
  type UsedFilter,
} from "./sessionView.js";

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

interface Column {
  key: SortKey;
  name: string;
  // up and down say what each direction shows first, for the phone's menu.
  up: string;
  down: string;
}

const TITLE: Column = { key: "title", name: "Title", up: "A to Z", down: "Z to A" };
const STATUS: Column = { key: "status", name: "Status", up: "waiting first", down: "idle first" };
const FOLDER: Column = { key: "folder", name: "Folders", up: "A to Z", down: "Z to A" };
const PROVIDER: Column = { key: "provider", name: "Provider", up: "A to Z", down: "Z to A" };
const USED: Column = { key: "used", name: "Last used", up: "oldest first", down: "newest first" };

// Row is one session in the table: a link to its page, Rename and Delete. A
// narrow screen has no columns, so there the line under the title has the
// other values.
function Row(props: { store: SessionsStore; row: SessionRow; columns: Column[]; setBusy: (id: string, busy: boolean) => void }) {
  const s = props.store;
  // Deleting can't be undone, so it takes a second click.
  const [mode, setMode] = createSignal<"" | "rename" | "delete">("");
  const id = untrack(() => props.row.id);
  createEffect(on(mode, (m) => props.setBusy(id, m !== ""), { defer: true }));
  onCleanup(() => props.setBusy(id, false));
  const kind = () => (props.row.kind === s.page.product ? "" : props.row.kind);
  const used = () => (props.row.updated ? ago(props.row.updated) : "");
  const detail = () => [STATUS_TEXT[props.row.status], kind(), props.row.preset, props.row.provider, props.row.sources, used()].filter(Boolean).join(" · ");
  const cell = (key: SortKey) => {
    switch (key) {
      case "status":
        return props.row.status || "idle";
      case "folder":
        return props.row.sources;
      case "provider":
        return props.row.provider;
      case "used":
        return used();
    }
  };
  return (
    <tr data-session={props.row.id} data-status={props.row.status}>
      <Show
        when={mode() !== "rename"}
        fallback={
          <td colspan={props.columns.length + 1}>
            <Rename store={s} row={props.row} done={() => setMode("")} />
          </td>
        }
      >
        <td class="st-title">
          <a class="ss-row-main" title={props.row.title} href={s.sessionHref(props.row.id)}>
            <span class="ss-name">{props.row.title}</span>
            <span class="ss-sub st-wide">{[kind(), props.row.preset].filter(Boolean).join(" · ")}</span>
            <span class="ss-sub st-narrow">{detail()}</span>
          </a>
        </td>
        <For each={props.columns.slice(1)}>
          {(c) => (
            <td class="st-cell" title={c.key === "used" && props.row.updated ? new Date(props.row.updated).toLocaleString() : cell(c.key)}>
              {cell(c.key)}
            </td>
          )}
        </For>
        <td class="st-actions">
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
        </td>
      </Show>
    </tr>
  );
}

function Controls(props: { store: SessionsStore; columns: Column[]; view: SessionView; setView: (v: SessionView) => void; shown: number }) {
  const change = (v: Partial<SessionView>) => props.setView({ ...props.view, ...v });
  const has = (c: Column) => props.columns.includes(c);
  const folders = createMemo(() => {
    const all = foldersOf(props.store.rows);
    const picked = props.view.folder;
    // A link can have a folder that no session works on any more.
    return !picked || all.some((f) => f.id === picked) ? all : [...all, { id: picked, name: picked }];
  });
  return (
    <div class="st-controls">
      <input
        type="search"
        class="ss-input st-search"
        aria-label="Search sessions"
        placeholder="Search titles, folders and ids"
        value={props.view.q}
        onInput={(e) => change({ q: e.currentTarget.value })}
      />
      <Show when={has(STATUS)}>
        <label>
          Status
          <select class="ss-input" aria-label="Status" value={props.view.status} onChange={(e) => change({ status: e.currentTarget.value as StatusFilter })}>
            <option value="">any</option>
            <option value="waiting">waiting</option>
            <option value="running">running</option>
            <option value="idle">idle</option>
          </select>
        </label>
      </Show>
      <Show when={has(FOLDER)}>
        <label>
          Folder
          <select class="ss-input" aria-label="Folder" onChange={(e) => change({ folder: e.currentTarget.value })}>
            <option value="" selected={!props.view.folder}>
              any
            </option>
            <For each={folders()}>
              {(f) => (
                <option value={f.id} title={f.id} selected={f.id === props.view.folder}>
                  {f.name}
                </option>
              )}
            </For>
          </select>
        </label>
      </Show>
      <Show when={has(USED)}>
        <label>
          Used
          <select class="ss-input" aria-label="Used" value={props.view.used} onChange={(e) => change({ used: e.currentTarget.value as UsedFilter })}>
            <option value="">any time</option>
            <option value="today">today</option>
            <option value="7d">last 7 days</option>
            <option value="30d">last 30 days</option>
          </select>
        </label>
      </Show>
      <label class="st-narrow">
        Sort by
        <select
          class="ss-input"
          aria-label="Sort by"
          onChange={(e) => {
            const [sort, dir] = e.currentTarget.value.split(":");
            change({ sort: sort as SortKey, desc: dir === "down" });
          }}
        >
          <For each={props.columns.flatMap((c) => [{ c, desc: c === USED }, { c, desc: c !== USED }])}>
            {({ c, desc }) => (
              <option value={`${c.key}:${desc ? "down" : "up"}`} selected={props.view.sort === c.key && props.view.desc === desc}>
                {`${c.name}, ${desc ? c.down : c.up}`}
              </option>
            )}
          </For>
        </select>
      </label>
      <Show when={filtering(props.view)}>
        <span class="st-count">
          <span class="ss-sub" role="status">
            {`${props.shown} of ${props.store.rows.length}`}
          </span>
          <button type="button" class="ss-btn" onClick={() => change({ q: "", status: "", folder: "", used: "" })}>
            Clear
          </button>
        </span>
      </Show>
    </div>
  );
}

// SessionTable shows the store's sessions, sorted and filtered the way the
// page's URL says. The reader's changes go back into the URL, so a reload and
// the Back button keep them.
export function SessionTable(props: { store: SessionsStore }) {
  const s = props.store;
  const [view, setView] = createSignal(parseView(location.search));
  const change = (v: SessionView) => {
    setView(v);
    history.replaceState(history.state, "", location.pathname + viewQuery(v, location.search) + location.hash);
  };
  // The browser's own list knows a title and a provider, and nothing else.
  const columns = createMemo(
    () => (s.source() !== "server" ? [TITLE, PROVIDER] : s.rows.some((r) => r.sourceIds.length > 0) ? [TITLE, STATUS, FOLDER, USED] : [TITLE, STATUS, USED]),
    undefined,
    { equals: (a, b) => a.length === b.length && a.every((c, i) => c === b[i]) },
  );
  // A filter without its control on the page would hide rows for no visible
  // reason.
  const effective = createMemo((): SessionView => {
    const has = (c: Column) => columns().includes(c);
    const v = view();
    return {
      ...v,
      ...(columns().some((c) => c.key === v.sort) ? {} : { sort: DEFAULT_VIEW.sort, desc: DEFAULT_VIEW.desc }),
      status: has(STATUS) ? v.status : "",
      folder: has(FOLDER) ? v.folder : "",
      used: has(USED) ? v.used : "",
    };
  });

  const [busy, setBusyIds] = createSignal<readonly string[]>([]);
  const setBusy = (id: string, on: boolean) => setBusyIds((ids) => (on === ids.includes(id) ? ids : on ? [...ids, id] : ids.filter((x) => x !== id)));

  // While a title is being typed or a delete waits for its second click, a
  // refresh doesn't move rows. A moved input loses the keyboard, and a moved
  // button isn't where the pointer is. A change of view still applies, and
  // keeps the rows in use.
  const shown = createMemo((prev: { view: SessionView; rows: SessionRow[] } | undefined) => {
    const v = effective();
    const using = busy();
    if (prev && using.length && prev.view === v) {
      const rows = prev.rows.filter((r) => s.rows.includes(r));
      return { view: v, rows };
    }
    const rows = applyView(s.rows, v);
    const kept = using.length ? s.rows.filter((r) => using.includes(r.id) && !rows.includes(r)) : [];
    return { view: v, rows: [...kept, ...rows] };
  });

  return (
    <Show
      when={s.rows.length > 0}
      fallback={<div class="obs-empty">{s.source() === "browser" ? "None yet. Add a provider, then start a session with it." : "None yet."}</div>}
    >
      <Controls store={s} columns={columns()} view={effective()} setView={change} shown={shown().rows.length} />
      <table class="st">
        <thead>
          <tr>
            <For each={columns()}>
              {(c) => {
                const dir = () => (effective().sort !== c.key ? "none" : effective().desc ? "descending" : "ascending");
                return (
                  <th aria-sort={dir()} data-column={c.key}>
                    <button type="button" class="st-sort" onClick={() => change(sortBy(effective(), c.key))}>
                      {c.name}
                    </button>
                  </th>
                );
              }}
            </For>
            <td />
          </tr>
        </thead>
        <tbody>
          <For each={shown().rows}>{(x) => <Row store={s} row={x} columns={columns()} setBusy={setBusy} />}</For>
        </tbody>
      </table>
      <Show when={shown().rows.length === 0}>
        <div class="obs-empty">No session matches.</div>
      </Show>
    </Show>
  );
}
