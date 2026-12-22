#!/usr/bin/env python3
"""Link inline code in a built site to the API pages that apiref wrote.

usage: autolink.py DIST_DIR SYMBOLS_JSON [--site-prefix /chakra] [--prefer IMPORT_PATH ...] [--check]

For every <code> outside <pre>, <a> and headings, whose text looks like a Go
name, the script looks the name up in the symbol index:

  Provider              a symbol in exactly one documented package
  think.Consensus       the package named by the qualifier
  Runner.RunTurn        a method or field anchor
  core.ToolResult       pkg.go.dev, for a package the repo imports but doesn't document
  Message               in several packages: the page's package (its API page,
                        or data-go-package on a package page), then
                        the --prefer order, else left alone and reported

It edits the HTML in place and is safe to run twice: linked code sits inside
<a>, so a second run skips it. --check exits 1 when a qualified name with a
documented qualifier, or Type.Member with a documented Type, doesn't resolve.
Those are stale names, since a rename left the docs behind.
"""
import argparse, json, os, re, sys
from collections import defaultdict

NAME = re.compile(r"^(?:([a-z][A-Za-z0-9_]*)\.)?([A-Z][A-Za-z0-9_]*)(?:\.([A-Z][A-Za-z0-9_]*))?(?:\(\))?$")
TAG = re.compile(r"<(/?)([a-zA-Z][a-zA-Z0-9]*)\b[^>]*?(/?)>")
GO_PACKAGE = re.compile(r'data-go-package="([^"]+)"')
SKIP = {"pre", "a", "h1", "h2", "h3", "h4", "h5", "h6", "script", "style", "title"}


def load(path, prefer):
    d = json.load(open(path))
    pkgs = d["packages"]
    by_name = defaultdict(list)  # package name -> pkgs
    sym_pkgs = defaultdict(list)  # symbol -> pkgs
    for p in pkgs:
        p["symset"] = set(p["symbols"])
        by_name[p["name"]].append(p)
        for s in p["symbols"]:
            sym_pkgs[s].append(p)
    order = {ip: i for i, ip in enumerate(prefer)}
    return pkgs, by_name, sym_pkgs, d.get("imports", {}), order


def point_header_on_site(html, pkg):
    """Point a package page's "API reference" link at the on-site API page,
    and keep pkg.go.dev beside it."""
    ext = 'href="https://pkg.go.dev/%s"><code>%s</code> on pkg.go.dev</a>' % (pkg["path"], pkg["path"])
    site = 'href="%s"><code>%s</code></a> (also <a href="https://pkg.go.dev/%s">on pkg.go.dev</a>)' % (
        pkg["url"], pkg["path"], pkg["path"])
    return html.replace(ext, site, 1)


class Linker:
    def __init__(self, pkgs, by_name, sym_pkgs, imports, order):
        self.pkgs, self.by_name, self.sym_pkgs, self.imports, self.order = pkgs, by_name, sym_pkgs, imports, order
        self.linked = 0
        self.stale = []
        self.ambiguous = defaultdict(int)

    def pick(self, cands, page_pkg):
        if len(cands) == 1:
            return cands[0]
        for c in cands:
            if page_pkg is not None and c is page_pkg:
                return c
        ranked = sorted((c for c in cands if c["path"] in self.order), key=lambda c: self.order[c["path"]])
        return ranked[0] if ranked else None

    def resolve(self, text, page_pkg, where):
        m = NAME.match(text)
        if not m:
            return None
        qual, a, b = m.groups()
        sym = a + ("." + b if b else "")
        if qual:
            if qual in self.by_name:
                hits = [p for p in self.by_name[qual] if sym in p["symset"]]
                p = self.pick(hits, page_pkg)
                if p:
                    return p["url"] + "#" + sym
                self.stale.append((where, text))
                return None
            if qual in self.imports:
                return "https://pkg.go.dev/" + self.imports[qual] + "#" + sym
            return None
        hits = self.sym_pkgs.get(sym, [])
        if not hits:
            if b and a in self.sym_pkgs:
                self.stale.append((where, text))  # Type is ours, the member isn't
            return None
        p = self.pick(hits, page_pkg)
        if p is None:
            self.ambiguous[text] += 1
            return None
        return p["url"] + "#" + sym

    def rewrite(self, html, page_pkg, where):
        out, pos, depth = [], 0, defaultdict(int)
        for t in TAG.finditer(html):
            closing, name, selfclose = t.group(1), t.group(2).lower(), t.group(3)
            if name == "code" and not closing and not any(depth[s] for s in SKIP):
                end = html.find("</code>", t.end())
                inner = html[t.end():end] if end >= 0 else ""
                if end >= 0 and "<" not in inner:
                    url = self.resolve(inner.strip(), page_pkg, where)
                    if url:
                        out.append(html[pos:t.start()])
                        out.append('<a class="apilink" href="%s">%s</a>' % (url, html[t.start():end + 7]))
                        pos = end + 7
                        self.linked += 1
                continue
            if name in SKIP and not selfclose:
                depth[name] += -1 if closing else 1
                depth[name] = max(depth[name], 0)
        out.append(html[pos:])
        return "".join(out)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("dist")
    ap.add_argument("symbols")
    ap.add_argument("--site-prefix", default="")
    ap.add_argument("--prefer", nargs="*", default=[])
    ap.add_argument("--ignore", nargs="*", default=[], help="page paths under DIST to leave alone, such as design/roadmap/")
    ap.add_argument("--check", action="store_true")
    a = ap.parse_args()
    lk = Linker(*load(a.symbols, a.prefer))
    url_pkg = {p["url"]: p for p in lk.pkgs}
    path_pkg = {p["path"]: p for p in lk.pkgs}
    for dp, _, files in os.walk(a.dist):
        for f in files:
            if not f.endswith(".html"):
                continue
            path = os.path.join(dp, f)
            rel = "/" + os.path.relpath(path, a.dist).replace(os.sep, "/")
            if any(rel.lstrip("/").startswith(i) for i in a.ignore):
                continue
            page_url = a.site_prefix + rel.rsplit("/", 1)[0] + "/"
            page_pkg = url_pkg.get(page_url)
            html = open(path, encoding="utf-8").read()
            gp = GO_PACKAGE.search(html)  # a package page names its package
            if gp and gp.group(1) in path_pkg:
                page_pkg = path_pkg[gp.group(1)]
                html = point_header_on_site(html, page_pkg)
            new = lk.rewrite(html, page_pkg, os.path.relpath(path, a.dist))
            if new != html:
                open(path, "w", encoding="utf-8").write(new)
    print(f"autolink: {lk.linked} links, {len(lk.ambiguous)} ambiguous names, {len(lk.stale)} stale names")
    for name, n in sorted(lk.ambiguous.items(), key=lambda kv: -kv[1])[:15]:
        print(f"  ambiguous  {name}  ({n}x): " + ", ".join(p["name"] for p in lk.sym_pkgs[name.rstrip('()')]))
    for where, text in lk.stale:
        print(f"  stale      {text}  in {where}")
    if a.check and lk.stale:
        sys.exit(1)


if __name__ == "__main__":
    main()
