import { blockType } from "./blocks.js";
import { mdNodes, textHeight, textStart, webLink } from "./markdown.js";
import { drawMarkdown, make, type MessageOptions } from "./message.js";

// StoredFile names a file by its hash. size is in bytes.
export interface StoredFile {
  hash?: string;
  size?: string | number;
}

// ToolContent is one item of a tool's result, with MCP's names. type is text,
// image, audio, resource or resource_link.
export interface ToolContent {
  type?: string;
  text?: string;
  mimeType?: string;
  // data and blob are base64.
  data?: string;
  // stored is there in place of data or blob, for a file that the server keeps.
  // The view asks its files where that is.
  stored?: StoredFile;
  resource?: { uri?: string; mimeType?: string; text?: string; blob?: string; stored?: StoredFile };
  uri?: string;
  name?: string;
  title?: string;
  description?: string;
}

// ChatResult is what a tool returned. An MCP CallToolResult fits it.
export interface ChatResult {
  content?: ToolContent[];
  // structuredContent shows when content has no text.
  structuredContent?: unknown;
}

// ContentPart is one item of a result, as a content type draws it.
export interface ContentPart {
  // type is the MIME type in lower case, without parameters. It is
  // "resource_link" for a link to a resource, and "" when the tool gave none.
  type: string;
  // text is set for text. The rest has data, in base64, or url, where the page
  // can load the bytes.
  text?: string;
  data?: string;
  url?: string;
  // stored is the file behind url.
  stored?: StoredFile;
  uri?: string;
  name?: string;
}

export interface ContentContext {
  // dark is true when the view has a dark background.
  dark: boolean;
  // maxLines is about how many lines to show. It is Infinity when the user
  // expands the result.
  maxLines: number;
}

// ContentType draws one MIME type.
export interface ContentType {
  // draw returns the element to show, or null for the view's own way to show
  // this part. The view shows its own until draw finishes, and also when it
  // throws. A result can come from a file or a web page, so draw must not
  // trust it.
  draw(part: ContentPart, ctx: ContentContext): Node | null | Promise<Node | null>;
}

const types = new Map<string, ContentType>();

// registerContent sets how tool results of a MIME type, such as text/csv, are
// drawn in every chat view on the page. It replaces an earlier one for the
// same type, and the view's own. Call it before such a result shows.
export function registerContent(type: string, draw: ContentType): void {
  types.set(mime(type), draw);
}

const mime = (type = "") => type.split(";", 1)[0]!.trim().toLowerCase();

// contentParts reads a result. Structured content counts only when there is no
// text, since most tools put the same thing in both. The model reads a result
// by the same rule.
export function contentParts(r: ChatResult): ContentPart[] {
  const parts = (r.content ?? []).flatMap((c): ContentPart[] => {
    const name = c.title || c.name;
    switch (c.type) {
      case "text": {
        if (!c.text) return [];
        return [{ type: mime(c.mimeType) || (isJson(c.text) ? "application/json" : ""), text: c.text }];
      }
      case "resource": {
        const { uri, mimeType, text, blob, stored } = c.resource ?? {};
        if (text) return [{ type: mime(mimeType) || (isJson(text) ? "application/json" : ""), text, uri }];
        if (stored) return [{ type: mime(mimeType), stored, uri }];
        return blob ? [{ type: mime(mimeType), data: blob, uri }] : [];
      }
      case "resource_link":
        return [{ type: "resource_link", uri: c.uri, name, text: c.description }];
      default:
        if (c.stored) return [{ type: mime(c.mimeType) || c.type || "", stored: c.stored, name }];
        return [{ type: mime(c.mimeType) || c.type || "", data: c.data ?? "", name }];
    }
  });
  if (r.structuredContent !== undefined && !parts.some((p) => p.text !== undefined)) {
    parts.push({ type: "application/json", text: JSON.stringify(r.structuredContent) });
  }
  return parts;
}

// A longer text takes noticeable time to parse, and shows as it is.
const tooLong = 1_000_000;

// isJson is true for a whole object or list. A bare number or string is more
// likely to be plain text.
function isJson(text: string): boolean {
  if (text.length > tooLong || !/^\s*[[{]/.test(text)) return false;
  try {
    JSON.parse(text);
    return true;
  } catch {
    return false;
  }
}

// indentJson lays out JSON over several lines. It moves only the space between
// tokens, so a number too long for JavaScript keeps its digits.
export function indentJson(text: string): string {
  const tokens = text.match(/"[^"\\]*(?:\\.[^"\\]*)*"|[{}[\],:]|[^\s{}[\],:"]+/g) ?? [];
  let depth = 0;
  let out = "";
  const line = () => "\n" + "  ".repeat(depth);
  tokens.forEach((t, i) => {
    const empty = /[[{]/.test(tokens[i - 1] ?? "") && (tokens[i - 1] ?? "").length === 1;
    if (t === "{" || t === "[") {
      depth++;
      out += t + (/^[\]}]$/.test(tokens[i + 1] ?? "") ? "" : line());
    } else if (t === "}" || t === "]") {
      depth--;
      out += (empty ? "" : line()) + t;
    } else if (t === ",") out += t + line();
    else out += t === ":" ? ": " : t;
  });
  return out;
}

// languages has the block language of each MIME type that is code. HTML isn't
// here, and shows as plain text.
const languages: Record<string, string> = {
  "text/x-diff": "diff", "text/x-patch": "diff", "application/x-patch": "diff",
  "text/css": "css", "text/x-go": "go", "text/x-java": "java", "text/x-rust": "rust", "text/x-c": "c", "text/x-c++": "cpp",
  "text/javascript": "js", "application/javascript": "js", "text/typescript": "ts", "application/typescript": "ts", "text/x-typescript": "ts",
  "text/x-python": "python", "application/x-python": "python", "text/x-sh": "sh", "application/x-sh": "sh", "text/x-shellscript": "sh",
  "application/sql": "sql", "text/x-sql": "sql", "application/yaml": "yaml", "application/x-yaml": "yaml", "text/yaml": "yaml", "text/x-yaml": "yaml",
  "application/xml": "xml", "text/xml": "xml",
};

const isJsonType = (type: string) => /^(application|text)\/json$|\+json$/.test(type);
const isMarkdownType = (type: string) => /^text\/(x-)?markdown$/.test(type);
// language is the block language of a type that is code, or "".
export const language = (type: string) => (isJsonType(type) ? "json" : (languages[type] ?? (type.endsWith("+xml") ? "xml" : "")));

// pictures are the types that show in an <img>, which runs no script and loads
// nothing else, also for an SVG.
const pictures = /^image\/(png|jpeg|gif|webp|avif|bmp|svg\+xml)$/;

function pictureUrl(p: ContentPart): string {
  if (!pictures.test(p.type)) return "";
  if (p.url) return p.url;
  if (p.data) return `data:${p.type};base64,${p.data}`;
  return p.type === "image/svg+xml" && p.text ? `data:image/svg+xml,${encodeURIComponent(p.text)}` : "";
}

// hasRaw is true when a part shows some other way than as its exact text.
export const hasRaw = (p: ContentPart) => (p.stored ? p.type === "image/svg+xml" : rawText(p) !== undefined);

// rawText is that exact text, or undefined when there is nothing else to see.
export function rawText(p: ContentPart): string | undefined {
  if (p.type === "resource_link") return undefined;
  if (p.type === "image/svg+xml" && p.data) {
    try {
      return new TextDecoder().decode(Uint8Array.from(atob(p.data), (c) => c.charCodeAt(0)));
    } catch {
      return undefined;
    }
  }
  const drawn = types.has(p.type) || isMarkdownType(p.type) || pictureUrl(p) || (language(p.type) && blockType(language(p.type)));
  return drawn ? p.text : undefined;
}

export interface Drawn {
  el: HTMLElement;
  // more is true when it shows only the start.
  more: boolean;
  // lines is about how many lines it takes.
  lines: number;
}

// drawPart shows a part in about maxLines lines.
export function drawPart(p: ContentPart, raw: boolean, opts: MessageOptions): Drawn {
  if (p.stored?.hash && opts.files) return drawStored(p, raw, opts);
  const source = raw ? rawText(p) : undefined;
  if (source !== undefined) return drawCode(source, "", opts);
  const drawn = drawOwn(p, opts);
  const custom = types.get(p.type);
  if (custom) {
    const own = drawn.el;
    void Promise.resolve()
      .then(() => custom.draw(p, { dark: opts.dark(), maxLines: opts.maxLines }))
      .then((node) => node && own.replaceChildren(node))
      .catch((e) => own.append(make("div", "block-error", `This ${p.type} result can't be drawn: ${reason(e)}`)))
      .then(opts.changed);
  }
  return drawn;
}

// drawStored draws a part whose bytes the server has. A picture loads when it
// scrolls into view, and another file when the user asks for it.
function drawStored(p: ContentPart, raw: boolean, opts: MessageOptions): Drawn {
  const files = opts.files!;
  const at = files.url(p.stored!.hash!, p.type);
  const drawAt = (url: string) => drawPart({ ...p, url }, raw, { ...opts, files: undefined });
  const isPicture = pictures.test(p.type);
  if (!isPicture && !types.has(p.type)) return drawDownload(p, at, opts);
  const svgText = raw && p.type === "image/svg+xml";
  if (!files.load && !svgText) return drawAt(at);
  // The box is there first, and fills in later.
  const el = make("div", "", "");
  void (async () => (files.load ? files.load(at) : at))()
    .then(async (url) => el.replaceChildren(svgText ? drawCode(await (await fetch(url)).text(), "", opts).el : drawAt(url).el))
    .catch((e) => el.replaceChildren(make("div", "about", `${about(p)}: it can't be loaded: ${reason(e)}`)))
    .then(opts.changed);
  return { el, more: false, lines: pictureLines };
}

// drawDownload shows what a file is, with a link that downloads it.
function drawDownload(p: ContentPart, at: string, opts: MessageOptions): Drawn {
  const el = make("div", "about", `${about(p)} · `);
  const link = make("a", "", "Download") as HTMLAnchorElement;
  link.href = at;
  link.download = "";
  const { load } = opts.files!;
  if (load) {
    link.addEventListener("click", (e) => {
      e.preventDefault();
      e.stopPropagation();
      load(at).then(
        (url) => Object.assign(document.createElement("a"), { href: url, download: p.name || p.uri?.split("/").pop() || "file" }).click(),
        (err) => link.replaceWith(`it can't be loaded: ${reason(err)}`),
      );
    });
  }
  el.append(link);
  return { el, more: false, lines: 1 };
}

function drawOwn(p: ContentPart, opts: MessageOptions): Drawn {
  const url = pictureUrl(p);
  if (url) return drawPicture(p, url, opts);
  if (p.type === "resource_link") {
    const el = make("div", "md", "");
    const label = p.name || p.uri || "resource";
    el.append(...mdNodes(webLink(p.uri ?? "", [label]) ?? [p.uri && p.uri !== label ? `${label} (${p.uri})` : label]));
    if (p.text) el.append(make("div", "about", p.text));
    return { el, more: false, lines: 1 };
  }
  if (p.text === undefined) return { el: make("div", "about", about(p)), more: false, lines: 1 };
  const drawn = isMarkdownType(p.type) ? { ...drawMarkdown(p.text, opts), lines: Math.min(textHeight(p.text), opts.maxLines) } : drawCode(isJsonType(p.type) ? tidy(p.text) : p.text, language(p.type), opts);
  if (!p.uri) return drawn;
  const el = make("div", "", "");
  el.append(make("div", "about", p.uri), drawn.el);
  return { ...drawn, el };
}

const tidy = (text: string) => (isJson(text) ? indentJson(text) : text);

function drawCode(text: string, lang: string, opts: MessageOptions): Drawn {
  const height = textHeight(text);
  const more = height > opts.maxLines * 1.25;
  const shown = more ? textStart(text, opts.maxLines) : text;
  const el = make("div", "text", "");
  const pre = make("pre", "", shown);
  el.append(pre);
  const type = lang ? blockType(lang) : undefined;
  if (type) {
    void Promise.resolve()
      .then(() => type.draw({ lang, text: shown, dark: opts.dark() }))
      .then((node) => node && pre.replaceWith(node))
      .catch(() => {}) // the plain text stays
      .then(opts.changed);
  }
  return { el, more, lines: Math.min(height, opts.maxLines) };
}

// pictureLines is about how many lines a picture takes.
const pictureLines = 10;

function drawPicture(p: ContentPart, url: string, opts: MessageOptions): Drawn {
  const el = make("div", "", "");
  const open = make("button", "picture", "") as HTMLButtonElement;
  open.type = "button";
  open.title = "Open the image full screen";
  open.setAttribute("aria-label", open.title);
  const img = document.createElement("img");
  img.alt = p.name || p.uri || "image";
  // A picture loads when it scrolls into view. Its box has a height before
  // that, so the text around it moves less.
  open.classList.add("loading");
  img.addEventListener("load", () => {
    open.classList.remove("loading");
    opts.changed();
  });
  img.addEventListener("error", () => {
    el.replaceChildren(make("div", "about", `${about(p)}: the browser can't show it`));
    opts.changed();
  });
  img.loading = "lazy";
  img.src = url;
  open.append(img);
  el.append(open);
  return { el, more: false, lines: pictureLines };
}

// about names a part that has no text to show.
function about(p: ContentPart): string {
  const bytes = p.stored ? Number(p.stored.size ?? 0) : Math.floor(((p.data ?? p.text ?? "").replace(/=+$/, "").length * 3) / 4);
  const size = bytes >= 1 << 20 ? `${(bytes / (1 << 20)).toFixed(1)} MB` : bytes >= 1024 ? `${Math.round(bytes / 1024)} KB` : `${bytes} B`;
  return [p.name || p.uri, p.type || "unknown type", size].filter(Boolean).join(" · ");
}

export const reason = (e: unknown) => (e instanceof Error ? e.message : String(e));
