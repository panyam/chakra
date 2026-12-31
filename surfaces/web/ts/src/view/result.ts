import { contentParts, drawPart, rawText, reason, type ChatResult } from "./content.js";
import { make, type MessageOptions } from "./message.js";

export interface ResultOptions extends MessageOptions {
  // load gets the whole result, when the one at hand is only its start.
  load?: () => Promise<ChatResult>;
  // toggled is called after the user changes the size.
  toggled: () => void;
}

// Icons are paths in a 16 by 16 box.
const icons = {
  expand: "M4.5 5.5 8 2l3.5 3.5M4.5 10.5 8 14l3.5-3.5",
  shorten: "M4.5 2 8 5.5 11.5 2M4.5 14 8 10.5 11.5 14",
  minimize: "M3 8h10",
  show: "M4 6l4 4 4-4",
  raw: "M5.5 4.5 2 8l3.5 3.5M10.5 4.5 14 8l-3.5 3.5",
};

// drawResult returns a tool's line, title, with what the tool returned under
// it. The result starts as a preview of opts.maxLines lines. Expand shows all of
// it in a box that scrolls, and Minimize leaves only the line.
export function drawResult(title: string, first: ChatResult, opts: ResultOptions): HTMLElement[] {
  let size: "min" | "preview" | "full" = "preview";
  let raw = false;
  let { load } = opts;
  let failed = "";
  let parts = contentParts(first);
  const label = make("span", "result-title", title);
  const buttons = make("span", "result-buttons", "");
  const head = make("div", "result-head", "");
  head.append(label, buttons);
  const body = make("div", "result", "");

  const button = (icon: keyof typeof icons, name: string, act: () => unknown) => {
    const b = make("button", "icon", "") as HTMLButtonElement;
    b.type = "button";
    b.title = name;
    b.setAttribute("aria-label", name);
    b.append(svg(icons[icon]));
    b.addEventListener("click", () => void act());
    return b;
  };
  const go = (to: typeof size) => {
    size = to;
    draw();
    opts.toggled();
  };
  const expand = async (b: HTMLButtonElement) => {
    if (load) {
      b.disabled = true;
      try {
        parts = contentParts(await load());
        load = undefined;
        failed = "";
      } catch (e) {
        failed = `The full result can't be loaded: ${reason(e)}`;
        go("preview");
        return;
      }
    }
    go("full");
  };

  const draw = () => {
    const root = buttons.getRootNode() as Document | ShadowRoot;
    const focused = !!root.activeElement && buttons.contains(root.activeElement);
    body.replaceChildren();
    body.hidden = size === "min";
    body.classList.toggle("full", size === "full");
    label.classList.toggle("closed", size === "min");
    let more = !!load;
    if (size !== "min") {
      let lines = size === "full" ? Infinity : opts.maxLines;
      for (const p of parts) {
        if (lines <= 0) {
          more = true;
          break;
        }
        const d = drawPart(p, raw, { ...opts, maxLines: lines });
        body.append(d.el);
        more ||= d.more;
        lines -= d.lines;
      }
      if (failed) body.append(make("div", "block-error", failed));
    }
    const list: HTMLButtonElement[] = [];
    if (size === "min") list.push(button("show", "Show the result", () => go("preview")));
    else {
      if (parts.some((p) => rawText(p) !== undefined)) {
        const b = button("raw", "Raw text", () => {
          raw = !raw;
          draw();
          opts.toggled();
        });
        b.setAttribute("aria-pressed", String(raw));
        list.push(b);
      }
      if (size === "full") list.push(button("shorten", "Shorten", () => go("preview")));
      else if (more) {
        const b: HTMLButtonElement = button("expand", "Expand", () => expand(b));
        list.push(b);
      }
      list.push(button("minimize", "Minimize", () => go("min")));
    }
    buttons.replaceChildren(...list);
    // The button that was pressed is gone, and a keyboard stays where it was.
    if (focused) (list.at(-2) ?? list[0])?.focus();
  };
  label.addEventListener("click", () => size === "min" && go("preview"));
  if (!parts.length && !load) return [make("div", "result-head", title)];
  draw();
  return [head, body];
}

function svg(path: string): SVGElement {
  const ns = "http://www.w3.org/2000/svg";
  const el = document.createElementNS(ns, "svg");
  el.setAttribute("viewBox", "0 0 16 16");
  el.setAttribute("aria-hidden", "true");
  const p = document.createElementNS(ns, "path");
  p.setAttribute("d", path);
  el.append(p);
  return el;
}
