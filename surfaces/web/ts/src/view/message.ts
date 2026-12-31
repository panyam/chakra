import { blockType } from "./blocks.js";
import { diffElement } from "./diff.js";
import { markdownStart, mdNodes, textHeight, textStart, type MarkdownOptions } from "./markdown.js";

// Files says where the files are that a result has only a hash of. url is a
// file's address. load, when set, turns that into a URL that the page can show,
// for a server that wants a token.
export interface Files {
  url(hash: string, type: string): string;
  load?(url: string): Promise<string>;
}

export interface MessageOptions extends MarkdownOptions {
  // maxLines is about how many lines show before the message is cut.
  maxLines: number;
  // dark is asked when a block is drawn, since the view may not be on the
  // page yet when the message arrives.
  dark: () => boolean;
  // files says where a result's stored files are.
  files?: Files;
  // changed is called after a block is drawn, which can change its height.
  changed: () => void;
}

// sources holds each block's whole text, for its Copy button.
const sources = new WeakMap<Element, string>();

// blockSource is the text of the block around el.
export function blockSource(el: Element): string {
  const box = el.closest(".code");
  return (box && sources.get(box)) ?? "";
}

// drawMessage returns text's markdown as elements, or the text itself if it
// can't be read. Its blocks are drawn after it returns.
export function drawMessage(text: string, opts: MessageOptions): HTMLElement {
  const { el, more } = drawMarkdown(text, opts);
  if (more) el.append(expandButton(text));
  return el;
}

// drawMarkdown is drawMessage without the Expand button. more is true when it
// shows only the start.
export function drawMarkdown(text: string, opts: MessageOptions): { el: HTMLElement; more: boolean } {
  const body = make("div", "md", "");
  const pres: [HTMLElement, string][] = [];
  let more = false;
  try {
    const start = markdownStart(text, opts.maxLines, opts, (lang) => !!blockType(lang)?.whole);
    more = start.more;
    body.append(...mdNodes(start.tree, (e, n) => n.source !== undefined && pres.push([e, n.source])));
  } catch {
    more = textHeight(text) > opts.maxLines * 1.25;
    return { el: make("div", "raw", more ? textStart(text, opts.maxLines) : text), more };
  }
  for (const table of body.querySelectorAll("table")) wrap(table, "table");
  for (const [pre, source] of pres) drawBlock(pre, source, opts);
  return { el: body, more };
}

// drawText returns text as it is, cut like a message.
export function drawText(text: string, maxLines: number): HTMLElement {
  if (textHeight(text) <= maxLines * 1.25) return make("div", "raw", text);
  const body = make("div", "raw", textStart(text, maxLines));
  body.append(expandButton(text));
  return body;
}

// drawQuestion returns a question's text, with its diffs colored. The host
// marks a diff with a fence and indents its lines. A question shows whole,
// since the user decides on all of it.
export function drawQuestion(text: string): HTMLElement {
  const box = make("div", "ask-msg", "");
  // The odd parts are the diffs.
  text.split(/^```diff\n([\s\S]*?)\n```(?:\n|$)/m).forEach((part, i) => {
    if (i % 2) box.append(diffElement(part.replace(/^ {2}/gm, "")));
    else if (part) box.append(part);
  });
  return box;
}

function expandButton(text: string): HTMLElement {
  const b = make("button", "expand", `Expand (${text.trimEnd().split("\n").length} lines)`) as HTMLButtonElement;
  b.type = "button";
  return b;
}

function drawBlock(pre: HTMLElement, source: string, opts: MessageOptions): void {
  const lang = pre.dataset.lang ?? "";
  const text = pre.textContent ?? "";
  const bar = make("div", "code-bar", "");
  const copy = make("button", "copy", "Copy") as HTMLButtonElement;
  copy.type = "button";
  bar.append(make("span", "", lang), copy);
  const box = wrap(pre, "code");
  box.prepend(bar);
  sources.set(box, source);

  const type = blockType(lang);
  if (!type) return;
  void nextFrame()
    .then(() => type.draw({ lang, text, dark: opts.dark() }))
    .then((node) => node && pre.replaceWith(node))
    .catch((e) => box.append(make("div", "block-error", `This ${lang} block can't be drawn: ${e instanceof Error ? e.message : e}`)))
    .then(opts.changed);
}

const nextFrame = () => new Promise((resolve) => requestAnimationFrame(resolve));

export function make(tag: string, className: string, text: string): HTMLElement {
  const el = document.createElement(tag);
  if (className) el.className = className;
  el.textContent = text;
  return el;
}

function wrap(el: HTMLElement, className: string): HTMLElement {
  const box = make("div", className, "");
  el.replaceWith(box);
  box.append(el);
  return box;
}
