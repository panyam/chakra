import { createSignal, type Accessor } from "solid-js";
import { toJson } from "@bufbuild/protobuf";
import { ValueSchema } from "@bufbuild/protobuf/wkt";
import type { Frame, ProcessOutput, ToolResult } from "@panyam/chakra-web";

// tools.ts projects the tool-call lifecycle off the runner stream into an
// inspector: one row per call, matched begin→end by the provider call id, with
// its arguments, terminal status, and a result preview. It also detects an
// offloaded result — when OffloadingSource replaces a large result with a stub
// ("[tool result NB, stored as res:...]") — and surfaces the ref, since the
// blob itself is fetched internally via read_tool_result and is not exposed on
// the web bridge (so the panel shows the stub + ref, not the full blob).
//
// A process started with exec_command keeps printing after its call returns.
// Its output arrives as process-output events keyed by the process id, which
// the call's result names as session_id; output can arrive before that result
// does, so it is held per process until a call claims it.

// ToolStatus is the terminal disposition of a call (running until it lands).
export type ToolStatus = "running" | "ok" | "error" | "denied" | "cancelled" | "unavailable";

// ToolCallEntry is one inspected call.
export interface ToolCallEntry {
  id: string;
  name: string;
  args: string;
  status: ToolStatus;
  preview: string;
  offloaded: boolean;
  ref: string;
  // process is the id of the process this call started, and output what it
  // has printed so far (the tail, escape sequences stripped). exitCode stays
  // null while it runs; streamPaused says the host stopped streaming it.
  process: string;
  output: string;
  exitCode: number | null;
  streamPaused: boolean;
  // tty says the process runs on a terminal (#218). raw is then its output
  // with the escape sequences kept, for the terminal view, and rawTotal counts
  // every character ever received, so the view can write only what's new even
  // after the kept tail is cut. cols and rows are the terminal's size.
  tty: boolean;
  raw: string;
  rawTotal: number;
  cols: number;
  rows: number;
  // source is the reporting extension (ProcessOutput.source), which the
  // process controls below address together with the process id.
  source: string;
}

// ProcessControl drives a process from the terminal view: resize its terminal
// to fit, and send what the user types (#218). Both go to the server, which
// passes them to the extension that owns the process.
export interface ProcessControl {
  resize: (source: string, id: string, cols: number, rows: number) => Promise<void>;
  write: (source: string, id: string, data: string) => Promise<void>;
}

// outputView is how the panel shows a call's process output: a terminal for a
// tty process, plain text otherwise, and nothing when there's no output yet.
export function outputView(c: ToolCallEntry): "terminal" | "plain" | "none" {
  if (c.tty && c.raw) return "terminal";
  return c.output ? "plain" : "none";
}

// OUTPUT_KEEP bounds the output kept per row; older output is dropped first.
const OUTPUT_KEEP = 64 * 1024;

// ANSI matches terminal escape sequences, which a tty process prints. The panel
// shows plain text; a terminal view would render them instead.
// eslint-disable-next-line no-control-regex
const ANSI = /\x1b\[[0-9;?]*[ -\/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b[@-Z\\-_]/g;

interface ProcState {
  output: string;
  exitCode: number | null;
  paused: boolean;
  tty: boolean;
  raw: string;
  rawTotal: number;
  cols: number;
  rows: number;
  source: string;
}

const newProc = (): ProcState => ({ output: "", exitCode: null, paused: false, tty: false, raw: "", rawTotal: 0, cols: 0, rows: 0, source: "" });

function keepTail(s: string): string {
  return s.length > OUTPUT_KEEP ? s.slice(s.length - OUTPUT_KEEP) : s;
}

export interface ToolStore {
  calls: Accessor<ToolCallEntry[]>;
  // control drives a process from its terminal view; undefined where the
  // page has no server to send to.
  control?: ProcessControl;
  offloadedCount: Accessor<number>;
  ingest: (ev: Frame) => void;
  reset: () => void;
}

// OFFLOAD_STUB matches the stub OffloadingSource writes, capturing the ref. The
// stub text is "[tool result <N>B, stored as <ref>]\npreview: ...".
const OFFLOAD_STUB = /stored as (\S+?)\]/;

// detectOffload returns the offload ref if text is an offload stub, else "".
export function detectOffload(text: string): string {
  const m = OFFLOAD_STUB.exec(text);
  return m ? m[1] : "";
}

// resultText returns the first text content item of a tool result, or "".
function resultText(r: ToolResult | undefined): string {
  for (const c of r?.content ?? []) if (c.type === "text" && c.text) return c.text;
  return "";
}

// startedProcess returns the session_id in a tool's structured content, or "".
function startedProcess(r: ToolResult | undefined): string {
  const sc = r?.structuredContent && toJson(ValueSchema, r.structuredContent);
  if (!sc || typeof sc !== "object" || Array.isArray(sc)) return "";
  return typeof sc.session_id === "string" ? sc.session_id : "";
}

function snippet(s: string, n = 160): string {
  const t = s.replace(/\s+/g, " ").trim();
  return t.length > n ? t.slice(0, n) + "…" : t;
}

export function createToolStore(control?: ProcessControl): ToolStore {
  const [calls, setCalls] = createSignal<ToolCallEntry[]>([]);
  let ring: ToolCallEntry[] = [];
  const idx = new Map<string, number>();

  // update writes a NEW entry object for id (creating one if a terminal event
  // arrives without a preceding tool-begin, defensive over a replay boundary),
  // then re-emits. New objects, not in-place mutation: Solid's <For> keys rows
  // by reference, so a mutated-in-place entry would never re-render.
  const update = (id: string, name: string, patch: Partial<ToolCallEntry>): void => {
    const base: ToolCallEntry =
      idx.has(id) ? ring[idx.get(id)!] : { id, name: name || "tool", args: "", status: "running", preview: "", offloaded: false, ref: "", process: "", output: "", exitCode: null, streamPaused: false, tty: false, raw: "", rawTotal: 0, cols: 0, rows: 0, source: "" };
    const next = { ...base, ...patch };
    if (name && !next.name) next.name = name;
    if (idx.has(id)) ring = ring.map((e, i) => (i === idx.get(id)! ? next : e));
    else {
      idx.set(id, ring.length);
      ring = [...ring, next];
    }
    setCalls(ring);
  };

  const procs = new Map<string, ProcState>();
  const owner = new Map<string, string>(); // process id -> the call that started it

  const showProcess = (procId: string): void => {
    const callId = owner.get(procId);
    const st = procs.get(procId);
    if (!callId || !st) return;
    update(callId, "", {
      process: procId,
      output: st.output,
      exitCode: st.exitCode,
      streamPaused: st.paused,
      tty: st.tty,
      raw: st.raw,
      rawTotal: st.rawTotal,
      cols: st.cols,
      rows: st.rows,
      source: st.source,
    });
  };

  const ingestOutput = (o: ProcessOutput): void => {
    if (!o.processId) return;
    const st = procs.get(o.processId) ?? newProc();
    if (o.source) st.source = o.source;
    let add = "";
    if (o.dropped) add += `… ${o.dropped} bytes dropped …\n`;
    add += o.text.replace(ANSI, "");
    st.output = keepTail(st.output + add);
    if (o.tty) {
      st.tty = true;
      st.cols = o.cols;
      st.rows = o.rows;
      let raw = o.text;
      if (o.dropped) raw = `\r\n… ${o.dropped} bytes dropped …\r\n` + raw;
      st.raw = keepTail(st.raw + raw);
      st.rawTotal += raw.length;
    }
    if (o.paused) st.paused = true;
    if (o.exited) st.exitCode = o.exitCode;
    procs.set(o.processId, st);
    showProcess(o.processId);
  };

  const ingest = (ev: Frame): void => {
    if (ev.event.case === "processOutput") {
      ingestOutput(ev.event.value);
      return;
    }
    if (ev.event.case !== "runnerEvent") return;
    const re = ev.event.value.event;
    switch (re.case) {
      case "toolBegin": {
        const tc = re.value.call;
        if (tc?.id) update(tc.id, tc.name, { args: snippet(tc.argsJson, 200) });
        break;
      }
      case "toolEnd": {
        const { call: tc, result } = re.value;
        if (!tc?.id) return;
        const text = resultText(result);
        const ref = detectOffload(text);
        update(tc.id, tc.name, {
          status: result?.isError ? "error" : "ok",
          preview: snippet(text),
          offloaded: ref !== "",
          ref,
        });
        // The first call naming a process started it; write_stdin and
        // kill_process name it too, and leave it where it is.
        const procId = startedProcess(result);
        if (procId && !owner.has(procId)) {
          owner.set(procId, tc.id);
          if (!procs.has(procId)) procs.set(procId, newProc());
          showProcess(procId);
        }
        break;
      }
      case "toolError":
        if (re.value.call?.id) update(re.value.call.id, re.value.call.name, { status: "error", preview: snippet(re.value.error) });
        break;
      case "toolDenied":
        if (re.value.call?.id) update(re.value.call.id, re.value.call.name, { status: "denied", preview: snippet(re.value.reason) });
        break;
      case "toolCancelled":
        if (re.value.call?.id) update(re.value.call.id, re.value.call.name, { status: "cancelled", preview: snippet(re.value.reason) });
        break;
      case "toolUnavailable":
        if (re.value.call?.id) update(re.value.call.id, re.value.call.name, { status: "unavailable", preview: snippet(re.value.reason) });
        break;
    }
  };

  return {
    calls,
    control,
    offloadedCount: () => ring.filter((c) => c.offloaded).length,
    ingest,
    reset: () => {
      ring = [];
      idx.clear();
      procs.clear();
      owner.clear();
      setCalls([]);
    },
  };
}
