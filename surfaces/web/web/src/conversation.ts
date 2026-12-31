import { createSignal, type Accessor } from "solid-js";
import { Code, ConnectError, type Client } from "@connectrpc/connect";
import type { HostService } from "@panyam/chakra-web";
import { AskAction, type CommandResult, type Frame } from "@panyam/chakra-web";
import { askFields, askResult, parseSchema, type AskField } from "./asks.js";
import { sessionMessageText } from "./messages.js";

// Turn is one committed line of the conversation transcript. from names the
// surface a turn originated on when it was NOT this browser (e.g. a turn started
// on the terminal streams here over Watch with no local user bubble); it is
// undefined for a turn this surface submitted.
export interface Turn {
  role: "user" | "assistant" | "system";
  text: string;
  from?: string;
  // steer marks user input sent while a turn was running: the host queued it
  // for that turn's next model call instead of starting a new turn.
  steer?: boolean;
}

// PendingAsk is a live elicitation/approval the host broadcast to every surface.
// id is the event-log offset (ElicitRequest.ask_id) a surface passes back to
// RespondToAsk; the first responder across all surfaces wins.
export interface PendingAsk {
  id: number;
  message: string;
  schema?: unknown;
  fields: AskField[];
}

// ResolvedNotice is the retraction receipt shown after an ask this surface was
// displaying was answered somewhere else. text reads "answered on terminal" /
// "answered in another browser tab"; by is the raw resolving-surface tag. It is
// null when this surface answered its own ask (the prompt just retracts).
export interface ResolvedNotice {
  by: string;
  text: string;
}

// Status is the status-line read: the active model and session id, plus the
// connections the header's model picker offers (#185). providers is empty when
// the session runs on one fixed model.
export interface Status {
  model: string;
  session: string;
  providers?: string[];
  active?: string;
}

// statusFrom maps a GetStatus response onto Status.
export function statusFrom(st: { modelLabel: string; runId: string; providers?: string[]; activeProvider?: string }): Status {
  return { model: st.modelLabel, session: st.runId, providers: st.providers ?? [], active: st.activeProvider ?? "" };
}

// ConversationStore is the shared, framework-light state behind every surface
// that shows the conversation: the DockView Conversation panel and the mobile
// overlay both read the same accessors, so a turn streamed once is reflected in
// both. ingest(ev) folds one event into the state; it is the WatchStream's
// sink. submit / respondToAsk are the two writes back to the host.
export interface ConversationStore {
  turns: Accessor<Turn[]>;
  streaming: Accessor<string>;
  activity: Accessor<string>;
  status: Accessor<Status>;
  ask: Accessor<PendingAsk | null>;
  resolved: Accessor<ResolvedNotice | null>;
  fromOther: Accessor<boolean>;
  error: Accessor<string>;
  busy: Accessor<boolean>;
  awaiting: Accessor<boolean>;
  // running is the id of the turn that runs now, from any client, or "".
  running: Accessor<string>;
  // stop ends that turn for every client. Its turn-cancelled event follows.
  stop: () => Promise<void>;
  // shareAsked counts the times someone typed /share here. It stays 0 until
  // enableShare, which a page calls when it has the dialog to show.
  shareAsked: Accessor<number>;
  enableShare: () => void;
  ingest: (ev: Frame) => void;
  submit: (input: string) => Promise<void>;
  respondToAsk: (action: "accept" | "decline" | "cancel") => Promise<void>;
  setAskField: (name: string, value: boolean) => void;
  dismissResolved: () => void;
  setStatus: (s: Status) => void;
  // switchProvider makes name the session's model through /provider, as if
  // the user had typed it, and refreshes the status line.
  switchProvider: (name: string) => Promise<void>;
}

// surfaceLabel maps a resolving-surface tag (ElicitResolved.by) to a display noun.
// The terminal responder resolves as "local" (App.barrierElicit); a web RPC
// defaults to "web". Unknown tags render verbatim.
function surfaceLabel(by: string): string {
  switch (by) {
    case "local":
    case "tui":
    case "terminal":
      return "terminal";
    case "web":
    case "browser":
      return "browser";
    case "":
      return "another surface";
    default:
      return by;
  }
}

// resolutionText renders the "answered elsewhere" receipt. This is only reached
// when another surface answered (a self-answer suppresses the notice), so a
// "web" tag here is necessarily a different browser tab on the same host.
function resolutionText(by: string): string {
  if (by === "web") return "answered in another browser tab";
  return `answered on ${surfaceLabel(by)}`;
}

// cmdText renders a command's result as one transcript line. Most commands
// (/undo, /checkpoints) carry a message; /provider carries a list instead.
export function cmdText(cmd: CommandResult | undefined, line: string): string {
  if (cmd?.message) return cmd.message;
  if (cmd?.result.case === "providers" && cmd.result.value.names.length) {
    const { names, active } = cmd.result.value;
    return `connections: ${names.map((p) => (p === active ? `${p} (active)` : p)).join(", ")}`;
  }
  return `${line}: done`;
}

const askActions = { accept: AskAction.ACCEPT, decline: AskAction.DECLINE, cancel: AskAction.CANCEL };

export function createConversationStore(client: Client<typeof HostService>): ConversationStore {
  const [turns, setTurns] = createSignal<Turn[]>([]);
  const [streaming, setStreaming] = createSignal("");
  const [activity, setActivity] = createSignal("");
  const [status, setStatus] = createSignal<Status>({ model: "", session: "" });
  const [ask, setAsk] = createSignal<PendingAsk | null>(null);
  const [resolved, setResolved] = createSignal<ResolvedNotice | null>(null);
  const [fromOther, setFromOther] = createSignal(false);
  const [error, setError] = createSignal("");
  const [busy, setBusy] = createSignal(false);
  // awaiting is true from this surface's submit until the turn's done or failed
  // event arrives. Submit can return before Watch delivers the turn (a host that
  // buffers responses delivers events in batches), so busy alone would drop the
  // loading cell while the reply is still on its way.
  const [awaiting, setAwaiting] = createSignal(false);

  const [running, setRunning] = createSignal("");

  // /share opens a dialog on this page, so only a page that has one takes it.
  const [shareAsked, setShareAsked] = createSignal(0);
  let canShare = false;

  // answeredByMe records ask offsets this surface responded to, so a resolved
  // frame naming "web" can tell this tab's own answer apart from another tab's.
  const answeredByMe = new Set<number>();
  // activeAskId is the offset of the ask currently in play. It is kept after an
  // optimistic retract so a late resolved frame (another surface won the race)
  // still matches and shows the correct receipt.
  let activeAskId: number | null = null;
  // pendingLocalTurns counts turns this surface submitted whose turn-begin has
  // not yet arrived over Watch. A turn-begin with none pending came from another
  // surface. Best-effort: two surfaces submitting within the same instant can
  // mis-attribute one marker, which is cosmetic (this is a subtle origin badge,
  // not a correctness barrier — the ask barrier is what serializes control).
  let pendingLocalTurns = 0;
  // localEchoes are inputs this surface already put in the transcript when it
  // submitted them, oldest first, so their user-input events don't add them
  // again. Any other user-input (a replay after a reload, another tab) is shown.
  const localEchoes: string[] = [];

  const push = (t: Turn) => setTurns((prev) => [...prev, t]);

  // commitAssistant flushes the in-progress assistant text into a committed turn,
  // tagging it with the surface it came from when the turn was not local.
  const commitAssistant = () => {
    const text = streaming().trim();
    const other = fromOther();
    setStreaming("");
    setActivity("");
    setFromOther(false);
    if (text) push({ role: "assistant", text, ...(other ? { from: "another surface" } : {}) });
  };

  const ingest = (ev: Frame): void => {
    const e = ev.event;
    switch (e.case) {
      case "userInput":
      case "triggerFired":
        setRunning(e.value.turnId);
        break;
      case "turnDone":
      case "turnFailed":
      case "turnCancelled":
        if (running() && e.value.turnId === running()) {
          setRunning("");
          setAsk(null); // a stopped turn leaves its ask without an answer
        }
        break;
    }
    switch (e.case) {
      case "runnerEvent": {
        const re = e.value.event;
        switch (re.case) {
          case "turnBegin":
            // A turn-begin this surface did not submit is a turn from elsewhere;
            // mark the streaming turn so the transcript shows where it came from.
            if (pendingLocalTurns > 0) {
              pendingLocalTurns--;
              setFromOther(false);
            } else {
              setFromOther(true);
            }
            break;
          case "textDelta":
            setStreaming((s) => s + re.value.text);
            break;
          case "toolBegin":
            setActivity(`calling ${re.value.call?.name || "tool"}…`);
            break;
          case "toolEnd":
            setActivity("");
            break;
          case "turnEnd":
            commitAssistant();
            break;
        }
        break;
      }
      case "turnDone":
        commitAssistant();
        setAwaiting(false);
        break;
      case "turnFailed":
        commitAssistant();
        setAwaiting(false);
        setError(e.value.error || "turn failed");
        break;
      case "turnCancelled":
        commitAssistant();
        setAwaiting(false);
        push({ role: "system", text: "turn cancelled" });
        break;
      case "message":
        if (e.value.text) push({ role: "system", text: e.value.text });
        break;
      case "sessionMessage":
        push({ role: "system", text: sessionMessageText(e.value) });
        break;
      case "triggerFired":
        // A turn the user didn't start. The host says so here, so its reply
        // didn't come from another surface.
        pendingLocalTurns++;
        break;
      case "userInput": {
        const { text } = e.value;
        if (localEchoes.length > 0 && localEchoes[0] === text) {
          localEchoes.shift();
          break;
        }
        if (e.value.steer) {
          // Another surface steered the running turn; no new turn follows.
          push({ role: "user", text, steer: true });
          break;
        }
        push({ role: "user", text });
        // The transcript now shows who asked, so the reply needs no "from
        // another surface" marker: count it as a known turn.
        pendingLocalTurns++;
        break;
      }
      case "sessionChanged":
        setStatus((s) => ({ ...s, session: ev.runId }));
        break;
      case "elicitRequest": {
        const id = Number(e.value.askId);
        activeAskId = id;
        setResolved(null); // a fresh ask supersedes any prior receipt
        const schema = parseSchema(e.value.request?.requestedSchemaJson);
        setAsk({ id, message: e.value.request?.message || "(approval requested)", schema, fields: askFields(schema) });
        break;
      }
      case "elicitResolved": {
        const id = Number(e.value.askId);
        // Ignore a resolved frame for an ask this surface never tracked.
        if (id !== activeAskId && !answeredByMe.has(id)) return;
        const { by } = e.value;
        const answeredHere = by === "web" && answeredByMe.has(id);
        setAsk(null); // retract everywhere the moment any surface answered
        // Show a receipt only when someone else answered; a self-answer just
        // retracts. This also settles the race where this tab clicked but
        // another surface won first (by names the winner, not this tab).
        setResolved(answeredHere ? null : { by, text: resolutionText(by) });
        answeredByMe.delete(id);
        activeAskId = null;
        break;
      }
    }
  };

  // runCommand sends a leading-slash line to Dispatch and reports whether the
  // host claimed it. An unknown command comes back as InvalidArgument, and the
  // host's contract is that the client then runs the line as a turn, so a
  // message that merely starts with "/" still reaches the model.
  const runCommand = async (text: string): Promise<boolean> => {
    try {
      const resp = await client.dispatch({ line: text });
      push({ role: "system", text: cmdText(resp.result, text) });
      // A command can change what the status line names (/provider switches
      // the model), and its result comes back here rather than on the Watch.
      void client
        .getStatus({})
        .then((st) => setStatus(statusFrom(st)))
        .catch(() => {});
    } catch (e) {
      if (ConnectError.from(e).code === Code.InvalidArgument) return false;
      setError(e instanceof Error ? e.message : String(e));
    }
    return true;
  };

  // steer sends input while a turn runs. The host queues it for the turn's
  // next model call and Submit returns at once, so nothing here waits on it.
  const steer = async (text: string): Promise<void> => {
    push({ role: "user", text, steer: true });
    localEchoes.push(text);
    try {
      await client.submit({ input: text });
    } catch (e) {
      const i = localEchoes.indexOf(text);
      if (i >= 0) localEchoes.splice(i, 1);
      setError(e instanceof Error ? e.message : String(e));
    }
  };

  const submit = async (input: string): Promise<void> => {
    const text = input.trim();
    if (!text) return;
    if (canShare && text === "/share") {
      setShareAsked((n) => n + 1);
      return;
    }
    if (awaiting() && !text.startsWith("/")) {
      setError("");
      return steer(text);
    }
    if (busy()) return;
    setError("");
    setResolved(null);
    push({ role: "user", text });
    if (text.startsWith("/")) {
      setBusy(true);
      const claimed = await runCommand(text);
      setBusy(false);
      if (claimed) return;
    }
    pendingLocalTurns++; // this surface expects the next turn-begin
    localEchoes.push(text);
    setBusy(true);
    setAwaiting(true);
    try {
      await client.submit({ input: text });
    } catch (e) {
      // The turn never started on the host, so no turn-begin will arrive for it;
      // release the pending-turn credit so a later remote turn is not mislabeled.
      pendingLocalTurns = Math.max(0, pendingLocalTurns - 1);
      // The host may or may not have announced it before failing; drop the
      // echo only if it's still waiting, so a later identical input still shows.
      const i = localEchoes.indexOf(text);
      if (i >= 0) localEchoes.splice(i, 1);
      setAwaiting(false);
      // A cancelled turn shows as its turn-cancelled frame, so it isn't an error.
      if (ConnectError.from(e).code === Code.Canceled) return;
      // A failed turn is also announced as a turn-failed frame; surface the
      // transport error too so a submit that never reached the host is visible.
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const stop = async (): Promise<void> => {
    const turnId = running();
    if (!turnId) return;
    try {
      await client.cancel({ turnId });
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
  };

  const respondToAsk = async (action: "accept" | "decline" | "cancel"): Promise<void> => {
    const pending = ask();
    if (!pending) return;
    answeredByMe.add(pending.id); // remember so the resolved frame reads as self
    setAsk(null); // optimistic retract; the elicit-resolved frame confirms it
    const { content } = askResult(action, pending.schema, pending.fields);
    try {
      await client.respondToAsk({ askId: BigInt(pending.id), action: askActions[action], content, by: "web" });
    } catch {
      // Another surface won the ask first (ErrAlreadyResolved) — the resolved
      // frame that named the winner will replace the optimistic retract with the
      // correct receipt, so nothing to do here.
    }
  };

  const setAskField = (name: string, value: boolean): void => {
    setAsk((a) => (a ? { ...a, fields: a.fields.map((f) => (f.name === name ? { ...f, value } : f)) } : a));
  };

  return {
    turns,
    streaming,
    activity,
    status,
    ask,
    resolved,
    fromOther,
    error,
    busy,
    awaiting,
    running,
    stop,
    shareAsked,
    enableShare: () => {
      canShare = true;
    },
    ingest,
    submit,
    respondToAsk,
    setAskField,
    dismissResolved: () => setResolved(null),
    setStatus: (s) => setStatus(s),
    switchProvider: async (name) => {
      await runCommand(`/provider ${name}`);
    },
  };
}
