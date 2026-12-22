// Command apiref writes one markdown API page per Go package in a repository,
// and a symbol index that autolink.py uses to link inline code to those pages.
//
// It reads source with go/doc, so the pages document the checkout, not the
// last tag. It uses only the standard library, so it runs with `go run` from
// any directory.
//
//	go run ./scripts/apiref -root ../.. -out gen/api -base /chakra/api/ \
//	    -index gen/symbols.json -wrappers content/api -src docs/site/gen/api
//
// Every symbol gets an explicit anchor: Name, Type.Method or Type.Field.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"go/ast"
	"go/build"
	"go/doc"
	"go/doc/comment"
	"go/parser"
	"go/printer"
	"go/token"
	"log"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var (
	root     = flag.String("root", ".", "repository root")
	out      = flag.String("out", "gen/api", "directory for the markdown pages")
	base     = flag.String("base", "/api/", "site URL prefix of the API pages")
	index    = flag.String("index", "gen/symbols.json", "path of the symbol index")
	wrappers = flag.String("wrappers", "", "optional: write s3gen wrappers that renderMarkdownFile each page into this directory")
	src      = flag.String("src", "", "with -wrappers: the pages' directory relative to -root")
	skip     = flag.String("skip", "internal,testdata,examples,benchmarks,docs,scripts,tests,eval,gen,node_modules,vendor", "directory names to skip")
)

type pkgInfo struct {
	Name    string   `json:"name"`
	Path    string   `json:"path"`
	URL     string   `json:"url"`
	Symbols []string `json:"symbols"`

	slug string
	dir  string
	doc  *doc.Package
	fset *token.FileSet
}

type indexFile struct {
	Packages []*pkgInfo        `json:"packages"`
	Imports  map[string]string `json:"imports"` // package name -> import path, for packages not documented here
}

func main() {
	flag.Parse()
	skipSet := map[string]bool{}
	for _, s := range strings.Split(*skip, ",") {
		skipSet[strings.TrimSpace(s)] = true
	}
	rootAbs, err := filepath.Abs(*root)
	if err != nil {
		log.Fatal(err)
	}
	pkgs, imports := load(rootAbs, skipSet)
	known := map[string]*pkgInfo{}
	for _, p := range pkgs {
		known[p.Path] = p
	}
	rootMod, _ := importPath(rootAbs, rootAbs)
	ext := map[string]string{}
	for _, ip := range imports {
		if rootMod != "" && strings.HasPrefix(ip, rootMod) {
			continue // a package of this repo that apiref skips
		}
		if n := importName(ip); known[ip] == nil && strings.Contains(strings.SplitN(ip, "/", 2)[0], ".") && token.IsIdentifier(n) {
			ext[n] = ip
		}
	}
	for _, d := range []string{*out, filepath.Dir(*index)} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			log.Fatal(err)
		}
	}
	if *wrappers != "" {
		_ = os.RemoveAll(*wrappers)
		if err := os.MkdirAll(*wrappers, 0o755); err != nil {
			log.Fatal(err)
		}
	}
	for _, p := range pkgs {
		md := render(p, known)
		if err := os.WriteFile(filepath.Join(*out, p.slug+".md"), md, 0o644); err != nil {
			log.Fatal(err)
		}
		if *wrappers != "" {
			writeWrapper(filepath.Join(*wrappers, p.slug+".html"), "API: "+p.Name, p.Path, path.Join(*src, p.slug+".md"))
		}
	}
	if err := os.WriteFile(filepath.Join(*out, "index.md"), renderIndex(pkgs), 0o644); err != nil {
		log.Fatal(err)
	}
	if *wrappers != "" {
		writeWrapper(filepath.Join(*wrappers, "index.html"), "API reference", "", path.Join(*src, "index.md"))
	}
	b, _ := json.MarshalIndent(indexFile{Packages: pkgs, Imports: ext}, "", " ")
	if err := os.WriteFile(*index, b, 0o644); err != nil {
		log.Fatal(err)
	}
	n := 0
	for _, p := range pkgs {
		n += len(p.Symbols)
	}
	fmt.Printf("apiref: %d packages, %d symbols\n", len(pkgs), n)
}

// load parses every non-main package under root. A nested go.mod starts a new
// module, and the import path comes from the nearest one.
func load(root string, skipSet map[string]bool) ([]*pkgInfo, []string) {
	var pkgs []*pkgInfo
	impSet := map[string]bool{}
	_ = filepath.WalkDir(root, func(dir string, d os.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil
		}
		name := d.Name()
		if dir != root && (skipSet[name] || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_")) {
			return filepath.SkipDir
		}
		fset := token.NewFileSet()
		files, err := parseDir(fset, dir)
		if err != nil || len(files) == 0 || files[0].Name.Name == "main" {
			return nil
		}
		ip, ok := importPath(root, dir)
		if !ok {
			return nil
		}
		for _, f := range files {
			for _, im := range f.Imports {
				s, _ := strconv.Unquote(im.Path.Value)
				impSet[s] = true
			}
		}
		dp, err := doc.NewFromFiles(fset, files, ip)
		if err != nil {
			log.Printf("apiref: %s: %v", dir, err)
			return nil
		}
		rel, _ := filepath.Rel(root, dir)
		slug := strings.ReplaceAll(filepath.ToSlash(rel), "/", "-")
		if rel == "." {
			slug = "root"
		}
		p := &pkgInfo{Name: dp.Name, Path: ip, URL: *base + slug + "/", slug: slug, dir: dir, doc: dp, fset: fset}
		p.Symbols = symbols(dp)
		pkgs = append(pkgs, p)
		return nil
	})
	sort.Slice(pkgs, func(i, j int) bool { return pkgs[i].Path < pkgs[j].Path })
	var imps []string
	for s := range impSet {
		imps = append(imps, s)
	}
	sort.Strings(imps)
	return pkgs, imps
}

func parseDir(fset *token.FileSet, dir string) ([]*ast.File, error) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var files []*ast.File
	pkgName := ""
	for _, e := range ents {
		n := e.Name()
		if e.IsDir() || !strings.HasSuffix(n, ".go") || strings.HasSuffix(n, "_test.go") {
			continue
		}
		if ok, _ := buildCtx.MatchFile(dir, n); !ok {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(dir, n), nil, parser.ParseComments)
		if err != nil {
			return nil, err
		}
		if pkgName == "" {
			pkgName = f.Name.Name
		}
		if f.Name.Name == pkgName {
			files = append(files, f)
		}
	}
	return files, nil
}

// buildCtx picks files by build constraints as on linux/amd64, so the pages
// come out the same on every machine.
var buildCtx = func() build.Context {
	c := build.Default
	c.GOOS, c.GOARCH, c.CgoEnabled = "linux", "amd64", false
	return c
}()

func importPath(root, dir string) (string, bool) {
	for d := dir; strings.HasPrefix(d, root); d = filepath.Dir(d) {
		b, err := os.ReadFile(filepath.Join(d, "go.mod"))
		if err == nil {
			for _, line := range strings.Split(string(b), "\n") {
				if f := strings.Fields(line); len(f) == 2 && f[0] == "module" {
					rel, _ := filepath.Rel(d, dir)
					if rel == "." {
						return f[1], true
					}
					return f[1] + "/" + filepath.ToSlash(rel), true
				}
			}
		}
		if d == root {
			break
		}
	}
	return "", false
}

// importName guesses a package's name from its import path: the last element,
// skipping a major-version suffix.
func importName(ip string) string {
	parts := strings.Split(ip, "/")
	last := parts[len(parts)-1]
	if len(parts) > 1 && len(last) > 1 && last[0] == 'v' && strings.Trim(last[1:], "0123456789") == "" {
		last = parts[len(parts)-2]
	}
	return strings.TrimSuffix(strings.TrimPrefix(last, "go-"), "-go")
}

func symbols(p *doc.Package) []string {
	var s []string
	addValues := func(vs []*doc.Value) {
		for _, v := range vs {
			s = append(s, v.Names...)
		}
	}
	addValues(p.Consts)
	addValues(p.Vars)
	for _, f := range p.Funcs {
		s = append(s, f.Name)
	}
	for _, t := range p.Types {
		s = append(s, t.Name)
		addValues(t.Consts)
		addValues(t.Vars)
		for _, f := range t.Funcs {
			s = append(s, f.Name)
		}
		for _, m := range t.Methods {
			s = append(s, t.Name+"."+m.Name)
		}
		for _, m := range members(t) {
			s = append(s, t.Name+"."+m)
		}
	}
	sort.Strings(s)
	return s
}

// members lists a type's exported struct fields and interface methods.
func members(t *doc.Type) []string {
	var out []string
	for _, spec := range t.Decl.Specs {
		ts, ok := spec.(*ast.TypeSpec)
		if !ok {
			continue
		}
		var list *ast.FieldList
		switch x := ts.Type.(type) {
		case *ast.StructType:
			list = x.Fields
		case *ast.InterfaceType:
			list = x.Methods
		}
		if list == nil {
			continue
		}
		for _, f := range list.List {
			for _, n := range f.Names {
				if n.IsExported() {
					out = append(out, n.Name)
				}
			}
		}
	}
	return out
}

func render(p *pkgInfo, known map[string]*pkgInfo) []byte {
	var b bytes.Buffer
	pr := &comment.Printer{
		HeadingLevel: 4,
		DocLinkURL: func(l *comment.DocLink) string {
			anchor := l.Name
			if l.Recv != "" {
				anchor = l.Recv + "." + l.Name
			}
			if l.ImportPath == "" || l.ImportPath == p.Path {
				return "#" + anchor
			}
			if k := known[l.ImportPath]; k != nil {
				return k.URL + "#" + anchor
			}
			return "https://pkg.go.dev/" + l.ImportPath + "#" + anchor
		},
	}
	parse := p.doc.Parser()
	lk := newDocLinker(p, known)
	self := ""
	text := func(s string) {
		if strings.TrimSpace(s) == "" {
			return
		}
		d := parse.Parse(s)
		lk.link(d, self)
		b.Write(pr.Markdown(d))
		b.WriteString("\n")
	}
	anchors := func(names ...string) {
		for _, n := range names {
			fmt.Fprintf(&b, "<a id=\"%s\"></a>", n)
		}
		b.WriteString("\n\n")
	}
	decl := func(n ast.Node) {
		var buf bytes.Buffer
		cfg := printer.Config{Mode: printer.UseSpaces | printer.TabIndent, Tabwidth: 4}
		_ = cfg.Fprint(&buf, p.fset, n)
		fmt.Fprintf(&b, "```go sketch\n%s\n```\n\n", buf.String())
	}
	values := func(vs []*doc.Value) {
		for _, v := range vs {
			self = v.Names[0]
			anchors(v.Names...)
			decl(v.Decl)
			text(v.Doc)
		}
	}
	funcs := func(fs []*doc.Func, recv string) {
		for _, f := range fs {
			id := f.Name
			if recv != "" {
				id = recv + "." + f.Name
			}
			self = id
			anchors(id)
			fmt.Fprintf(&b, "### func %s\n\n", id)
			decl(f.Decl)
			text(f.Doc)
		}
	}

	fmt.Fprintf(&b, "<!-- generated by scripts/apiref; do not edit -->\n\n")
	fmt.Fprintf(&b, "`import \"%s\"`\n\n", p.Path)
	text(p.doc.Doc)
	if len(p.doc.Consts) > 0 {
		b.WriteString("## Constants\n\n")
		values(p.doc.Consts)
	}
	if len(p.doc.Vars) > 0 {
		b.WriteString("## Variables\n\n")
		values(p.doc.Vars)
	}
	if len(p.doc.Funcs) > 0 {
		b.WriteString("## Functions\n\n")
		funcs(p.doc.Funcs, "")
	}
	if len(p.doc.Types) > 0 {
		b.WriteString("## Types\n\n")
	}
	for _, t := range p.doc.Types {
		ids := []string{t.Name}
		for _, m := range members(t) {
			ids = append(ids, t.Name+"."+m)
		}
		self = t.Name
		anchors(ids...)
		fmt.Fprintf(&b, "### type %s\n\n", t.Name)
		decl(t.Decl)
		text(t.Doc)
		values(t.Consts)
		values(t.Vars)
		funcs(t.Funcs, "")
		funcs(t.Methods, t.Name)
	}
	return b.Bytes()
}

func renderIndex(pkgs []*pkgInfo) []byte {
	var b bytes.Buffer
	b.WriteString("<!-- generated by scripts/apiref; do not edit -->\n\n")
	b.WriteString("| Package | Import path | Summary |\n|---|---|---|\n")
	for _, p := range pkgs {
		syn := strings.ReplaceAll(p.doc.Synopsis(p.doc.Doc), "|", "\\|")
		fmt.Fprintf(&b, "| [%s](%s) | `%s` | %s |\n", p.Name, p.URL, p.Path, syn)
	}
	return b.Bytes()
}

func writeWrapper(file, title, pkg, source string) {
	var b strings.Builder
	fmt.Fprintf(&b, "---\ntitle: %q\n", title)
	if pkg != "" {
		fmt.Fprintf(&b, "description: %q\n", "Generated from the source of "+pkg+".")
	} else {
		fmt.Fprintf(&b, "description: %q\n", "Generated from the source on main.")
	}
	fmt.Fprintf(&b, "generated: \"apiref\"\n---\n\n{{ renderMarkdownFile %q }}\n", source)
	if err := os.WriteFile(file, []byte(b.String()), 0o644); err != nil {
		log.Fatal(err)
	}
}

// docLinker turns symbol names in doc comment text into links. Go doc comments
// in this repo name symbols as bare words rather than [Name] links, so it
// matches three shapes:
//
//	Type.Member   a method or field of a type in this package
//	pkg.Name      a symbol of a documented package with a unique name
//	Name          a symbol of this package, when the name is CamelCase or a
//	              type of five letters or more, so plain English words stay text
//
// It links the first match of each name in a comment, and never the symbol
// the comment documents.
type docLinker struct {
	syms  map[string]bool
	types map[string]bool
	pkgs  map[string]*pkgInfo // package name -> package, unique names only
}

var docWord = regexp.MustCompile(`\b(?:([a-z][a-z0-9]*)\.)?([A-Z][A-Za-z0-9_]*)(?:\.([A-Z][A-Za-z0-9_]*))?\b`)

func newDocLinker(p *pkgInfo, known map[string]*pkgInfo) *docLinker {
	lk := &docLinker{syms: map[string]bool{}, types: map[string]bool{}, pkgs: map[string]*pkgInfo{}}
	for _, s := range p.Symbols {
		lk.syms[s] = true
	}
	for _, t := range p.doc.Types {
		lk.types[t.Name] = true
	}
	count := map[string]int{}
	for _, k := range known {
		count[k.Name]++
	}
	for _, k := range known {
		if count[k.Name] == 1 && k.Path != p.Path {
			lk.pkgs[k.Name] = k
		}
	}
	return lk
}

func (lk *docLinker) link(d *comment.Doc, self string) {
	seen := map[string]bool{self: true}
	if i := strings.LastIndex(self, "."); i >= 0 {
		seen[self[i+1:]] = true
	}
	var walk func(blocks []comment.Block)
	walk = func(blocks []comment.Block) {
		for _, blk := range blocks {
			switch x := blk.(type) {
			case *comment.Paragraph:
				x.Text = lk.rewrite(x.Text, seen)
			case *comment.List:
				for _, it := range x.Items {
					walk(it.Content)
				}
			}
		}
	}
	walk(d.Content)
}

func (lk *docLinker) rewrite(in []comment.Text, seen map[string]bool) []comment.Text {
	var out []comment.Text
	for _, t := range in {
		plain, ok := t.(comment.Plain)
		if !ok {
			out = append(out, t)
			continue
		}
		str, last := string(plain), 0
		for _, m := range docWord.FindAllStringSubmatchIndex(str, -1) {
			word := str[m[0]:m[1]]
			dl := lk.resolve(str, m)
			if dl == nil || seen[word] {
				continue
			}
			seen[word] = true
			if m[0] > last {
				out = append(out, comment.Plain(str[last:m[0]]))
			}
			dl.Text = []comment.Text{comment.Plain(word)}
			out = append(out, dl)
			last = m[1]
		}
		if last < len(str) {
			out = append(out, comment.Plain(str[last:]))
		}
	}
	return out
}

func (lk *docLinker) resolve(str string, m []int) *comment.DocLink {
	part := func(i int) string {
		if m[2*i] < 0 {
			return ""
		}
		return str[m[2*i]:m[2*i+1]]
	}
	qual, a, b := part(1), part(2), part(3)
	switch {
	case qual != "":
		k := lk.pkgs[qual]
		sym := a
		if b != "" {
			sym = a + "." + b
		}
		if k == nil || !contains(k.Symbols, sym) {
			return nil
		}
		if b != "" {
			return &comment.DocLink{ImportPath: k.Path, Recv: a, Name: b}
		}
		return &comment.DocLink{ImportPath: k.Path, Name: a}
	case b != "":
		if lk.syms[a+"."+b] {
			return &comment.DocLink{Recv: a, Name: b}
		}
		return nil
	default:
		upper := 0
		for _, r := range a {
			if r >= 'A' && r <= 'Z' {
				upper++
			}
		}
		if lk.syms[a] && (upper >= 2 || (lk.types[a] && len(a) >= 5)) {
			return &comment.DocLink{Name: a}
		}
		return nil
	}
}

func contains(sorted []string, s string) bool {
	i := sort.SearchStrings(sorted, s)
	return i < len(sorted) && sorted[i] == s
}
