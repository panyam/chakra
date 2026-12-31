import { copyText } from "./clipboard.js";
import type { ChatResult } from "./content.js";
import "./diff.js";
import "./highlight.js";
import "./mermaid.js";
import { Viewer } from "./viewer.js";
import { drawResult } from "./result.js";
import { blockSource, drawMessage, drawQuestion, drawText, make, type Files, type MessageOptions } from "./message.js";

// ChatItem is one entry of the log.
export interface ChatItem {
  // id names the item across updates, so the view keeps its element. Without
  // one, the item's position names it. Two items can't share an id.
  id?: string;
  // role picks the style: user, assistant, system, tool, thinking, or a name
  // of the page's own.
  role: string;
  text?: string;
  // markdown formats text. It is on for an assistant's message unless this is
  // false. Leave a message out of items until it is complete, and put its text
  // in ChatState.streaming.
  markdown?: boolean;
  // from says who sent it, such as "from phone".
  from?: string;
  // note follows the text, such as "sent during the turn".
  note?: string;
  // status is a tool call's state, such as running, done or error.
  status?: string;
  // tool is the tool that a card belongs to.
  tool?: string;
  // result is what the tool returned. It shows under text, drawn by its content
  // type. Give the same object each time, since a new one is drawn again and
  // goes back to its preview.
  result?: ChatResult;
  // loadResult gets the whole result, when result is only its start. The view
  // calls it when the user expands the result.
  loadResult?: () => Promise<ChatResult>;
  // node is shown in place of text. The page makes it, and can keep updating
  // it.
  node?: Node;
}

// ChatField is a checkbox on a question.
export interface ChatField {
  name: string;
  title: string;
  value: boolean;
}

// ChatAsk is a question that waits for the user. It shows above the input box.
export interface ChatAsk {
  id: string | number;
  message: string;
  fields?: ChatField[];
  // actions are the buttons, in order. The primary one stands out.
  actions: { action: string; label: string; primary?: boolean }[];
}

// ChatState is everything the view shows. Set a new one to change it.
export interface ChatState {
  items: ChatItem[];
  // streaming is the message that is still arriving. It shows as plain text.
  streaming?: string;
  // pending says what the agent is doing while no text arrives.
  pending?: string;
  ask?: ChatAsk | null;
  notice?: string;
  // dismissible gives the notice a button that sends chat-dismiss.
  dismissible?: boolean;
  error?: string;
  placeholder?: string;
  // busy keeps what the user typed in the box, and Send off.
  busy?: boolean;
  // stoppable shows the Stop button.
  stoppable?: boolean;
}

// ChatViewEvents are the events the view sends, by name, with their detail.
export interface ChatViewEvents {
  "chat-send": { text: string };
  "chat-ask": { id: string | number; action: string };
  "chat-field": { id: string | number; name: string; value: boolean };
  "chat-stop": undefined;
  "chat-dismiss": undefined;
  // chat-link comes before a link opens. preventDefault keeps it from opening.
  // path is true for a link to a file, which opens nothing by itself.
  "chat-link": { href: string; path: boolean };
}

// <chakra-chat-view> draws a conversation: its messages, a question that waits
// for an answer, and an input box. It knows nothing about a server. The page
// sets state, and listens for what the user does:
//
//   const view = document.createElement("chakra-chat-view");
//   view.state = { items: [{ role: "assistant", text: "**Hi**" }] };
//   view.addEventListener("chat-send", (e) => ask(e.detail.text));
//
// Slots: "header" is above the log, and "above-input" is between the log and
// the input box.
//
// Colors come from --chakra-bg, --chakra-fg, --chakra-muted, --chakra-user,
// --chakra-panel, --chakra-border, --chakra-accent and --chakra-error. A page
// sets them on the element or above it. They have light and dark defaults.
export class ChakraChatView extends HTMLElement {
  // pathLinks makes a link to a path clickable. It sends chat-link with path
  // true, for a page that can open files. Set it before state.
  pathLinks = false;

  // maxLines is about how many lines of a message show. A longer one gets an
  // Expand button, which opens all of it full screen. Infinity shows every
  // message whole. Set it before state.
  maxLines = 40;

  // files says where the files of the results are, for a server that keeps them
  // apart. sessionFiles in @panyam/chakra-web makes one. Without it, such a file
  // shows as its type and size. Set it before state.
  files?: Files;

  // resultLines is about how many lines of a tool's result show before the user
  // expands it. Set it before state.
  resultLines = 10;

  private root: ShadowRoot;
  private parts: ReturnType<typeof findParts>;
  private current: ChatState = { items: [] };
  private drawn = new Map<string, { item: ChatItem; el: HTMLElement }>();
  private streamEl: HTMLElement | null = null;
  private pendingEl: HTMLElement | null = null;
  private askKey = "";
  private viewer = new Viewer();
  // following is true while the log is at its end, so new text scrolls into
  // view. It is false once the user scrolls up.
  private following = true;
  private resize: ResizeObserver | null = null;
  private systemTheme = matchMedia("(prefers-color-scheme: dark)");
  private onTheme = () => this.drawTheme();

  constructor() {
    super();
    this.root = this.attachShadow({ mode: "open" });
    this.root.innerHTML = TEMPLATE;
    this.parts = findParts(this.root);
    this.root.append(this.viewer.el);
    const { log, form, input } = this.parts;
    log.addEventListener("scroll", () => this.checkEnd());
    form.addEventListener("submit", (e) => {
      e.preventDefault();
      const text = input.value.trim();
      if (!text || this.current.busy) return;
      input.value = "";
      this.grow();
      this.following = true;
      this.toEnd();
      this.send("chat-send", { text });
    });
    input.addEventListener("input", () => {
      this.grow();
      this.drawForm();
    });
    input.addEventListener("keydown", (e) => {
      // Enter also picks a word in an input method, as for Japanese.
      if (e.key !== "Enter" || e.shiftKey || e.isComposing) return;
      e.preventDefault();
      form.requestSubmit();
    });
    this.root.addEventListener("click", (e) => this.clicked(e as MouseEvent));
    this.drawForm();
  }

  connectedCallback(): void {
    // The log changes height when a phone's keyboard opens, and when a hidden
    // panel shows again.
    this.resize = new ResizeObserver(() => {
      const { log } = this.parts;
      log.style.setProperty("--cv-log", `${log.clientHeight}px`);
      this.toEnd();
    });
    this.resize.observe(this.parts.log);
    this.systemTheme.addEventListener("change", this.onTheme);
    this.drawTheme();
  }

  disconnectedCallback(): void {
    this.resize?.disconnect();
    this.systemTheme.removeEventListener("change", this.onTheme);
  }

  // state is what the view shows. Items that didn't change keep their
  // elements, so a page can set it for each piece of text that arrives.
  get state(): ChatState {
    return this.current;
  }

  set state(s: ChatState) {
    this.current = s;
    this.drawTheme();
    this.drawLog();
    this.drawAsk();
    const { notice, noticeText, dismiss, error } = this.parts;
    noticeText.textContent = s.notice ?? "";
    notice.hidden = !s.notice;
    dismiss.hidden = !s.dismissible;
    if (error.textContent !== (s.error ?? "")) error.textContent = s.error ?? "";
    error.hidden = !s.error;
    this.drawForm();
    this.toEnd();
  }

  private send<K extends keyof ChatViewEvents>(name: K, detail?: ChatViewEvents[K]): boolean {
    return this.dispatchEvent(new CustomEvent(name, { detail, cancelable: true, bubbles: true, composed: true }));
  }

  private grow(): void {
    const { input } = this.parts;
    input.style.height = "auto";
    if (input.value) input.style.height = `${Math.min(input.scrollHeight + 2, 160)}px`;
  }

  private checkEnd(): void {
    const { log } = this.parts;
    if (log.clientHeight) this.following = log.scrollHeight - log.scrollTop - log.clientHeight < 24;
  }

  private toEnd(): void {
    const { log } = this.parts;
    if (this.following) log.scrollTop = log.scrollHeight;
  }

  private drawForm(): void {
    const { input, submit, stop } = this.parts;
    input.placeholder = this.current.placeholder ?? "Message the agent…";
    submit.disabled = !!this.current.busy || !input.value.trim();
    stop.hidden = !this.current.stoppable;
  }

  private drawLog(): void {
    const s = this.current;
    const next = new Map<string, { item: ChatItem; el: HTMLElement }>();
    s.items.forEach((item, i) => {
      const id = item.id ?? `#${i}`;
      const old = this.drawn.get(id);
      if (old && old.item.role === "thinking" && same(old.item, { ...item, text: old.item.text })) {
        // Thinking grows while the user may have it open.
        old.el.querySelector("div")!.textContent = item.text ?? "";
        next.set(id, { item, el: old.el });
        return;
      }
      next.set(id, old && same(old.item, item) ? old : { item, el: this.draw(item) });
    });
    this.drawn = next;
    this.streamEl = plain(this.streamEl, s.streaming, "assistant streaming");
    this.pendingEl = plain(this.pendingEl, s.pending, "system pending");
    const want = [...next.values()].map((d) => d.el);
    if (this.streamEl) want.push(this.streamEl);
    if (this.pendingEl) want.push(this.pendingEl);

    // Elements that stay in place are not touched, so a selection in one
    // survives while the next message arrives.
    const { log } = this.parts;
    const keep = new Set<Node>(want);
    for (const n of [...log.childNodes]) if (!keep.has(n)) n.remove();
    let at = log.firstChild;
    for (const n of want) {
      if (n === at) at = at.nextSibling;
      else log.insertBefore(n, at);
    }
  }

  private draw(item: ChatItem): HTMLElement {
    const el = document.createElement(item.role === "thinking" ? "details" : "div");
    el.className = ["line", item.role, item.status].filter(Boolean).join(" ");
    el.dataset.role = item.role;
    if (item.tool) el.dataset.tool = item.tool;
    if (item.role === "thinking") el.append(make("summary", "", "thinking"));
    if (item.from) el.dataset.from = item.from; // a label, so it stays out of copied text
    if (item.node) {
      el.dataset.node = "";
      el.append(item.node);
      return el;
    }
    const text = item.text ?? "";
    if (item.result) {
      // A result that the user opened can be longer than the log. checkEnd
      // keeps the log at its top.
      el.append(...drawResult(text, item.result, { ...this.options(this.resultLines), load: item.loadResult, toggled: () => this.checkEnd() }));
    } else if (isMarkdown(item)) el.append(this.format(text, this.maxLines));
    else if (item.role === "thinking") el.append(make("div", "", text));
    else el.append(drawText(text, this.maxLines));
    if (item.note) el.append(make("span", "note", item.note));
    return el;
  }

  // expand opens the item that el is in.
  private expand(el: HTMLElement): void {
    const line = el.closest(".line");
    const item = [...this.drawn.values()].find((d) => d.el === line)?.item;
    if (!item) return;
    const text = item.text ?? "";
    this.viewer.show("Message", isMarkdown(item) ? this.format(text, Infinity) : drawText(text, Infinity));
  }

  private format(text: string, maxLines: number): HTMLElement {
    return drawMessage(text, this.options(maxLines));
  }

  private options(maxLines: number): MessageOptions {
    return { maxLines, files: this.files, pathLinks: this.pathLinks, dark: () => this.isDark(), changed: () => this.toEnd() };
  }

  // drawTheme picks the colors of code and diffs.
  private drawTheme(): void {
    const dark = this.isDark();
    for (const el of [this.parts.log, this.parts.ask, this.viewer.el]) el.classList.toggle("dark", dark);
  }

  // isDark reads the background that shows, since a page can set its own colors
  // whatever the system's theme is.
  private isDark(): boolean {
    const [r, g, b, a] = (getComputedStyle(this).backgroundColor.match(/[\d.]+/g) ?? []).map(Number);
    if (b === undefined || a === 0) return this.systemTheme.matches;
    return r! * 0.3 + g! * 0.6 + b * 0.1 < 128;
  }

  private drawAsk(): void {
    const { ask: box } = this.parts;
    const ask = this.current.ask;
    box.hidden = !ask;
    const key = ask ? JSON.stringify([ask.id, ask.message, ask.actions, ask.fields?.map((f) => [f.name, f.title])]) : "";
    if (key !== this.askKey) {
      this.askKey = key;
      box.replaceChildren();
      if (ask) {
        const fields = make("div", "fields", "");
        for (const f of ask.fields ?? []) {
          const label = document.createElement("label");
          const check = document.createElement("input");
          check.type = "checkbox";
          check.addEventListener("change", () => this.send("chat-field", { id: ask.id, name: f.name, value: check.checked }));
          label.append(check, ` ${f.title}`);
          fields.append(label);
        }
        const row = make("div", "buttons", "");
        for (const a of ask.actions) {
          const b = make("button", a.primary ? "primary" : "", a.label) as HTMLButtonElement;
          b.type = "button";
          b.addEventListener("click", () => this.send("chat-ask", { id: ask.id, action: a.action }));
          row.append(b);
        }
        box.append(drawQuestion(ask.message), fields, row);
      }
    }
    box.querySelectorAll<HTMLInputElement>(".fields input").forEach((c, i) => (c.checked = !!ask?.fields?.[i]?.value));
  }

  private clicked(e: MouseEvent): void {
    const at = e.composedPath().find((n): n is HTMLElement => n instanceof HTMLElement && n.matches("a, .copy, .stop, .dismiss, .diagram, .picture, .expand"));
    if (!at || at.getRootNode() !== this.root || at.closest("[data-node]")) return; // the page's own
    if (at.matches(".stop")) this.send("chat-stop");
    else if (at.matches(".dismiss")) this.send("chat-dismiss");
    else if (at.matches(".expand")) this.expand(at);
    else if (at.matches(".diagram")) this.viewer.showImage(at.querySelector("img")!, at.matches(".dark"));
    else if (at.matches(".picture")) this.viewer.showImage(at.querySelector("img")!, this.isDark(), "Image");
    else if (at.matches(".copy")) {
      void copyText(blockSource(at), at.closest("dialog") ?? this.root).then((ok) => {
        at.textContent = ok ? "Copied" : "Copy failed";
        setTimeout(() => (at.textContent = "Copy"), 2000);
      });
    } else if (at.closest(".md")) {
      const path = at.dataset.path;
      const open = this.send("chat-link", { href: path ?? at.getAttribute("href") ?? "", path: path !== undefined });
      if (!open || path !== undefined) e.preventDefault();
    }
  }
}

// findParts runs before the log has any of the page's own elements, which can
// have the same class names.
function findParts(root: ShadowRoot) {
  const q = <T extends HTMLElement>(sel: string) => root.querySelector<T>(sel)!;
  return {
    log: q(".log"),
    ask: q(".ask"),
    notice: q(".notice"),
    noticeText: q(".notice span"),
    dismiss: q(".dismiss"),
    error: q(".error"),
    form: q<HTMLFormElement>("form"),
    input: q<HTMLTextAreaElement>("textarea"),
    stop: q(".stop"),
    submit: q<HTMLButtonElement>("button[type=submit]"),
  };
}

const isMarkdown = (item: ChatItem) => item.markdown ?? item.role === "assistant";

// plain updates the element of a line that has no item, and drops it when the
// line has no text.
function plain(el: HTMLElement | null, text: string | undefined, className: string): HTMLElement | null {
  if (!text) return null;
  el ??= make("div", `line ${className}`, "");
  if (el.textContent !== text) el.textContent = text;
  return el;
}

function same(a: ChatItem, b: ChatItem): boolean {
  if (a === b) return true;
  const keys = new Set([...Object.keys(a), ...Object.keys(b)]) as Set<keyof ChatItem>;
  return [...keys].every((k) => a[k] === b[k]);
}

const TEMPLATE = `
<style>
  /* The --cv- names are private. A page that has a --bg of its own can set
     --chakra-bg from it. */
  :host {
    --cv-bg: var(--chakra-bg, #fff); --cv-fg: var(--chakra-fg, #1d1d1f); --cv-muted: var(--chakra-muted, #6e6e73);
    --cv-user: var(--chakra-user, #e8f0fe); --cv-panel: var(--chakra-panel, #f5f5f7); --cv-border: var(--chakra-border, #d2d2d7);
    --cv-accent: var(--chakra-accent, #0b57d0); --cv-error: var(--chakra-error, #b3261e);
    display: flex; flex-direction: column; height: 100%; min-height: 0; box-sizing: border-box;
    font: 14px/1.5 system-ui, sans-serif; color: var(--cv-fg); background: var(--cv-bg);
  }
  @media (prefers-color-scheme: dark) {
    :host {
      --cv-bg: var(--chakra-bg, #1c1c1e); --cv-fg: var(--chakra-fg, #f2f2f7); --cv-muted: var(--chakra-muted, #a1a1a6);
      --cv-user: var(--chakra-user, #233a5e); --cv-panel: var(--chakra-panel, #2c2c2e); --cv-border: var(--chakra-border, #3a3a3c);
      --cv-accent: var(--chakra-accent, #8ab4f8); --cv-error: var(--chakra-error, #f2b8b5);
    }
  }
  [hidden] { display: none !important; }
  * { box-sizing: border-box; }
  .log { flex: 1; min-height: 0; overflow-y: auto; padding: 12px; display: flex; flex-direction: column; gap: 10px; }
  .line { flex: none; max-width: 46rem; white-space: pre-wrap; overflow-wrap: anywhere; }
  .user { align-self: flex-end; background: var(--cv-user); padding: 6px 10px; border-radius: 10px; max-width: min(85%, 46rem); }
  .system, .tool, .thinking, .note, .line[data-from]::before { color: var(--cv-muted); font-size: 12px; }
  .line[data-from]::before { content: attr(data-from); display: block; }
  .note { display: block; font-style: italic; }
  .tool:not(:has(> .result-head))::before, .tool > .result-head::before { content: "⚙ "; white-space: pre; }
  .result-head { display: flex; align-items: center; }
  .result-title { min-width: 0; }
  .result-title.closed { cursor: pointer; }
  .result-buttons { flex: none; display: flex; margin-left: auto; padding-left: 8px; }
  .icon { display: flex; padding: 4px; border: 0; color: var(--cv-muted); }
  .icon:hover, .icon[aria-pressed=true] { color: var(--cv-accent); }
  .icon svg { width: 14px; height: 14px; fill: none; stroke: currentColor; stroke-width: 1.6; stroke-linecap: round; stroke-linejoin: round; }
  .result { margin-top: 2px; padding: 6px 10px; border: 1px solid var(--cv-border); border-radius: 8px; background: var(--cv-panel); color: var(--cv-fg);
    display: flex; flex-direction: column; gap: 8px; }
  .result > * { flex: none; max-width: 100%; }
  .result.full { max-height: min(70vh, max(10rem, calc(var(--cv-log, 100vh) * .7))); overflow-y: auto; overscroll-behavior: contain; }
  .error .result, .denied .result { color: var(--cv-error); }
  .result pre { margin: 0; font: 12px/1.5 ui-monospace, SFMono-Regular, Menlo, monospace; white-space: pre-wrap; overflow-wrap: anywhere; }
  .result pre code { font: inherit; }
  .result .md { font-size: 13px; }
  .result .code { background: var(--cv-bg); }
  .about { color: var(--cv-muted); }
  .picture.loading { width: 8em; height: 8em; background: var(--cv-panel); }
  .picture.loading img { width: 100%; height: 100%; }
  .picture { display: block; padding: 0; border: 0; border-radius: 0; cursor: zoom-in; max-width: 100%; }
  .picture img { display: block; max-width: 100%; max-height: 240px; }
  .result.full .picture img { max-height: none; }
  .tool.error, .tool.denied { color: var(--cv-error); }
  .card, .prompt { white-space: normal; }
  .prompt { padding: 8px 10px; border: 1px solid var(--cv-accent); border-radius: 8px; }
  .prompt p { margin: 0 0 6px; }

  .md { white-space: normal; }
  .md > :first-child { margin-top: 0; }
  .md > :last-child { margin-bottom: 0; }
  .md p, .md ul, .md ol, .md blockquote, .md .code, .md .table { margin: 8px 0; }
  .md h1, .md h2, .md h3, .md h4, .md h5, .md h6 { margin: 16px 0 6px; line-height: 1.3; font-size: 14px; }
  .md h1 { font-size: 19px; } .md h2 { font-size: 17px; } .md h3 { font-size: 15px; }
  .md ul, .md ol { padding-left: 22px; }
  .md li > ul, .md li > ol { margin: 2px 0; }
  .md li { margin: 2px 0; }
  .md li.task { list-style: none; margin-left: -20px; }
  .md a { color: var(--cv-accent); }
  .md code { font: 12.5px/1.5 ui-monospace, SFMono-Regular, Menlo, monospace; background: var(--cv-panel); padding: 1px 4px; border-radius: 4px; }
  .md blockquote { margin-left: 0; padding-left: 10px; border-left: 3px solid var(--cv-border); color: var(--cv-muted); }
  .md hr { border: 0; border-top: 1px solid var(--cv-border); margin: 12px 0; }
  .table { overflow-x: auto; overflow-wrap: normal; }
  .table table { border-collapse: collapse; }
  .table th, .table td { border: 1px solid var(--cv-border); padding: 4px 8px; text-align: left; vertical-align: top; min-width: 6em; }
  .table [data-align=center] { text-align: center; } .table [data-align=right] { text-align: right; }
  .code { border: 1px solid var(--cv-border); border-radius: 8px; background: var(--cv-panel); overflow: hidden; }
  .code pre { margin: 0; padding: 8px 10px; overflow-x: auto; white-space: pre; overflow-wrap: normal; }
  .code pre code { background: none; padding: 0; }
  .code-bar { display: flex; justify-content: space-between; align-items: center; padding: 2px 4px 2px 10px; color: var(--cv-muted); font-size: 12px; border-bottom: 1px solid var(--cv-border); }
  /* A diagram has the background it was drawn for, also after the theme changes. */
  .diagram { display: block; width: 100%; border: 0; border-radius: 0; cursor: zoom-in; padding: 10px; background: #fff; overflow-x: auto; }
  .diagram.dark { background: #1c1c1e; }
  .diagram img { display: block; margin: 0 auto; max-width: 100%; height: auto; }
  .viewer { width: 100vw; height: 100dvh; max-width: none; max-height: none; margin: 0; padding: 0; border: 0; color: var(--cv-fg); background: var(--cv-bg); }
  .viewer[open] { display: flex; flex-direction: column; }
  .viewer-bar { flex: none; display: flex; align-items: center; gap: 6px; padding: 8px 12px; border-bottom: 1px solid var(--cv-border); }
  .viewer-title { flex: 1; font-weight: 600; }
  .viewer-body { flex: 1; min-height: 0; overflow: auto; padding: 16px; }
  .viewer-stage { padding: 0; overflow: hidden; }
  .stage { height: 100%; overflow: hidden; touch-action: none; cursor: grab; background: #fff; }
  .stage.dark { background: #1c1c1e; }
  .stage img { display: block; max-width: none; transform-origin: 0 0; pointer-events: none; user-select: none; }
  .raw { white-space: pre-wrap; overflow-wrap: anywhere; }
  .expand { display: block; margin-top: 8px; font-size: 12px; white-space: normal; }
  .viewer .md, .viewer .raw { max-width: 60rem; margin: 0 auto; }
  .ask .diff { margin: 6px 0; padding: 6px 0; font: 12px/1.5 ui-monospace, monospace; border: 1px solid var(--cv-border); border-radius: 6px; overflow-x: auto; }
  .code .diff { padding: 8px 0; }
  .diff code { display: inline-block; min-width: 100%; }
  .diff .dl { display: block; padding: 0 10px; }
  .diff .add { background: #1a7f3722; } .diff .del { background: #cf222e1f; }
  .diff .hunk, .diff .meta { color: var(--cv-muted); }
  .log, .ask, .viewer { --hl-word: #8250df; --hl-text: #0a6640; --hl-value: #0550ae; --hl-name: #953800; }
  .dark { --hl-word: #d2a8ff; --hl-text: #7ee2a8; --hl-value: #79c0ff; --hl-name: #ffa657; }
  .hl-comment, .hl-quote, .hl-meta { color: var(--cv-muted); }
  .hl-keyword, .hl-tag, .hl-selector-tag { color: var(--hl-word); }
  .hl-string, .hl-regexp, .hl-addition { color: var(--hl-text); }
  .hl-number, .hl-literal, .hl-attr, .hl-attribute, .hl-variable, .hl-symbol { color: var(--hl-value); }
  .hl-title, .hl-name, .hl-type, .hl-built_in, .hl-section { color: var(--hl-name); }
  .block-error { padding: 4px 10px; border-top: 1px solid var(--cv-border); color: var(--cv-error); font-size: 12px; white-space: pre-wrap; }
  .copy { border: 0; padding: 2px 6px; font-size: 12px; color: inherit; }

  .ask { flex: 0 1 auto; min-height: 0; max-height: 75%; margin: 0 12px 8px; padding: 10px; border: 1px solid var(--cv-accent); border-radius: 8px;
    display: flex; flex-direction: column; gap: 8px; }
  .ask > * { flex: none; }
  .ask > .ask-msg { flex: 0 1 auto; min-height: 0; overflow-y: auto; font-weight: 500; white-space: pre-wrap; overflow-wrap: anywhere; }
  .fields { display: flex; flex-wrap: wrap; gap: 4px 16px; }
  .fields:empty { display: none; }
  .fields label { cursor: pointer; }
  .buttons { display: flex; flex-wrap: wrap; gap: 6px; }
  .notice { display: flex; align-items: center; gap: 6px; color: var(--cv-muted); font-size: 12px; padding: 0 12px 4px; }
  .dismiss { border: 0; padding: 0 4px; color: inherit; }
  .error[role=alert] { flex: none; color: var(--cv-error); font-size: 12px; padding: 0 12px 6px; overflow-wrap: anywhere; }
  form { flex: none; display: flex; align-items: flex-end; gap: 6px; padding: 8px; border-top: 1px solid var(--cv-border); }
  textarea { flex: 1; min-width: 0; resize: none; font: inherit; color: inherit; background: transparent;
    border: 1px solid var(--cv-border); border-radius: 6px; padding: 6px 8px; min-height: 2.4em; }
  button { font: inherit; border: 1px solid var(--cv-border); border-radius: 6px; background: transparent; color: inherit; padding: 5px 12px; cursor: pointer; }
  button[type=submit], button.primary { background: var(--cv-accent); border-color: var(--cv-accent); color: var(--cv-bg); }
  button:disabled { opacity: .45; cursor: default; }
  /* A phone zooms in on an input box whose text is smaller than this. */
  @media (pointer: coarse) { textarea { font-size: 16px; } .icon { padding: 9px; } .icon svg { width: 16px; height: 16px; } }
</style>
<slot name="header"></slot>
<div class="log" role="log" aria-live="polite"></div>
<div class="ask" role="dialog" aria-label="the agent is asking" hidden></div>
<div class="notice" role="status" hidden><span></span><button type="button" class="dismiss" aria-label="Dismiss">✕</button></div>
<slot name="above-input"></slot>
<div class="error" role="alert" hidden></div>
<form>
  <textarea rows="1" aria-label="message"></textarea>
  <button type="button" class="stop" aria-label="Stop the turn" title="Stop the turn">■</button>
  <button type="submit">Send</button>
</form>
`;

declare global {
  interface HTMLElementTagNameMap {
    "chakra-chat-view": ChakraChatView;
  }
}

if (!customElements.get("chakra-chat-view")) customElements.define("chakra-chat-view", ChakraChatView);
