// This file loads Mermaid, and only mermaid.ts imports it, on first use.
import mermaid from "@mermaid-js/mermaid-base";

// Each type of diagram loads when a message first has one. To add a type, add
// its package and its line here.
const registered = mermaid.registerPlugins([
  { id: "flowchart", loader: () => import("@mermaid-js/diagram-flowchart") },
  { id: "sequence", loader: () => import("@mermaid-js/diagram-sequence") },
  { id: "class", loader: () => import("@mermaid-js/diagram-class") },
  { id: "state", loader: () => import("@mermaid-js/diagram-state") },
  { id: "er", loader: () => import("@mermaid-js/diagram-er") },
  { id: "gantt", loader: () => import("@mermaid-js/diagram-gantt") },
  { id: "pie", loader: () => import("@mermaid-js/diagram-pie") },
]);

let count = 0;

// renderSvg returns a diagram as SVG text. The text is not safe to put in the
// page. Even with securityLevel strict, it can name an image on another
// server.
export async function renderSvg(source: string, dark: boolean): Promise<string> {
  await registered;
  mermaid.initialize({ startOnLoad: false, securityLevel: "strict", theme: dark ? "dark" : "default", fontFamily: "system-ui, sans-serif" });
  const { svg } = await mermaid.render(`chakra-diagram-${count++}`, source);
  return svg;
}
