import type { Frame } from "@panyam/chakra-web";

// ToolLine is one tool call in the turn on screen.
export interface ToolLine {
  id: string;
  name: string;
  status: "running" | "done" | "error" | "denied" | "cancelled";
}

// Activity is what the element shows for the latest turn besides the
// transcript: its thinking text and its tool calls. ConversationStore keeps
// the transcript, and this keeps the rest. A new turn clears it, so the tools
// of the last turn stay visible until the next one starts. anchor is how many
// transcript lines existed when the turn began. The element draws the
// activity there, so it sits after the question and before the answer.
export interface Activity {
  thinking: string;
  tools: ToolLine[];
  anchor: number;
}

export const emptyActivity: Activity = { thinking: "", tools: [], anchor: 0 };

const endStatus = {
  toolEnd: "done",
  toolError: "error",
  toolDenied: "denied",
  toolCancelled: "cancelled",
  toolUnavailable: "error",
} as const;

// foldActivity applies one host event. transcriptLength is the number of
// transcript lines after the event, and a turn-begin records it as the
// anchor. Events it doesn't use return the same object, so a caller can skip
// a render.
export function foldActivity(a: Activity, ev: Frame, transcriptLength = 0): Activity {
  if (ev.event.case !== "runnerEvent") return a;
  const re = ev.event.value.event;
  switch (re.case) {
    case "turnBegin":
      return { ...emptyActivity, anchor: transcriptLength };
    case "thinkingDelta":
      return { ...a, thinking: a.thinking + re.value.text };
    case "toolBegin": {
      const id = re.value.call?.id || String(a.tools.length);
      return { ...a, tools: [...a.tools, { id, name: re.value.call?.name || "tool", status: "running" }] };
    }
    case "toolEnd":
    case "toolError":
    case "toolDenied":
    case "toolCancelled":
    case "toolUnavailable":
      break;
    default:
      return a;
  }
  const status = endStatus[re.case];
  const id = re.value.call?.id;
  let hit = false;
  const tools = a.tools.map((t) => {
    if (hit || t.status !== "running" || (id && t.id !== id)) return t;
    hit = true;
    return { ...t, status };
  });
  return hit ? { ...a, tools } : a;
}
