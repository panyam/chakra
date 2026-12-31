import { blockType } from "./blocks.js";
import { markdownTree, mdNodes, type MarkdownOptions } from "./markdown.js";

export interface MessageOptions extends MarkdownOptions {
  // dark is asked when a block is drawn, since the view may not be on the
  // page yet when the message arrives.
  dark: () => boolean;
  // changed is called after a block is drawn, which can change its height.
  changed: () => void;
}

// sources holds each block's text, for its Copy button.
const sources = new WeakMap<Element, string>();

// blockSource is the text of the block around el.
export function blockSource(el: Element): string {
  const box = el.closest(".code");
  return (box && sources.get(box)) ?? "";
}

// drawMessage returns text's markdown as elements, or the text itself if it
// can't be read. Its blocks are drawn after it returns.
export function drawMessage(text: string, opts: MessageOptions): HTMLElement {
  const body = make("div", "md", "");
  try {
    body.append(...mdNodes(markdownTree(text, opts)));
  } catch {
    return make("div", "raw", text);
  }
  for (const table of body.querySelectorAll("table")) wrap(table, "table");
  for (const pre of body.querySelectorAll("pre")) drawBlock(pre, opts);
  return body;
}

function drawBlock(pre: HTMLElement, opts: MessageOptions): void {
  const lang = pre.dataset.lang ?? "";
  const text = pre.textContent ?? "";
  const bar = make("div", "code-bar", "");
  const copy = make("button", "copy", "Copy") as HTMLButtonElement;
  copy.type = "button";
  bar.append(make("span", "", lang), copy);
  const box = wrap(pre, "code");
  box.prepend(bar);
  sources.set(box, text);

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
