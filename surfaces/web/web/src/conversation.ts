import { batch, createSignal, type Accessor } from "solid-js";
import { toJson } from "@bufbuild/protobuf";
import { Code, ConnectError, type Client } from "@connectrpc/connect";
import type { HostService, SessionFiles } from "@panyam/chakra-web";
import { AskAction, ToolResultSchema, type CommandResult, type ElicitResolved, type Frame } from "@panyam/chakra-web";
import type { ChatResult } from "@panyam/chakra-web/view";
import { askFields, askResult, parseSchema, type AskField } from "./asks.js";
import { clientName, isMine, messageId, otherClient, type ClientName } from "./client-name.js";
import { emptyActivity, foldActivity, type Activity } from "./element/activity.js";
import { sessionMessageText } from "./messages.js";

// Turn is one committed line of the conversation transcript. from is the client
// that sent a user's message, such as "terminal" or "another browser". It is
// undefined for a message from this browser, and for a client with no label.
export interface Turn {
  role: "user" | "assistant" | "system";
  text: string;
  from?: string;
  // steer marks user input sent while a turn was running: the host queued it
  // for that turn's next model call instead of starting a new turn.
  steer?: boolean;
  // answer marks the line that says how an ask ended. <chakra-chat> leaves it
  // out, since the page around it decides what to show.
  answer?: boolean;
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
  // approval is the mode /approve sets, and "" with no approval gate.
  approval?: string;
}

// statusFrom maps a GetStatus response onto Status.
export function statusFrom(st: { modelLabel: string; runId: string; providers?: string[]; activeProvider?: string; approvalMode?: string }): Status {
  return { model: st.modelLabel, session: st.runId, providers: st.providers ?? [], active: st.activeProvider ?? "", approval: st.approvalMode ?? "" };
}

// ConversationStore is the shared, framework-light state behind every surface
// that shows the conversation: the DockView Conversation panel and the mobile
// overlay both read the same accessors, so a turn streamed once is reflected in
// both. ingest(ev) folds one event into the state; it is the WatchStream's
// sink. submit / respondToAsk are the two writes back to the host.
export interface ConversationStore {
  // files says where the session's images and files are.
  files?: SessionFiles;
  turns: Accessor<Turn[]>;
  streaming: Accessor<string>;
  activity: Accessor<string>;
  // work is the latest turn's thinking and tool calls.
  work: Accessor<Activity>;
  status: Accessor<Status>;
  ask: Accessor<PendingAsk | null>;
  resolved: Accessor<ResolvedNotice | null>;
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
  // toolResult gets the whole of a result whose event has only a preview. ref
  // is the name in that preview.
  toolResult: (ref: string) => Promise<ChatResult>;
  dismissResolved: () => void;
  setStatus: (s: Status) => void;
  // switchProvider makes name the session's model through /provider, as if
  // the user had typed it, and refreshes the status line.
  switchProvider: (name: string) => Promise<void>;
}

// verdict says how an ask ended, such as "approved".
function verdict(r: ElicitResolved): string {
  switch (r.action) {
    case AskAction.ACCEPT:
      return r.approval ? "approved" : "answered";
    case AskAction.DECLINE:
      return "declined";
    case AskAction.CANCEL:
      return "cancelled";
    default:
      return "answered";
  }
}

// questionTitle is a question's first line, since the rest can be a whole diff.
// A line such as "Run in the sandbox:" gets the next one too, which has the
// command.
function questionTitle(question: string): string {
  const [first = "", next = ""] = question.split("\n", 2);
  return first.endsWith(":") ? `${first} ${next.trim()}`.trim() : first;
}

// answerLine is an answer in the transcript.
function answerLine(me: ClientName, r: ElicitResolved, mine: boolean): string {
  const where = mine ? me.label : otherClient(me, r.by);
  const question = questionTitle(r.question);
  return `${verdict(r)}${where ? ` on ${where}` : ""}${question ? `: ${question}` : ""}`;
}

// receipt is the "answered elsewhere" notice. "web" is a client that sent no
// label.
function receipt(me: ClientName, r: ElicitResolved): string {
  if (r.by === "web") return `${verdict(r)} in another browser tab`;
  return `${verdict(r)} on ${otherClient(me, r.by) || "another surface"}`;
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

// me is this client's name, which goes on everything it sends.
export function createConversationStore(client: Client<typeof HostService>, me: ClientName = clientName("browser"), files?: SessionFiles): ConversationStore {
  const [turns, setTurns] = createSignal<Turn[]>([]);
  const [streaming, setStreaming] = createSignal("");
  const [activity, setActivity] = createSignal("");
  const [work, setWork] = createSignal<Activity>(emptyActivity);
  const [status, setStatus] = createSignal<Status>({ model: "", session: "" });
  const [ask, setAsk] = createSignal<PendingAsk | null>(null);
  const [resolved, setResolved] = createSignal<ResolvedNotice | null>(null);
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

  // answeredByMe records the asks this page answered, so a resolved frame with
  // this page's label isn't taken for another browser's.
  const answeredByMe = new Set<number>();
  // unconfirmed holds answers taken for this page's own until RespondToAsk
  // returns. Two browsers have the same label, and the call says who won.
  const unconfirmed = new Map<number, ElicitResolved>();
  // activeAskId is the offset of the ask currently in play. It is kept after an
  // optimistic retract so a late resolved frame (another surface won the race)
  // still matches and shows the correct receipt.
  let activeAskId: number | null = null;
  // localEchoes are the ids of messages this page put in the transcript when it
  // sent them, so their user-input events don't add them again. Any other
  // user-input (a replay after a reload, another client) is shown.
  const localEchoes = new Set<string>();
  const echo = (): string => {
    const id = messageId(me);
    localEchoes.add(id);
    return id;
  };

  const push = (t: Turn) => setTurns((prev) => [...prev, t]);

  // commitAssistant flushes the in-progress assistant text into a committed turn.
  const commitAssistant = () => {
    const text = streaming().trim();
    setStreaming("");
    setActivity("");
    if (text) push({ role: "assistant", text });
  };

  // One event can end the streaming text and add a message, and a view should
  // see both at once.
  const ingest = (ev: Frame): void =>
    batch(() => {
      apply(ev);
      setWork((w) => foldActivity(w, ev, turns().length));
    });

  const apply = (ev: Frame): void => {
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
          case "textDelta":
            setStreaming((s) => s + re.value.text);
            break;
          case "textWithdrawn":
            if (re.value.kept) commitAssistant();
            else setStreaming("");
            push({ role: "system", text: `reply ${re.value.kept ? "cut short" : "withdrawn"}: ${re.value.reason}` });
            break;
          case "toolBegin":
            setActivity(`calling ${re.value.call?.name || "tool"}…`);
            break;
          case "toolEnd":
            setActivity("");
            break;
          case "stepDone": // the model can speak again after its tool calls
          case "turnEnd":
            commitAssistant();
            break;
        }
        break;
      }
      case "turnDone":
        commitAssistant();
        setAwaiting(false);
        // An entry's first line says which check and why. The rest is its output.
        for (const why of e.value.result?.unverified ?? []) push({ role: "system", text: `unverified: ${why.split("\n", 1)[0]}` });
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
      case "sessionUpdated": {
        const { text, by, clientMessageId, modelLabel, activeProvider, approvalMode } = e.value;
        setStatus((s) => ({ ...s, session: ev.runId || s.session, model: modelLabel, active: activeProvider, approval: approvalMode }));
        // The result of this browser's own command is already on the page that
        // ran it.
        if (isMine(me, clientMessageId)) break;
        const from = otherClient(me, by);
        push({ role: "system", text: from ? `${text} (from ${from})` : text });
        break;
      }
      case "userInput": {
        const { text, steer, by, clientMessageId } = e.value;
        if (localEchoes.delete(clientMessageId)) break;
        const from = isMine(me, clientMessageId) ? "" : otherClient(me, by);
        push({ role: "user", text, ...(from ? { from } : {}), ...(steer ? { steer } : {}) });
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
        const answeredHere = e.value.by === me.label && answeredByMe.has(id);
        push({ role: "system", text: answerLine(me, e.value, answeredHere), answer: true });
        // Ignore a resolved frame for an ask this surface never tracked.
        if (id !== activeAskId && !answeredByMe.has(id)) return;
        setAsk(null); // retract everywhere the moment any surface answered
        // Show a receipt only when someone else answered; a self-answer just
        // retracts. This also settles the race where this tab clicked but
        // another surface won first (by names the winner, not this tab).
        setResolved(answeredHere ? null : { by: e.value.by, text: receipt(me, e.value) });
        if (answeredHere) unconfirmed.set(id, e.value);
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
      const resp = await client.dispatch({ line: text, by: me.label, clientMessageId: messageId(me) });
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
    const id = echo();
    try {
      await client.submit({ input: text, by: me.label, clientMessageId: id });
    } catch (e) {
      localEchoes.delete(id);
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
    const id = echo();
    setBusy(true);
    setAwaiting(true);
    try {
      await client.submit({ input: text, by: me.label, clientMessageId: id });
    } catch (e) {
      localEchoes.delete(id);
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

  const toolResult = async (ref: string): Promise<ChatResult> => {
    try {
      const { result } = await client.getToolResult({ ref });
      return result ? toJson(ToolResultSchema, result) : {};
    } catch (e) {
      throw new Error(ConnectError.from(e).rawMessage);
    }
  };

  const respondToAsk = async (action: "accept" | "decline" | "cancel"): Promise<void> => {
    const pending = ask();
    if (!pending) return;
    answeredByMe.add(pending.id); // remember so the resolved frame reads as self
    setAsk(null); // optimistic retract; the elicit-resolved frame confirms it
    const { content } = askResult(action, pending.schema, pending.fields);
    try {
      await client.respondToAsk({ askId: BigInt(pending.id), action: askActions[action], content, by: me.label });
    } catch {
      // Another client won. Its resolved frame shows the receipt, either now or
      // when it arrives.
      answeredByMe.delete(pending.id);
      const theirs = unconfirmed.get(pending.id);
      if (theirs) setResolved({ by: theirs.by, text: receipt(me, theirs) });
    } finally {
      unconfirmed.delete(pending.id);
    }
  };

  const setAskField = (name: string, value: boolean): void => {
    setAsk((a) => (a ? { ...a, fields: a.fields.map((f) => (f.name === name ? { ...f, value } : f)) } : a));
  };

  return {
    files,
    turns,
    streaming,
    activity,
    work,
    status,
    ask,
    resolved,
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
    toolResult,
    setAskField,
    dismissResolved: () => setResolved(null),
    setStatus: (s) => setStatus(s),
    switchProvider: async (name) => {
      await runCommand(`/provider ${name}`);
    },
  };
}
