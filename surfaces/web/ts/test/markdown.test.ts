import { describe, expect, it } from "vitest";
import { markdownStart, markdownTree, type MarkdownOptions, type MdNode } from "../src/view/markdown.js";

// show writes a tree as text, with each element's tag and attributes. Text
// that looks like a tag shows as ‹text›, so it can't be taken for an element.
const show = (nodes: MdNode[]): string =>
  nodes
    .map((n) => {
      if (typeof n === "string") return n.replace(/</g, "‹").replace(/>/g, "›");
      const attrs = Object.entries(n.attrs ?? {}).map(([k, v]) => (v ? ` ${k}=${v}` : ` ${k}`));
      return `<${n.tag}${attrs.join("")}>${show(n.children)}</${n.tag}>`;
    })
    .join("");
const md = (text: string, opts?: MarkdownOptions) => show(markdownTree(text, opts));
const web = (href: string, text: string) => `<a href=${href} title=${href} target=_blank rel=noopener noreferrer>${text}</a>`;

describe("markdownTree", () => {
  it.each([
    ["a heading", "## Two `c`", "<h2>Two <code>c</code></h2>"],
    ["emphasis", "**b** *e* ~~d~~", "<p><strong>b</strong> <em>e</em> <del>d</del></p>"],
    ["a tilde that means about", "~5 and ~6~", "<p>~5 and ~6~</p>"],
    ["code with its language", "```go title=x\nif a < b {}\n```", "<pre data-lang=go><code>if a ‹ b {}</code></pre>"],
    ["code that never closed", "```\nhalf", "<pre><code>half</code></pre>"],
    ["nested lists", "- a\n  - b\n\n3. c", "<ul><li>a<ul><li>b</li></ul></li></ul><ol start=3><li>c</li></ol>"],
    ["tasks", "- [x] a\n- [ ] b", "<ul><li class=task><input type=checkbox disabled checked></input> a</li><li class=task><input type=checkbox disabled></input> b</li></ul>"],
    ["a quote and a rule", "> q\n\n---", "<blockquote><p>q</p></blockquote><hr></hr>"],
    ["a table", "| a | b |\n|---|--:|\n| 1<br>2 | `x` |", "<table><thead><tr><th>a</th><th data-align=right>b</th></tr></thead><tbody><tr><td>1<br></br>2</td><td data-align=right><code>x</code></td></tr></tbody></table>"],
    ["character codes, but not in code", "a &amp; b &#8594; &#x41; &nope; `&amp;`", "<p>a & b → A &nope; <code>&amp;</code></p>"],
    ["links", "[x](https://a.example/p) https://b.example me@c.example", `<p>${web("https://a.example/p", "x")} ${web("https://b.example", "https://b.example")} ${web("mailto:me@c.example", "me@c.example")}</p>`],
    ["a link with a character code", "[x](https://a.example/?b=1&amp;c=2)", `<p>${web("https://a.example/?b=1&c=2", "x")}</p>`],
    ["a path", "[main.go](cmd/main.go) [x.go:12](x.go:12)", "<p>main.go (cmd/main.go) x.go:12</p>"],
  ])("formats %s", (_name, text, want) => expect(md(text)).toBe(want));

  it("links a path for a page that opens files", () => {
    expect(md("[main.go](cmd/main.go#L3)", { pathLinks: true })).toBe("<p><a href=# title=cmd/main.go#L3 data-path=cmd/main.go#L3>main.go</a></p>");
  });

  it.each([
    ["a script", "<script>alert(1)</script>", "<p>‹script›alert(1)‹/script›</p>"],
    ["an inline tag", 'a <img src=x onerror="alert(1)"> b', '<p>a ‹img src=x onerror="alert(1)"› b</p>'],
    ["a javascript link", "[x](javascript:alert(1))", "<p>[x](javascript:alert(1))</p>"],
    ["a javascript link in capitals and codes", "[x](JAVASCRIPT&#58;alert(1))", "<p>[x](JAVASCRIPT&#58;alert(1))</p>"],
    ["a data link", "[x](data:text/html,hi)", "<p>[x](data:text/html,hi)</p>"],
    ["a file link", "[x](file:///etc/passwd)", "<p>[x](file:///etc/passwd)</p>"],
    ["a link with no scheme to another host", "[x](//evil.example/a)", "<p>[x](//evil.example/a)</p>"],
    ["an image", "![p](https://evil.example/?q=s)", `<p>${web("https://evil.example/?q=s", "image: p")}</p>`],
    ["an image in a link", "[![p](https://evil.example/i.png)](https://a.example)", `<p>${web("https://a.example", "image: p")}</p>`],
  ])("makes %s harmless", (_name, text, want) => {
    expect(md(text)).toBe(want);
    expect(md(text, { pathLinks: true })).toBe(want);
  });

  it("uses only the tags and attributes it knows", () => {
    const seen = new Set<string>();
    const walk = (ns: MdNode[]) => ns.forEach((n) => typeof n !== "string" && (seen.add(n.tag), Object.keys(n.attrs ?? {}).forEach((a) => seen.add(`@${a}`)), walk(n.children)));
    walk(markdownTree("# a\n\n<iframe src=x></iframe>\n\n<style>*{}</style>\n\n- <svg onload=x>\n\n![a](https://x.example)\n\n|a|\n|-|\n|<form>|"));
    expect([...seen].sort()).toEqual(["@href", "@rel", "@target", "@title", "a", "h1", "li", "p", "table", "tbody", "td", "th", "thead", "tr", "ul"]);
  });
});

describe("markdownStart", () => {
  const start = (text: string, lines: number) => {
    const { tree, more } = markdownStart(text, lines, {}, (lang) => lang === "mermaid");
    return [show(tree), more];
  };
  const rows = (n: number, f: (i: number) => string) => Array.from({ length: n }, (_, i) => f(i)).join("\n");

  it("keeps a message that fits, or is slightly over", () => {
    expect(start("a\n\nb", 2)).toEqual(["<p>a</p><p>b</p>", false]);
    expect(start(rows(12, (i) => `- ${i}`), 10)[1]).toBe(false);
  });

  it.each([
    ["paragraphs", "a\n\nb\n\nc\n\nd", "<p>a</p><p>b</p>"],
    ["code", "```\n1\n2\n3\n4\n```", "<pre><code>1\n2</code></pre>"],
    ["a list", "- a\n- b\n- c\n- d", "<ul><li>a</li><li>b</li></ul>"],
    ["a long item", "- a\n\n  b\n\n  c\n\n  d", "<ul><li><p>a</p><p>b</p></li></ul>"],
    ["a quote", "> a\n>\n> b\n>\n> c", "<blockquote><p>a</p><p>b</p></blockquote>"],
    ["one long paragraph", "x".repeat(900), `<p>${"x".repeat(180)}</p>`],
    ["nothing of a diagram", "```mermaid\n1\n2\n3\n4\n```\n\nend", "<pre data-lang=mermaid><code>1\n2\n3\n4</code></pre>"],
  ])("cuts %s after two lines", (_name, text, want) => expect(start(text, 2)).toEqual([want, true]));

  it("cuts a table by its rows, and keeps a cut block's whole source", () => {
    expect(String(start(`|h|\n|-|\n${rows(9, (i) => `|r${i}|`)}`, 4)[0])).toContain("<td>r1</td></tr></tbody>");
    const { tree } = markdownStart("```\n1\n2\n3\n4\n```", 2);
    expect((tree[0] as { source?: string }).source).toBe("1\n2\n3\n4");
  });
});
