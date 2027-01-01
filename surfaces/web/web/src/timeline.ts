import { createSignal, type Accessor } from "solid-js";
import type { Frame, RunnerEvent } from "@panyam/chakra-web";
import { sessionMessageText } from "./messages.js";

// timeline.ts projects the whole event stream into a scrollable, filterable
// ledger: one entry per event, tagged by kind with a short human summary. It is
// the raw audit view beside the conversation — every domain event the host
// announced, in order. Bounded to the most recent MAX_ENTRIES so a long session
// does not grow without bound (Watch replays from offset 0, so the reduce is
// idempotent over a reconnect and simply refills the ring).

// MAX_ENTRIES caps the retained ledger. The newest are kept.
export const MAX_ENTRIES = 500;

// TimelineEntry is one row: a monotonic seq for keying, the event kind, and
// a one-line summary. For runner events the effective kind is the inner
// RunnerEvent kind so the filter distinguishes text from tool activity.
export interface TimelineEntry {
  seq: number;
  kind: string;
  summary: string;
}

// TimelineStore holds the ledger plus the set of kinds seen (for a filter UI)
// and the active filter. entries() applies the filter; allEntries() is the raw
// ring for counting.
export interface TimelineStore {
  entries: Accessor<TimelineEntry[]>;
  kinds: Accessor<string[]>;
  filter: Accessor<string>;
  setFilter: (kind: string) => void;
  ingest: (ev: Frame) => void;
  reset: () => void;
}

// summarize renders a compact one-line description of an event. The runner
// case unwraps the inner RunnerEvent so tool and text activity read distinctly.
export function summarize(ev: Frame): { kind: string; summary: string } {
  const e = ev.event;
  if (e.case === "runnerEvent") return { kind: e.value.kind, summary: summarizeRunner(e.value) };
  return { kind: ev.kind || "(unknown)", summary: summarizeHost(ev) };
}

function summarizeRunner(re: RunnerEvent): string {
  const e = re.event;
  switch (e.case) {
    case "textDelta":
      return e.value.text.trim() || "(text)";
    case "textWithdrawn":
      return `${e.value.kept ? "cut short" : "withdrawn"}: ${e.value.reason}`;
    case "toolBegin":
      return `→ ${e.value.call?.name ?? "tool"}`;
    case "toolEnd":
      return `${e.value.call?.name ?? "tool"} ${e.value.result?.isError ? "✗" : "✓"}`;
    case "toolError":
      return `${e.value.call?.name ?? "tool"}: ${e.value.error}`.trim();
    case "toolDenied":
    case "toolCancelled":
    case "toolUnavailable":
      return `${e.value.call?.name ?? "tool"}: ${e.value.reason}`.trim();
    case "stepDone": {
      const { model, usage } = e.value;
      return `step ${re.step || "?"}${model ? ` on ${model}` : ""} (${usage?.inputTokens ?? 0} in / ${usage?.outputTokens ?? 0} out)`;
    }
    case "compaction":
      return `compacted ${e.value.before} → ${e.value.after} msgs`;
    default:
      return re.kind;
  }
}

function summarizeHost(ev: Frame): string {
  const e = ev.event;
  switch (e.case) {
    case "subAgentEvent":
      return `[${e.value.scope}] ${e.value.event?.kind ?? ""}`.trim();
    case "turnDone":
      return `turn done (${e.value.result?.steps ?? 0} steps)`;
    case "turnFailed":
      return e.value.error || "turn failed";
    case "turnCancelled":
      return "turn cancelled";
    case "sessionChanged":
      return `session ${ev.runId || "(none)"}`;
    case "sessionWarn":
      return e.value.error || "persistence degraded";
    case "triggerFired":
      return e.value.label || "trigger";
    case "sessionMessage":
      return sessionMessageText(e.value);
    case "skillsLoaded":
      return `${e.value.serverId}: ${e.value.loaded} loaded, ${e.value.skipped} skipped`;
    case "skillSkipped":
      return `${e.value.uri}: ${e.value.error}`.trim();
    case "eventDropped":
      return `${e.value.serverId} dropped ${e.value.eventName}`.trim();
    case "serverStateChanged":
      return `${e.value.serverId} → ${e.value.state}`.trim();
    case "handoff":
      return `${e.value.from || "?"} → ${e.value.to || "?"}`;
    case "message":
      return e.value.text;
    case "elicitRequest":
      return e.value.request?.message || "ask";
    case "elicitResolved":
      return `resolved by ${e.value.by || "?"}`;
    case "sessionUpdated":
      return `${e.value.text}${e.value.by ? ` (from ${e.value.by})` : ""}`;
    default:
      return "";
  }
}

export function createTimelineStore(): TimelineStore {
  const [entries, setEntries] = createSignal<TimelineEntry[]>([]);
  const [kinds, setKinds] = createSignal<string[]>([]);
  const [filter, setFilter] = createSignal("");
  let seq = 0;
  const seen = new Set<string>();
  let ring: TimelineEntry[] = [];

  const apply = () => {
    const f = filter();
    setEntries(f ? ring.filter((e) => e.kind === f) : [...ring]);
  };

  const ingest = (ev: Frame): void => {
    if (!ev.kind) return;
    const { kind, summary } = summarize(ev);
    ring.push({ seq: seq++, kind, summary });
    if (ring.length > MAX_ENTRIES) ring = ring.slice(ring.length - MAX_ENTRIES);
    if (!seen.has(kind)) {
      seen.add(kind);
      setKinds([...seen].sort());
    }
    apply();
  };

  return {
    entries,
    kinds,
    filter,
    setFilter: (k) => {
      setFilter(k);
      apply();
    },
    ingest,
    reset: () => {
      ring = [];
      seq = 0;
      seen.clear();
      setKinds([]);
      setFilter("");
      setEntries([]);
    },
  };
}
