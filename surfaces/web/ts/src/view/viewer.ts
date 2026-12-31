import { make } from "./message.js";
import { fit, zoomAt, type PanZoom } from "./panzoom.js";

// Viewer is the full-screen view of a picture or a long message. It drops what
// it showed when it closes.
export class Viewer {
  readonly el = document.createElement("dialog");
  private bar = make("div", "viewer-bar", "");
  private body = make("div", "viewer-body", "");

  constructor() {
    this.el.className = "viewer";
    this.el.append(this.bar, this.body);
    this.el.addEventListener("close", () => {
      this.body.replaceChildren();
      this.bar.replaceChildren();
    });
  }

  // show opens the view on content. The page behind it stops responding until
  // Close or Escape.
  show(title: string, content: Node, buttons: HTMLElement[] = []): void {
    this.el.setAttribute("aria-label", title);
    this.bar.replaceChildren(make("span", "viewer-title", title), ...buttons, button("Close", "✕", () => this.el.close()));
    this.body.className = "viewer-body";
    this.body.replaceChildren(content);
    if (!this.el.open) this.el.showModal();
    this.body.scrollTop = 0;
  }

  // showImage opens the view on a copy of img. A drag moves it. The wheel, the
  // buttons and two fingers zoom.
  showImage(img: HTMLImageElement, dark: boolean, title = "Diagram"): void {
    const pic = img.cloneNode() as HTMLImageElement;
    const [width, height] = [img.width || img.naturalWidth, img.height || img.naturalHeight].map(Number) as [number, number];
    const size = { width: Number(img.getAttribute("width")) || width || 300, height: Number(img.getAttribute("height")) || height || 150 };
    const stage = make("div", dark ? "stage dark" : "stage", "");
    stage.append(pic);
    let at: PanZoom = { scale: 1, x: 0, y: 0 };
    const move = (next: PanZoom) => {
      at = next;
      // A new size keeps an SVG sharp. A CSS scale can blur it.
      pic.style.width = `${size.width * at.scale}px`;
      pic.style.height = `${size.height * at.scale}px`;
      pic.style.translate = `${at.x}px ${at.y}px`;
    };
    const reset = () => move(fit(size.width, size.height, stage.clientWidth, stage.clientHeight));
    const zoom = (factor: number) => move(zoomAt(at, factor, stage.clientWidth / 2, stage.clientHeight / 2));
    this.show(title, stage, [
      button("Zoom out", "−", () => zoom(1 / 1.25)),
      button("Reset the view", "⟲", reset),
      button("Zoom in", "+", () => zoom(1.25)),
    ]);
    this.body.classList.add("viewer-stage");
    reset();

    stage.addEventListener(
      "wheel",
      (e) => {
        e.preventDefault();
        const box = stage.getBoundingClientRect();
        move(zoomAt(at, Math.exp(-e.deltaY / 400), e.clientX - box.left, e.clientY - box.top));
      },
      { passive: false },
    );
    const fingers = new Map<number, { x: number; y: number }>();
    // spread is the middle of the pointers that are down, and how far apart
    // they are.
    const spread = () => {
      const [a, b = a] = [...fingers.values()] as [{ x: number; y: number }, { x: number; y: number }?];
      return { x: (a.x + b!.x) / 2, y: (a.y + b!.y) / 2, gap: Math.hypot(a.x - b!.x, a.y - b!.y) };
    };
    stage.addEventListener("pointerdown", (e) => {
      if (e.button !== 0) return;
      stage.setPointerCapture(e.pointerId);
      fingers.set(e.pointerId, { x: e.clientX, y: e.clientY });
    });
    stage.addEventListener("pointermove", (e) => {
      if (!fingers.has(e.pointerId)) return;
      const before = spread();
      fingers.set(e.pointerId, { x: e.clientX, y: e.clientY });
      const now = spread();
      const box = stage.getBoundingClientRect();
      const moved = { ...at, x: at.x + now.x - before.x, y: at.y + now.y - before.y };
      move(before.gap && now.gap ? zoomAt(moved, now.gap / before.gap, now.x - box.left, now.y - box.top) : moved);
    });
    for (const end of ["pointerup", "pointercancel"] as const) stage.addEventListener(end, (e) => fingers.delete(e.pointerId));
  }
}

function button(label: string, text: string, act: () => void): HTMLElement {
  const b = make("button", "", text) as HTMLButtonElement;
  b.type = "button";
  b.title = label;
  b.setAttribute("aria-label", label);
  b.addEventListener("click", act);
  return b;
}
