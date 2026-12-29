import { Code, ConnectError, type Client } from "@connectrpc/connect";
import type { HostService } from "./gen/chakra/web/v1/host_pb.js";
import type { Frame } from "./gen/chakra/web/v1/events_pb.js";

// WatchState is where a WatchStream's connection is. A stream starts
// connecting, is open once the server's first frame arrives, goes to
// reconnecting when the stream drops, and is closed after stop. A
// reconnecting state says which attempt comes next and how long the stream
// waits before it.
export type WatchState =
  | { kind: "connecting" }
  | { kind: "open" }
  | { kind: "reconnecting"; attempt: number; delayMs: number }
  | { kind: "closed" };

// WatchOptions are a WatchStream's optional callbacks.
export interface WatchOptions {
  // onOpen runs each time a stream opens, the first time and after each
  // reconnect.
  onOpen?: () => void;
  // onState runs on every change of WatchState, so a page can show a
  // "reconnecting" banner and clear it on "open".
  onState?: (state: WatchState) => void;
  // onReset runs when the server can't resume from the stream's cursor, for
  // example after the session switched runs. The stream then replays the
  // session from the start, so a page clears what it shows before the replay
  // arrives.
  onReset?: () => void;
}

// WatchStream subscribes to the host event log (HostService.Watch): the
// session replayed from the start, then live events. It hands each Frame to
// onEvent. When the stream ends or errors, it
// subscribes again with capped exponential backoff. It passes the cursor of
// the last event it applied as resume_cursor, so the server sends only what
// came after, also after a restart. It also passes its count as
// resume_after, for a server older than resume_cursor. A page's stores are
// usually not idempotent (a replayed turn-done pushes another assistant
// cell), and a server with a watch window ends every stream on purpose, so
// the cursor keeps a reconnect from doubling the transcript. When the server
// can't resume from the cursor (OUT_OF_RANGE), the stream calls onReset and
// replays from the start.
//
// The third argument is either an onOpen callback, as before, or WatchOptions.
export class WatchStream {
  private controller: AbortController | null = null;
  private closed = false;
  private retry = 0;
  // applied counts kinded frames handed to onEvent, the server's resume_after.
  private applied = 0;
  // cursor is the cursor of the last event handed to onEvent, the server's
  // resume_cursor.
  private cursor = "";
  private timer: ReturnType<typeof setTimeout> | null = null;
  private readonly opts: WatchOptions;

  constructor(
    private readonly client: Client<typeof HostService>,
    private readonly onEvent: (ev: Frame) => void,
    opts: (() => void) | WatchOptions = {},
  ) {
    this.opts = typeof opts === "function" ? { onOpen: opts } : opts;
  }

  // eventsApplied is how many events the stream has handed to onEvent. It is
  // the resume_after the next reconnect sends.
  get eventsApplied(): number {
    return this.applied;
  }

  // lastCursor is the cursor of the last event the stream handed to onEvent.
  // It is the resume_cursor the next reconnect sends, and empty before the
  // first event.
  get lastCursor(): string {
    return this.cursor;
  }

  start(): void {
    void this.run();
  }

  private async run(): Promise<void> {
    if (this.closed) return;
    this.controller = new AbortController();
    this.opts.onState?.({ kind: "connecting" });
    try {
      const iter = this.client.watch(
        { resumeAfter: BigInt(this.applied), resumeCursor: this.cursor },
        { signal: this.controller.signal },
      );
      let first = true;
      for await (const frame of iter) {
        if (first) {
          this.retry = 0;
          this.opts.onState?.({ kind: "open" });
          this.opts.onOpen?.();
          first = false;
        }
        // The first frame has no kind and isn't an event. A frame with an
        // event newer than this client still counts.
        if (!frame.kind) continue;
        this.applied++;
        if (frame.cursor) this.cursor = frame.cursor;
        this.onEvent(frame);
      }
    } catch (err) {
      // A drop, a network error, or an abort all land here. The stream
      // reconnects unless it was stopped. A cursor the server can't resume
      // from starts the session over.
      if (ConnectError.from(err).code === Code.OutOfRange) {
        this.cursor = "";
        this.applied = 0;
        this.opts.onReset?.();
      }
    }
    this.scheduleReconnect();
  }

  private scheduleReconnect(): void {
    if (this.closed || this.timer) return;
    const delayMs = Math.min(500 * 2 ** this.retry, 10000);
    this.retry++;
    this.opts.onState?.({ kind: "reconnecting", attempt: this.retry, delayMs });
    this.timer = setTimeout(() => {
      this.timer = null;
      void this.run();
    }, delayMs);
  }

  stop(): void {
    if (this.closed) return;
    this.closed = true;
    if (this.timer) clearTimeout(this.timer);
    this.timer = null;
    this.controller?.abort();
    this.opts.onState?.({ kind: "closed" });
  }
}
