import { toJson } from "@bufbuild/protobuf";
import { ToolResultSchema, type Frame, type RunnerEvent } from "@panyam/chakra-web";
import type { ChatResult } from "@panyam/chakra-web/view";

// ToolLine is one tool call of the session.
export interface ToolLine {
  id: string;
  name: string;
  status: "running" | "done" | "error" | "denied" | "cancelled";
  // anchor is how many transcript lines existed when the call began. A turn
  // can have a message, a call, then another message.
  anchor: number;
  // result is what the tool returned, or why it didn't run.
  result?: ChatResult;
}

// Activity is what the chat shows besides the transcript: the latest turn's
// thinking, and every tool call. ConversationStore keeps the transcript, and
// this keeps the rest. A new turn clears the thinking. anchor is how many
// transcript lines existed when the turn began. The chat draws the thinking
// there, after the question, and each call at its own anchor.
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

// ended is what a call's last event says came of it.
function ended(re: RunnerEvent["event"]): ChatResult | undefined {
  const text = (t: string) => (t ? { content: [{ type: "text", text: t }] } : undefined);
  switch (re.case) {
    case "toolEnd":
      return re.value.result && toJson(ToolResultSchema, re.value.result);
    case "toolError":
      return text(re.value.error);
    case "toolDenied":
    case "toolCancelled":
    case "toolUnavailable":
      return text(re.value.reason);
  }
  return undefined;
}

// foldActivity applies one host event. transcriptLength is the number of
// transcript lines after the event. A turn-begin and a tool-begin record it as
// their anchor. Events it doesn't use return the same object, so a caller can skip
// a render.
export function foldActivity(a: Activity, ev: Frame, transcriptLength = 0): Activity {
  if (ev.event.case !== "runnerEvent") return a;
  const re = ev.event.value.event;
  switch (re.case) {
    case "turnBegin":
      // A turn that broke off can leave a call with no end.
      return { thinking: "", anchor: transcriptLength, tools: a.tools.map((t) => (t.status === "running" ? { ...t, status: "cancelled" } : t)) };
    case "thinkingDelta":
      return { ...a, thinking: a.thinking + re.value.text };
    case "toolBegin": {
      const id = re.value.call?.id || String(a.tools.length);
      return { ...a, tools: [...a.tools, { id, name: re.value.call?.name || "tool", status: "running", anchor: transcriptLength }] };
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
  // A tool that ran and reports its own failure ends with toolEnd too.
  const status = re.case === "toolEnd" && re.value.result?.isError ? "error" : endStatus[re.case];
  const id = re.value.call?.id;
  let hit = false;
  const tools = a.tools.map((t) => {
    if (hit || t.status !== "running" || (id && t.id !== id)) return t;
    hit = true;
    const result = ended(re);
    return { ...t, status, ...(result ? { result } : {}) };
  });
  return hit ? { ...a, tools } : a;
}
