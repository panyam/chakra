import { Marked, type Token, type Tokens } from "marked";

// MdNode is one piece of a formatted message: text, or an element. Everything
// comes from this file's own list of tags and attributes, and no HTML string
// is ever parsed. So a message can't add a script, a style or a request.
export type MdNode = string | MdElement;

export interface MdElement {
  tag: string;
  attrs?: Record<string, string>;
  children: MdNode[];
  // source is a code block's whole text. children have only its first lines
  // when the message is cut.
  source?: string;
}

export interface MarkdownOptions {
  // pathLinks turns a link to a path, such as [main.go](cmd/main.go), into a
  // link with a data-path attribute, for a page that can open files. Without
  // it the path shows as text.
  pathLinks?: boolean;
}

// An instance of its own, since a page can change marked's shared one.
const marked = new Marked({ gfm: true });

// markdownTree reads GitHub-flavored markdown. What a model writes can come
// from a file or a web page it read, so three things don't work as they do in
// a trusted document. HTML tags show as text. Links open only http, https and
// mailto. An image is a link, because loading it tells its server something.
export function markdownTree(text: string, opts: MarkdownOptions = {}): MdNode[] {
  return blocks(marked.lexer(text), opts);
}

// markdownStart is markdownTree for about the first maxLines lines of a long
// message. more is true when it left something out. It never makes elements for
// the rest, so a long message costs little until someone opens it. whole says
// which languages' blocks make no sense in part, such as a diagram.
export function markdownStart(text: string, maxLines: number, opts: MarkdownOptions = {}, whole = (_lang: string) => false): { tree: MdNode[]; more: boolean } {
  const tokens = marked.lexer(text);
  // A message slightly over the limit shows in full, since a button that
  // opens three more lines is only in the way.
  const more = tokens.reduce((n, t) => n + height(t), 0) > maxLines * 1.25;
  return { tree: blocks(more ? start(tokens, maxLines, whole) : tokens, opts), more };
}

// lineWidth is about how many characters fit on a line.
const lineWidth = 90;

// textHeight is about how many lines text takes on the page.
export function textHeight(text: string): number {
  return text.split("\n").reduce((n, line) => n + Math.max(1, Math.ceil(line.length / lineWidth)), 0);
}

// textStart is the first lines of text, up to that height.
export function textStart(text: string, lines: number): string {
  return text.split("\n", lines).join("\n").slice(0, lines * lineWidth);
}

const height = (t: Token) => (t.type === "space" || t.type === "def" ? 0 : textHeight(t.raw.trimEnd()));

// start takes tokens until the lines run out, and part of the one that is too
// long.
function start(tokens: Token[], lines: number, whole: (lang: string) => boolean): Token[] {
  const out: Token[] = [];
  for (const t of tokens) {
    const h = height(t);
    if (h > lines) {
      const part = lines > 0 ? partOf(t, lines, whole, out.length === 0) : undefined;
      return part ? [...out, part] : out;
    }
    out.push(t);
    lines -= h;
  }
  return out;
}

function partOf(t: Token, lines: number, whole: (lang: string) => boolean, first: boolean): Token | undefined {
  switch (t.type) {
    case "code":
      if (whole(language(t))) return t;
      return { ...t, text: textStart(t.text, lines), source: t.text } as Token;
    case "list": {
      const items: Tokens.ListItem[] = [];
      for (const item of (t as Tokens.List).items) {
        const h = height(item);
        if (h > lines) {
          const inner = start(item.tokens, lines, whole);
          if (inner.length) items.push({ ...item, tokens: inner });
          break;
        }
        items.push(item);
        lines -= h;
      }
      return items.length ? ({ ...t, items } as Token) : undefined;
    }
    case "table":
      return lines > 2 ? ({ ...t, rows: (t as Tokens.Table).rows.slice(0, lines - 2) } as Token) : undefined;
    case "blockquote":
      return { ...t, tokens: start(t.tokens ?? [], lines, whole) } as Token;
    default: {
      // A paragraph shows in part only when nothing comes before it.
      const text = textStart(t.raw, lines);
      return first ? { type: "paragraph", raw: text, text, tokens: [{ type: "text", raw: text, text, escaped: false }] } : undefined;
    }
  }
}

const language = (t: Token) => String(("lang" in t && t.lang) || "").split(/\s/, 1)[0]!;

const el = (tag: string, children: MdNode[] = [], attrs?: Record<string, string>): MdElement => (attrs ? { tag, attrs, children } : { tag, children });

function blocks(tokens: Token[], opts: MarkdownOptions): MdNode[] {
  return tokens.flatMap((t) => block(t, opts));
}

function block(t: Token, opts: MarkdownOptions): MdNode[] {
  switch (t.type) {
    case "space":
    case "def":
      return [];
    case "hr":
      return [el("hr")];
    case "heading":
      return [el(`h${t.depth}`, inline(t.tokens ?? [], opts))];
    case "paragraph":
      return [el("p", inline(t.tokens ?? [], opts))];
    case "text":
      return inline(t.tokens ?? [t], opts);
    case "blockquote":
      return [el("blockquote", blocks(t.tokens ?? [], opts))];
    case "code": {
      const lang = language(t);
      return [{ ...el("pre", [el("code", [t.text])], lang ? { "data-lang": lang } : undefined), source: "source" in t ? String(t.source) : t.text }];
    }
    case "list": {
      const list = t as Tokens.List;
      const start = list.ordered && list.start !== 1 ? { start: String(list.start) } : undefined;
      return [el(list.ordered ? "ol" : "ul", list.items.map((i) => el("li", blocks(i.tokens, opts), i.task ? { class: "task" } : undefined)), start)];
    }
    case "checkbox":
      return [el("input", [], { type: "checkbox", disabled: "", ...(t.checked ? { checked: "" } : {}) }), " "];
    case "table": {
      const table = t as Tokens.Table;
      const cell = (tag: string) => (c: Tokens.TableCell) => el(tag, inline(c.tokens, opts), c.align ? { "data-align": c.align } : undefined);
      return [
        el("table", [
          el("thead", [el("tr", table.header.map(cell("th")))]),
          el("tbody", table.rows.map((r) => el("tr", r.map(cell("td"))))),
        ]),
      ];
    }
    case "html":
      return [el("p", [t.raw.trimEnd()])];
    default:
      return inline([t], opts);
  }
}

function inline(tokens: Token[], opts: MarkdownOptions, inLink = false): MdNode[] {
  const inner = (t: Token) => inline(("tokens" in t && t.tokens) || [], opts, inLink);
  return tokens.flatMap((t): MdNode[] => {
    switch (t.type) {
      case "text":
        return "tokens" in t && t.tokens ? inner(t) : [entities(t.text)];
      case "escape":
        return [t.text];
      case "strong":
      case "em":
        return [el(t.type, inner(t))];
      case "del":
        // One tilde means "about", as in ~5 minutes, more often than it
        // means struck out.
        return t.raw.startsWith("~~") ? [el("del", inner(t))] : ["~", ...inner(t), "~"];
      case "codespan":
        return [el("code", [t.text])];
      case "br":
        return [el("br")];
      case "html":
        return /^<br\s*\/?>$/i.test(t.raw) ? [el("br")] : [t.raw];
      case "link":
        return inLink ? inner(t) : link(t.href, inline(t.tokens ?? [], opts, true), t.raw, opts);
      case "image": {
        const label = `image: ${t.text || t.href}`;
        return inLink ? [label] : link(t.href, [label], t.raw, {});
      }
      default:
        return [t.raw];
    }
  });
}

// webLink is a link that is safe to open, or null when href isn't one.
export function webLink(href: string, children: MdNode[]): MdNode[] | null {
  if (!/^(https?:\/\/|mailto:)/i.test(href) || !URL.canParse(href)) return null;
  // The title shows where the link goes, whatever its text says.
  return [el("a", children, { href, title: href, target: "_blank", rel: "noopener noreferrer" })];
}

function link(written: string, children: MdNode[], raw: string, opts: MarkdownOptions): MdNode[] {
  const href = entities(written); // before the check, so a code can't hide a scheme
  const web = webLink(href, children);
  if (web) return web;
  // A path has no scheme, and doesn't start with // or \\, which a browser
  // takes for another host.
  if (/^[a-z][a-z0-9+.-]*:(?!\d+(?::\d+)?$)/i.test(href) || /^[\\/]{2}/.test(href) || /[\u0000-\u001f]/.test(href)) return [raw];
  if (opts.pathLinks) return [el("a", children, { href: "#", title: href, "data-path": href })];
  return children.length === 1 && children[0] === href ? children : [...children, ` (${href})`];
}

const named: Record<string, string> = {
  amp: "&", lt: "<", gt: ">", quot: '"', apos: "'", nbsp: "\u00a0", copy: "©", reg: "®", trade: "™",
  hellip: "…", mdash: "—", ndash: "–", larr: "←", rarr: "→", times: "×", middot: "·", bull: "•",
};

// entities reads the HTML character codes that models write, such as &amp;.
// One it doesn't know shows as written.
function entities(text: string): string {
  return text.replace(/&(?:#(\d{1,7})|#x([0-9a-f]{1,6})|([a-z]+));/gi, (all, dec, hex, name) => {
    if (name) return named[name] ?? all;
    const code = dec ? parseInt(dec, 10) : parseInt(hex, 16);
    return code > 0 && code <= 0x10ffff ? String.fromCodePoint(code) : all;
  });
}

// mdNodes makes the page nodes of a tree. made is called with each element.
export function mdNodes(tree: MdNode[], made?: (e: HTMLElement, n: MdElement) => void): Node[] {
  return tree.map((n) => {
    if (typeof n === "string") return document.createTextNode(n);
    const e = document.createElement(n.tag);
    for (const [k, v] of Object.entries(n.attrs ?? {})) e.setAttribute(k, v);
    e.append(...mdNodes(n.children, made));
    made?.(e, n);
    return e;
  });
}
