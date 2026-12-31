import type { ChatAsk, ChatItem, ChatResult, ChatState } from "@panyam/chakra-web/view";
import type { ConversationStore, PendingAsk } from "./conversation.js";
import type { ToolLine } from "./element/activity.js";

// Between is a line the page adds to the log, such as a tool's card. anchor is
// how many transcript lines come before it.
export interface Between {
  anchor: number;
  item: ChatItem;
}

export interface ChatOptions {
  // answers shows the lines that say how each ask ended.
  answers: boolean;
  // actions are an ask's buttons.
  actions: ChatAsk["actions"];
  // extra follows the thinking and tool calls with the same anchor.
  extra?: Between[];
  // hideResult leaves out what a tool returned. Without it, every result shows.
  hideResult?: (tool: ToolLine) => boolean;
}

// chatState is what <chakra-chat-view> shows for a session. agentweb's page
// and <chakra-chat> both use it, so a session looks the same in each.
export function chatState(store: ConversationStore, opts: ChatOptions): ChatState {
  const streaming = store.streaming();
  const waiting = store.awaiting() || !!store.running();
  const ask = store.ask();
  return {
    items: chatItems(store, opts),
    streaming,
    pending: waiting && !streaming && !ask ? store.activity() || "thinking…" : "",
    ask: ask && chatAsk(ask, opts.actions),
    notice: store.resolved()?.text,
    error: store.error(),
    busy: store.busy() && !store.awaiting(),
  };
}

function chatItems(store: ConversationStore, opts: ChatOptions): ChatItem[] {
  const work = store.work();
  const between: Between[] = [
    ...(work.thinking ? [{ anchor: work.anchor, item: { id: "thinking", role: "thinking", text: work.thinking } }] : []),
    ...work.tools.map((t, i) => ({ anchor: t.anchor, item: { id: `tool ${i}`, role: "tool", text: `${t.name} · ${t.status}`, status: t.status, ...(opts.hideResult?.(t) ? {} : toolResult(store, t)) } })),
    ...(opts.extra ?? []),
  ];
  const at = new Map<number, ChatItem[]>();
  for (const b of between) at.set(b.anchor, [...(at.get(b.anchor) ?? []), b.item]);
  const turns = store.turns();
  const items = turns.flatMap((t, i): ChatItem[] => [
    ...(at.get(i) ?? []),
    ...(t.answer && !opts.answers
      ? []
      : [{ id: `turn ${i}`, role: t.role, text: t.text, ...(t.from ? { from: `from ${t.from}` } : {}), ...(t.steer ? { note: "sent during the turn" } : {}) }]),
  ]);
  return [...items, ...(at.get(turns.length) ?? [])];
}

type ItemResult = Pick<ChatItem, "result" | "loadResult">;

// shown has each result as the view gets it. The view keeps a result's element
// for as long as it gets the same object.
const shown = new WeakMap<ChatResult, ItemResult>();

function toolResult(store: ConversationStore, { result }: ToolLine): ItemResult {
  if (!result) return {};
  let item = shown.get(result);
  if (!item) {
    const start = offloaded(result);
    item = start ? { result: start.preview, loadResult: () => store.toolResult(start.ref) } : { result };
    shown.set(result, item);
  }
  return item;
}

// offloaded reads the text that the host puts in place of a big result
// (textStub in offloading_source.go). It drops the lines that tell the model
// how to get the rest.
export function offloaded(r: ChatResult): { ref: string; preview: ChatResult } | null {
  const text = r.content?.length === 1 ? (r.content[0]!.text ?? "") : "";
  const m = /^\[tool result \d+B, stored as (res:[0-9a-f]+)\]\npreview: /.exec(text);
  if (!m) return null;
  const preview = text.slice(m[0].length).replace(/^(call read_tool_result\(|This is identical to an earlier result stored ).*\n?/gm, "").trim();
  return { ref: m[1]!, preview: { content: [{ type: "text", text: preview || "…" }] } };
}

function chatAsk(ask: PendingAsk, actions: ChatAsk["actions"]): ChatAsk {
  return { id: ask.id, message: ask.message, fields: ask.fields.map(({ name, title, value }) => ({ name, title, value })), actions };
}
