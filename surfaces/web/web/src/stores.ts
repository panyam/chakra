import type { Client } from "@connectrpc/connect";
import type { HostService, SessionFiles } from "@panyam/chakra-web";
import type { Frame } from "@panyam/chakra-web";
import { createConversationStore, type ConversationStore } from "./conversation.js";
import type { ClientName } from "./client-name.js";
import { createSubAgentStore, type SubAgentStore } from "./subagents.js";
import { createTimelineStore, type TimelineStore } from "./timeline.js";
import { createMemoryStore, type MemoryStore } from "./memory.js";
import { createToolStore, type ToolStore } from "./tools.js";
import { createBudgetStore, type BudgetStore } from "./budget.js";

// PanelStores is the bundle of per-panel projections behind the workspace. The
// #1197 shell fed one ConversationStore off the Watch stream; #1198 adds the
// observability panels, each its own projection of the same stream. A single
// WatchStream feeds bundle.ingest, which fans one event to every store, so a
// turn streamed once lands in whichever panels are open (the same idempotent-
// over-replay contract the Conversation store already honors). The memory store
// also holds the client for its on-demand /memory read.
export interface PanelStores {
  conversation: ConversationStore;
  subAgents: SubAgentStore;
  timeline: TimelineStore;
  memory: MemoryStore;
  tools: ToolStore;
  budget: BudgetStore;
  ingest: (ev: Frame) => void;
  // listen calls fn with every event after the stores have applied it, for
  // views that react to the stream itself (the mobile bar's unread dots). It
  // returns the unsubscribe.
  listen: (fn: (ev: Frame) => void) => () => void;
}

export function createPanelStores(client: Client<typeof HostService>, me?: ClientName, files?: SessionFiles): PanelStores {
  const conversation = createConversationStore(client, me, files);
  const subAgents = createSubAgentStore();
  const timeline = createTimelineStore();
  const memory = createMemoryStore(client);
  const tools = createToolStore({
    resize: async (source, processId, cols, rows) => {
      await client.resizeProcess({ source, processId, cols, rows });
    },
    write: async (source, processId, data) => {
      await client.writeProcess({ source, processId, data });
    },
  });
  const budget = createBudgetStore();

  const sinks = [conversation, subAgents, timeline, memory, tools, budget];

  const listeners = new Set<(ev: Frame) => void>();

  const ingest = (ev: Frame): void => {
    for (const sink of sinks) sink.ingest(ev);
    for (const fn of listeners) fn(ev);
  };

  const listen = (fn: (ev: Frame) => void): (() => void) => {
    listeners.add(fn);
    return () => listeners.delete(fn);
  };

  return { conversation, subAgents, timeline, memory, tools, budget, ingest, listen };
}
