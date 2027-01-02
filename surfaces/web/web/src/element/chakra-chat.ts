import { createEffect, createRoot, createSignal } from "solid-js";
import { hostClient, scoped, sessionFiles, type Frame } from "@panyam/chakra-web";
import { createConversationStore, type ConversationStore } from "../conversation.js";
import { WatchStream } from "@panyam/chakra-web";
import type { ChakraChatView, ChatItem, ChatState, ChatViewEvents } from "@panyam/chakra-web/view";
import "@panyam/chakra-web/view";
import { chatState, type Between } from "../chat-items.js";
import type { Activity } from "./activity.js";
import { foldCards, renderCard, type ToolCard, type ToolRenderer } from "./cards.js";
import { chatTools, type Prompt } from "./prompts.js";

// ToolRoomLike is the part of @panyam/mcpkit-rooms' ToolRoom the element
// uses. The client loads only when a page sets room-join, so its types are
// kept out of the element's own surface.
interface ToolRoomLike {
  readonly room: string;
  readonly closed: Promise<void>;
  registerTool(tool: unknown): { unregister(): void };
  setAgentsAllowed(allowed: boolean): void;
  onToolRefused(fn: (r: { name: string; reason: string }) => void): void;
  leave(): void;
}

// <chakra-chat> is an assistant panel any page can drop in, with no build
// step and no framework (#314). It talks to an agentweb server's HostService
// over Connect, the same API agentweb's own page uses.
//
//   <script type="module" src="http://localhost:8090/static/chakra-chat.js"></script>
//   <chakra-chat server-url="http://localhost:8090" product="chat"></chakra-chat>
//
// Attributes:
//   server-url  the agentweb origin. Defaults to the page's own origin.
//   product     the kind of session to start, such as "coding" ("" is chat).
//               Before #811 this was "profile", which still works, since a
//               page that sets only that would otherwise get chat.
//   session-id  a session to resume. Without one, the element creates a
//               session, sets this attribute, and fires "chakra-session" with
//               { sessionId } so the page can keep it for a reload.
//   token       agentweb's --access-token, when the server sets one.
//   room-join   a rooms join endpoint on the page's own app (#324). The
//               element joins the relay room it names, so tools the page
//               registers on el.room reach agents attached to that room.
//               It shows a switch for the user to let the agent use the
//               page, off until they turn it on.
//   chat-tools  "off" skips the element's own room tools, ask_yes_no and
//               ask_choice, which show a question in the panel and return
//               the user's pick to the agent.
//   tool-results  "off" shows that a tool ran, and not what it returned. The
//               browser still gets the results, so this hides them from the
//               panel and doesn't keep them secret.
//
// A page shows a tool's result as a card in the transcript with renderTool
// (#496):
//
//   chat.renderTool("search_cars", (result) => carList(result.structuredContent));
//
// A tool without a renderer shows the start of its result under its line.
//
// Changing any attribute reconnects, except the element setting session-id
// on itself after it creates the session. The page needs to be on an origin
// the server allows (agentweb --allow-origin; localhost always is).
//
// The panel is a <chakra-chat-view>, and its --chakra-* colors work here too.
//
// Solid's reactive core runs inside the bundle to share ConversationStore
// with agentweb's page. It never touches the page's DOM or globals, so a page
// built on React, Solid or anything else hosts the element unchanged.
export class ChakraChat extends HTMLElement {
  static observedAttributes = ["server-url", "product", "profile", "session-id", "token", "room-join", "chat-tools", "tool-results"];

  private root: ShadowRoot;
  private view: ChakraChatView;
  // base is what the session shows. failure and note are the element's own
  // error and notice.
  private base: ChatState = { items: [] };
  private failure = "";
  private note = "";
  private dispose: (() => void) | null = null;
  private watch: WatchStream | null = null;
  private store: ConversationStore | null = null;
  private settingSession = false;
  private generation = 0;
  private toolRoom: ToolRoomLike | null = null;
  private roomReady: Promise<ToolRoomLike | null> = Promise.resolve(null);
  private setPrompts: ((fn: (p: Prompt[]) => Prompt[]) => void) | null = null;
  private renderers = new Map<string, ToolRenderer>();
  private cardItems = new WeakMap<ToolCard, ChatItem | null>();

  constructor() {
    super();
    this.root = this.attachShadow({ mode: "open" });
    this.root.innerHTML = TEMPLATE;
    // createElement gives a working view at once. One written in TEMPLATE
    // would start only when the element joins the page.
    this.view = document.createElement("chakra-chat-view");
    const bar = this.root.querySelector<HTMLElement>(".room")!;
    this.view.append(bar);
    this.root.append(this.view);
    const allow = bar.querySelector("input")!;
    allow.addEventListener("change", () => this.toolRoom?.setAgentsAllowed(allow.checked));
    this.on("chat-send", ({ text }) => void this.store?.submit(text));
    this.on("chat-ask", ({ action }) => void this.store?.respondToAsk(action as "accept" | "decline" | "cancel"));
    this.on("chat-field", ({ name, value }) => this.store?.setAskField(name, value));
    this.on("chat-dismiss", () => {
      this.note = "";
      this.store?.dismissResolved();
      this.show();
    });
    this.show();
  }

  // on handles one of the view's events. The view is inside this element, so
  // its events stop here and don't reach the page.
  private on<K extends keyof ChatViewEvents>(name: K, fn: (detail: ChatViewEvents[K]) => void): void {
    this.view.addEventListener(name, (e) => {
      e.stopPropagation();
      fn((e as CustomEvent<ChatViewEvents[K]>).detail);
    });
  }

  connectedCallback(): void {
    void this.start();
  }

  disconnectedCallback(): void {
    this.stop();
  }

  attributeChangedCallback(name: string, oldValue: string | null, newValue: string | null): void {
    if (oldValue === newValue || !this.isConnected) return;
    if (name === "session-id" && this.settingSession) return;
    this.stop();
    void this.start();
  }

  // sessionId is the session the element is attached to, once it has one.
  get sessionId(): string {
    return this.getAttribute("session-id") ?? "";
  }

  // room is the relay room the element joined for room-join, or null before
  // it has joined or without room-join. It is @panyam/mcpkit-rooms' ToolRoom,
  // and a page offers the agent a tool with room.registerTool, in WebMCP's
  // registerTool shape. whenRoom resolves once the join settles, with null
  // when there is no room or the join failed. "chakra-room" fires with
  // { room } when a join succeeds. Changing an attribute starts over, so call
  // whenRoom again after one.
  get room(): ToolRoomLike | null {
    return this.toolRoom;
  }

  whenRoom(): Promise<ToolRoomLike | null> {
    return this.roomReady;
  }

  // renderTool shows each later successful result of the named tool as a
  // card in the transcript, in place of the panel's own view of it. render gets the tool's result (content,
  // structuredContent) and its call, and returns a node, or null for no card.
  // The element calls it once per result and keeps the node, so the node can
  // hold its own state. A card sits where its turn's tool calls are, and stays
  // there after the turn ends. Results that arrived before renderTool get no
  // card. Registering a name again replaces its renderer, and the returned
  // function removes it. Renderers survive reconnects.
  renderTool(name: string, render: ToolRenderer): () => void {
    this.renderers.set(name, render);
    return () => {
      if (this.renderers.get(name) === render) this.renderers.delete(name);
    };
  }

  private stop(): void {
    this.generation++;
    this.watch?.stop();
    this.watch = null;
    this.dispose?.();
    this.dispose = null;
    this.store = null;
    this.setPrompts = null;
    this.toolRoom?.leave();
    this.toolRoom = null;
    this.renderRoomBar();
  }

  private async start(): Promise<void> {
    const gen = ++this.generation;
    let settleRoom: (r: ToolRoomLike | null) => void = () => {};
    this.roomReady = new Promise((resolve) => (settleRoom = resolve));
    try {
      settleRoom(await this.startSession(gen));
    } catch {
      settleRoom(null);
    }
  }

  // startSession attaches to or creates the session, starts the Watch, and
  // joins the page's room when room-join is set. It returns the room, or
  // null without one.
  private async startSession(gen: number): Promise<ToolRoomLike | null> {
    const serverUrl = this.getAttribute("server-url") || location.origin;
    const token = this.getAttribute("token") ?? "";
    const client = hostClient(token, serverUrl);
    let sessionId = this.sessionId;
    this.showError("");
    if (!sessionId) {
      try {
        const resp = await client.createSession({ product: this.getAttribute("product") ?? this.getAttribute("profile") ?? "" });
        sessionId = resp.sessionId;
      } catch (e) {
        if (gen === this.generation) this.showError(`could not start a session: ${message(e)}`);
        return null;
      }
      if (gen !== this.generation) return null;
      this.settingSession = true;
      this.setAttribute("session-id", sessionId);
      this.settingSession = false;
      this.dispatchEvent(new CustomEvent("chakra-session", { detail: { sessionId }, bubbles: true, composed: true }));
    }
    if (gen !== this.generation) return null;

    const session = scoped(client, sessionId);
    this.view.files = sessionFiles(sessionId, token, serverUrl);
    createRoot((dispose) => {
      this.dispose = dispose;
      const store = createConversationStore(session);
      const [prompts, setPrompts] = createSignal<Prompt[]>([]);
      const [cards, setCards] = createSignal<ToolCard[]>([]);
      this.setPrompts = setPrompts;
      this.store = store;
      this.watch = new WatchStream(session, (ev) => {
        store.ingest(ev);
        setCards((c) => foldCards(c, ev, transcriptAnchor(store.work(), ev), (name) => this.renderers.has(name)));
      });
      this.watch.start();
      createEffect(() => this.render(store, cards(), prompts()));
    });
    const join = this.getAttribute("room-join");
    return join ? this.joinRoom(gen, join) : null;
  }

  // joinRoom loads the rooms client, joins the endpoint's room, and registers
  // the element's own prompt tools there. A failed join shows an error and
  // leaves the chat working without a room.
  private async joinRoom(gen: number, endpoint: string): Promise<ToolRoomLike | null> {
    let room: ToolRoomLike;
    try {
      const rooms = await import("@panyam/mcpkit-rooms");
      room = (await rooms.joinToolRoomFrom(new URL(endpoint, location.href).toString())) as unknown as ToolRoomLike;
    } catch (e) {
      if (gen === this.generation) this.showError(`could not join the page's room: ${message(e)}`);
      return null;
    }
    if (gen !== this.generation) {
      room.leave();
      return null;
    }
    this.toolRoom = room;
    room.onToolRefused((r) => this.showNotice(`the room refused tool ${r.name}: ${r.reason}`));
    if (this.getAttribute("chat-tools") !== "off") {
      for (const tool of chatTools((p) => this.showPrompt(p))) room.registerTool(tool);
    }
    void room.closed.then(() => {
      if (this.toolRoom !== room) return;
      this.toolRoom = null;
      this.renderRoomBar();
    });
    this.renderRoomBar();
    this.dispatchEvent(new CustomEvent("chakra-room", { detail: { room }, bubbles: true, composed: true }));
    return room;
  }

  private showPrompt(p: Prompt): () => void {
    this.setPrompts?.((ps) => [...ps, p]);
    return () => this.setPrompts?.((ps) => ps.filter((q) => q.id !== p.id));
  }

  private renderRoomBar(): void {
    const bar = this.root.querySelector<HTMLElement>(".room")!;
    const box = bar.querySelector("input")!;
    bar.hidden = !this.toolRoom;
    if (!this.toolRoom) box.checked = false;
  }

  private showNotice(text: string): void {
    this.note = text;
    this.show();
  }

  private render(store: ConversationStore, cards: ToolCard[], prompts: Prompt[]): void {
    const extra: Between[] = cards.flatMap((c, i) => {
      const item = this.cardItem(c, `card ${i}`);
      return item ? [{ anchor: c.anchor, item }] : [];
    });
    const state = chatState(store, { answers: false, actions, extra, hideResult: (t) => this.getAttribute("tool-results") === "off" || (t.status === "done" && this.renderers.has(t.name)) });
    this.base = { ...state, items: [...state.items, ...prompts.map((p) => this.promptItem(p))] };
    this.show();
  }

  private show(): void {
    const s = this.base;
    this.view.state = { ...s, notice: s.notice || this.note, dismissible: true, error: s.error || this.failure, placeholder: "Ask the agent…" };
  }

  // cardItem renders a card once and keeps it, since render runs for every
  // piece of streamed text.
  private cardItem(card: ToolCard, id: string): ChatItem | null {
    if (this.cardItems.has(card)) return this.cardItems.get(card)!;
    const view = renderCard(card, this.renderers);
    const tool = card.call.name;
    let item: ChatItem | null = null;
    if (view && "node" in view) item = { id, role: "card", tool, node: view.node };
    else if (view) item = { id, role: "tool", status: "error", text: `${tool} · card failed: ${view.error}` };
    this.cardItems.set(card, item);
    return item;
  }

  private promptItems = new WeakMap<Prompt, ChatItem>();

  private promptItem(p: Prompt): ChatItem {
    let item = this.promptItems.get(p);
    if (!item) this.promptItems.set(p, (item = { id: `prompt ${p.id}`, role: "prompt", node: promptCard(p) }));
    return item;
  }

  private showError(text: string): void {
    this.failure = text;
    this.show();
  }
}

const actions = (["accept", "decline", "cancel"] as const).map((action) => ({ action, label: action }));

// transcriptAnchor is where a finished call's card goes, beside the call.
function transcriptAnchor(a: Activity, ev: Frame): number {
  const re = ev.event.case === "runnerEvent" ? ev.event.value.event : undefined;
  const id = re?.case === "toolEnd" ? re.value.call?.id : undefined;
  // From the end, since an earlier turn can have a call with the same id.
  return a.tools.filter((t) => t.id === id).at(-1)?.anchor ?? a.anchor;
}

function promptCard(p: Prompt): HTMLElement {
  const el = document.createElement("div");
  el.setAttribute("role", "group");
  el.setAttribute("aria-label", "the agent asks you");
  const q = document.createElement("p");
  q.textContent = p.question;
  const row = document.createElement("div");
  row.className = "buttons";
  for (const option of p.options) {
    const b = document.createElement("button");
    b.type = "button";
    b.textContent = option;
    b.addEventListener("click", () => p.answer(option));
    row.append(b);
  }
  el.append(q, row);
  return el;
}

function message(e: unknown): string {
  return e instanceof Error ? e.message : String(e);
}

const TEMPLATE = `
<style>
  :host { display: block; min-height: 240px; height: 100%; box-sizing: border-box; overflow: hidden;
    border: 1px solid var(--chakra-border, #d2d2d7); border-radius: 8px; }
  @media (prefers-color-scheme: dark) { :host { border-color: var(--chakra-border, #3a3a3c); } }
  .room { display: block; font-size: 12px; color: var(--chakra-muted, #6e6e73); padding: 0 12px 6px; }
  @media (prefers-color-scheme: dark) { .room { color: var(--chakra-muted, #a1a1a6); } }
  .room[hidden] { display: none; }
</style>
<label class="room" slot="above-input" hidden><input type="checkbox"> Let the agent use this page</label>
`;

if (!customElements.get("chakra-chat")) customElements.define("chakra-chat", ChakraChat);
