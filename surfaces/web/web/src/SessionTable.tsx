import { Show, createSignal, untrack } from "solid-js";
import { DEFAULT_ID, ago, type SessionRow, type SessionsStore } from "./sessions.js";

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

// Row is one session in the list: a link to its page, Rename and Delete.
export function Row(props: { store: SessionsStore; row: SessionRow }) {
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
