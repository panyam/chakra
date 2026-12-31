import { toJson } from "@bufbuild/protobuf";
import { ToolResultSchema, type Frame, type ToolResultJson } from "@panyam/chakra-web";

// ToolCall is the call a card shows the result of: the provider's call id,
// the tool's name and the arguments the model sent.
export interface ToolCall {
  id: string;
  name: string;
  args?: unknown;
}

// ToolRenderer turns one tool result into a node for the transcript. It
// returns null to show no card for this result (#496). The result is plain
// JSON with MCP's names, such as structuredContent.
export type ToolRenderer = (result: ToolResultJson, call: ToolCall) => Node | null;

// ToolCard is one finished tool call that gets a card. anchor is the number
// of transcript lines that existed when the call began, the same anchor its
// ToolLine has. A card keeps its anchor after the turn ends, so it stays
// between the question and the answer while later turns go by.
export interface ToolCard {
  call: ToolCall;
  result: ToolResultJson;
  anchor: number;
}

// foldCards keeps the result of each successful tool call that wants(name)
// accepts. The element passes a wants that checks its renderers, so a result
// with no renderer is never held. Events it doesn't use return the same
// array, so a caller can skip a render.
export function foldCards(cards: ToolCard[], ev: Frame, anchor: number, wants: (name: string) => boolean): ToolCard[] {
  if (ev.event.case !== "runnerEvent") return cards;
  const re = ev.event.value.event;
  if (re.case !== "toolEnd") return cards;
  const { call, result } = re.value;
  if (!call || !result || result.isError || !wants(call.name)) return cards;
  return [...cards, { call: { id: call.id, name: call.name, args: parseArgs(call.argsJson) }, result: toJson(ToolResultSchema, result), anchor }];
}

// parseArgs reads the arguments a model wrote, and gives undefined when they
// aren't JSON.
function parseArgs(json: string): unknown {
  try {
    return json ? JSON.parse(json) : undefined;
  } catch {
    return undefined;
  }
}

// CardView is what renderCard chose: the node to show, or the error a
// renderer threw.
export type CardView = { node: Node } | { error: string };

// renderCard picks the card's view. It tries the page's renderer for the
// tool first. The tool's own ui:// view comes next once MCP App views reach
// the element (#87). With neither, or when the renderer returns null, it
// returns null and the transcript keeps only the tool's status line. A
// renderer that throws comes back as an error, so the element can show a note
// and still draw the rest of the transcript.
export function renderCard(card: ToolCard, renderers: ReadonlyMap<string, ToolRenderer>): CardView | null {
  const render = renderers.get(card.call.name);
  if (!render) return null;
  try {
    const node = render(card.result, card.call);
    return node ? { node } : null;
  } catch (e) {
    return { error: e instanceof Error ? e.message : String(e) };
  }
}
