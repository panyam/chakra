# docs/site

The docs site at <https://panyam.github.io/chakra/>. The generator came from mcpkit's `docs/site`
and is a copy, since the two sites will diverge.

The site renders markdown that already lives in the repo: the root README, the package READMEs and
the design docs. Each page under `content/` is a thin wrapper. Its front matter names the `source:`
file and, for a package, the `pkg:` import path. Its body calls `renderMarkdownFile` on that file.
A reader on the site and a maintainer on GitHub see the same file.

| Command | What it does |
|---|---|
| `make docsite-serve` | serves the site at `http://localhost:8085/chakra/` and rebuilds on change |
| `make docsite-build` | writes the site to `docs/site/dist/docs` |
| `make docsite-exercise` | builds into a temp dir, fails on a broken internal link, compiles every Go block |
| `make docsite-quickstart` | follows the quickstart in an empty temp module against the latest tag |

## Adding a page

Write the markdown where it belongs in the repo, then add a wrapper under `content/` and a link
in `content/HeaderNavLinks.json`. A relative link between two markdown files that both have pages
becomes a link between the pages. A link to any other file in the repo goes to GitHub.

## Go blocks

The exercise compiles every fenced Go block on a published page. The block builds in its own
package, against this checkout. The fence's second word says what to do with it. GitHub reads
only the first word, so it still highlights the block as Go.

````
```go          a complete file: it must compile
```go run      a complete main package: it must compile and exit 0, with no network or key
```go sketch   a fragment for reading: it is counted and skipped
````

A new page should use complete files. `sketch` is for an interface shape or a two-line fragment
whose free variables are obvious from the prose.

## Decisions

These settle the open questions from #36.

- **Examples gallery.** It is plain READMEs, rendered verbatim. `examples/README.md` is the
  index, and each example's README stays where it is. There is no walkthrough tooling.
- **API reference.** pkg.go.dev covers it. Each package page links there from its `pkg:` front
  matter, and the site generates nothing.
- **Versions.** The site documents main only. The quickstart pins the latest tag, and
  `make docsite-quickstart` checks the tag still works from an empty module. `make tag V=vX`
  refuses to tag until `docs/QUICKSTART.md` pins `vX`, so bump that `go get` line in the release
  commit. `.github/workflows/quickstart.yml` then runs the quickstart when the release is published.

## Publishing

`.github/workflows/pages.yml` builds the site on each push to main that changes a markdown file
or `docs/site/`. It then renders the Terminal-Bench matrix into `/benchmarks/`. The exercise skips
links into `/benchmarks/`, since it does not run that step.
