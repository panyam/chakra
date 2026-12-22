# docs/site

The docs site at <https://panyam.github.io/chakra/>. The generator came from mcpkit's `docs/site`
and is a copy, since the two sites will diverge.

The site has two kinds of page.

| Section | Source | Audience |
|---|---|---|
| Get started, Concepts | `docs/site/pages/`, written for the site | a reader learning chakra |
| Packages, Examples | repo markdown, rendered as is | a maintainer or API user |
| Design docs, at `design/*` | repo markdown, rendered as is; out of the nav, linked from each Concepts page's "See also" | a reader who wants the full detail |
| API | generated from Go source by `scripts/apiref` | anyone looking up a name |

A site page states a few rules, each with a diagram, a table or a short example. Keep prose under 30%
of its words and table cells under 12 words. History and ticket numbers go in the design docs, and a
site page links there for detail. Once a topic has a Concepts page, its design doc leaves the nav.

Each page under `content/` is a thin wrapper. Its front matter names the `source:` file and, for a
package, the `pkg:` import path. Its body calls `renderMarkdownFile` on that file.

| Command | What it does |
|---|---|
| `make docsite-serve` | serves the site at `http://localhost:8085/chakra/` and rebuilds on change |
| `make docsite-build` | writes the site to `docs/site/dist/docs` |
| `make docsite-exercise` | builds into a temp dir, fails on a broken internal link, compiles every Go block |
| `make docsite-quickstart` | follows the quickstart in an empty temp module against the latest tag |

## Adding a page

Write a site page under `pages/`, or a repo doc where it belongs in the repo. Then add a wrapper under
`content/` and a link in `content/HeaderNavLinks.json`. A relative link between two markdown files that both have pages
becomes a link between the pages. A link to any other file in the repo goes to GitHub.

## API pages and links

`make docsite-build` runs two scripts around the generator.

| Step | Script | Output |
|---|---|---|
| before | `scripts/apiref` | one page per package in `gen/api/`, wrappers in `content/api/`, `gen/symbols.json` |
| after | `scripts/autolink.py` | each inline code span that names a symbol links to its anchor |

Both outputs are gitignored. apiref reads build constraints as linux/amd64, so the pages come out the
same on every machine.

Write an API name as inline code and the build links it:

| Written | Links to |
|---|---|
| `StepStage` | its one documented package |
| `think.Consensus` | the package named by the qualifier |
| `Runner.RunTurn`, `StepView.Tools` | the method or field |
| `core.ToolResult` | pkg.go.dev, for an imported package this site doesn't document |

A name in several packages links to the page's own package first, then to the `--prefer` order in the
Makefile. Otherwise it stays plain, and the script lists it. `make docsite-exercise` fails on a stale
name: a qualified name or `Type.Member` that no longer resolves. Code blocks never get links.

On the API pages, apiref also links names in doc comments. It matches `Type.Member`, `pkg.Name` for a
documented package, and a bare name from the same package when the name is CamelCase or a type of five
letters or more. It skips the symbol a comment documents, and links each name once per comment.
A package page's "API reference" header points at its API page, and keeps pkg.go.dev beside it.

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

`.github/workflows/pages.yml` builds the site on each published release.
Prereleases skip it. It then renders the Terminal-Bench matrix into `/benchmarks/`. The exercise skips
links into `/benchmarks/`, since it does not run that step.
