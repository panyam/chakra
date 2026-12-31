import { registerBlock, type Block } from "./blocks.js";

// draw shows a diagram as an image. A browser runs no script inside an image
// and loads nothing that it names, so a diagram can't send a request to
// another server. The cost is that its text can't be selected.
async function draw({ text, dark }: Block): Promise<Node> {
  const { renderSvg } = await import("./mermaid-lib.js");
  const svg = await renderSvg(text, dark);
  const img = new Image();
  img.alt = "diagram";
  img.src = `data:image/svg+xml;charset=utf-8,${encodeURIComponent(svg)}`;
  await img.decode();
  // An SVG with no size of its own gets one from its view box.
  const [, , width, height] = (/viewBox="([^"]+)"/.exec(svg)?.[1] ?? "").split(/[\s,]+/).map(Number);
  if (width && height) {
    img.width = Math.ceil(width);
    img.height = Math.ceil(height);
  }
  const box = document.createElement("button");
  box.type = "button";
  box.className = dark ? "diagram dark" : "diagram";
  box.title = "Open full screen";
  box.setAttribute("aria-label", "Open the diagram full screen");
  box.append(img);
  return box;
}

registerBlock("mermaid", { draw, whole: true });
