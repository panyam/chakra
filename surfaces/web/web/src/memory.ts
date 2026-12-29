import { createSignal, type Accessor } from "solid-js";
import type { Client } from "@connectrpc/connect";
import type { HostService } from "@panyam/chakra-web";
import type { Frame } from "@panyam/chakra-web";

// memory.ts is the memory inspector projection. Two sources feed it: the
// compaction events off the runner stream (the only memory-lifecycle event the
// RunnerEvent vocabulary carries — recall and injection are transient pre-turn
// transforms, not events), and an on-demand read of the working-memory summary
// via Dispatch("/memory") → CommandResult.message. The event side is a pure reduce
// (unit-testable); the summary is a manual refresh a panel button drives.

// Compaction is one recorded compaction pass: the message counts before/after
// the head was summarized.
export interface Compaction {
  seq: number;
  before: number;
  after: number;
}

export interface MemoryStore {
  compactions: Accessor<Compaction[]>;
  summary: Accessor<string>;
  refreshing: Accessor<boolean>;
  ingest: (ev: Frame) => void;
  refresh: () => Promise<void>;
  reset: () => void;
}

export function createMemoryStore(client: Client<typeof HostService>): MemoryStore {
  const [compactions, setCompactions] = createSignal<Compaction[]>([]);
  const [summary, setSummary] = createSignal("");
  const [refreshing, setRefreshing] = createSignal(false);
  let seq = 0;
  let ring: Compaction[] = [];

  const ingest = (ev: Frame): void => {
    if (ev.event.case !== "runnerEvent") return;
    const re = ev.event.value.event;
    if (re.case === "compaction") {
      ring = [...ring, { seq: seq++, before: re.value.before, after: re.value.after }];
      setCompactions(ring);
    }
  };

  const refresh = async (): Promise<void> => {
    setRefreshing(true);
    try {
      const resp = await client.dispatch({ line: "/memory" });
      setSummary(resp.result?.message || "(no summary)");
    } catch (e) {
      setSummary(e instanceof Error ? e.message : String(e));
    } finally {
      setRefreshing(false);
    }
  };

  return {
    compactions,
    summary,
    refreshing,
    ingest,
    refresh,
    reset: () => {
      ring = [];
      seq = 0;
      setCompactions([]);
      setSummary("");
    },
  };
}
