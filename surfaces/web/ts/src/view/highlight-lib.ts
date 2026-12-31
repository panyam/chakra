// This file loads highlight.js, and only highlight.ts imports it, on first use.
import hljs from "highlight.js/lib/core";
import bash from "highlight.js/lib/languages/bash";
import c from "highlight.js/lib/languages/c";
import cpp from "highlight.js/lib/languages/cpp";
import css from "highlight.js/lib/languages/css";
import dockerfile from "highlight.js/lib/languages/dockerfile";
import go from "highlight.js/lib/languages/go";
import java from "highlight.js/lib/languages/java";
import javascript from "highlight.js/lib/languages/javascript";
import json from "highlight.js/lib/languages/json";
import makefile from "highlight.js/lib/languages/makefile";
import protobuf from "highlight.js/lib/languages/protobuf";
import python from "highlight.js/lib/languages/python";
import rust from "highlight.js/lib/languages/rust";
import sql from "highlight.js/lib/languages/sql";
import typescript from "highlight.js/lib/languages/typescript";
import xml from "highlight.js/lib/languages/xml";
import yaml from "highlight.js/lib/languages/yaml";
import type { MdNode } from "./markdown.js";

const languages = { bash, c, cpp, css, dockerfile, go, java, javascript, json, makefile, protobuf, python, rust, sql, typescript, xml, yaml };
for (const [name, language] of Object.entries(languages)) hljs.registerLanguage(name, language);

interface Scope {
  scope?: string;
  children: (Scope | string)[];
}

// highlight returns text as spans with hl- classes. It reads highlight.js's
// tree of scopes, so it needs no HTML string. The tree isn't documented, so
// package.json pins the version and a test covers the shape.
export function highlight(lang: string, text: string): MdNode[] {
  const result = hljs.highlight(text, { language: lang, ignoreIllegals: true });
  return nodes((result._emitter as unknown as { rootNode: Scope }).rootNode.children);
}

function nodes(children: (Scope | string)[]): MdNode[] {
  return children.map((c) => {
    if (typeof c === "string") return c;
    const name = c.scope?.split(/[.:]/, 1)[0];
    return { tag: "span", ...(name ? { attrs: { class: `hl-${name}` } } : {}), children: nodes(c.children) };
  });
}
