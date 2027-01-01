package main

import (
	"fmt"
	"html"
	"strings"
)

// renderScreen is the preview: the tree as an HTML fragment. Each element has
// its component's id in data-id, so the demo page can tell what was clicked.
func renderScreen(n *node) string {
	var b strings.Builder
	n.render(&b)
	return b.String()
}

func (n *node) render(b *strings.Builder) {
	// Everything that came from the model or the user goes through esc.
	esc := func(prop string) string {
		s, _ := n.Props[prop].(string)
		return html.EscapeString(s)
	}
	open := func(tag string) {
		fmt.Fprintf(b, `<%s class="c %s" data-id="%s">`, tag, strings.ToLower(n.Type), html.EscapeString(n.ID))
	}
	kids := func() {
		for _, k := range n.Children {
			k.render(b)
		}
	}
	switch n.Type {
	case rootType:
		open("main")
		b.WriteString("<h1>" + esc("title") + "</h1>")
		kids()
		b.WriteString("</main>\n")
	case "Section":
		open("section")
		b.WriteString("<h2>" + esc("title") + "</h2>")
		kids()
		b.WriteString("</section>\n")
	case "Row":
		open("div")
		kids()
		b.WriteString("</div>\n")
	case "Text":
		open("p")
		b.WriteString(esc("text") + "</p>\n")
	case "Input":
		open("label")
		fmt.Fprintf(b, `%s <input placeholder="%s"></label>`+"\n", esc("label"), esc("placeholder"))
	case "Toggle":
		open("label")
		checked := ""
		if n.Props["on"] == true {
			checked = " checked"
		}
		fmt.Fprintf(b, `<input type="checkbox"%s> %s</label>`+"\n", checked, esc("label"))
	case "Select":
		open("label")
		b.WriteString(esc("label") + " <select>")
		opts, _ := n.Props["options"].([]string)
		for _, o := range opts {
			b.WriteString("<option>" + html.EscapeString(o) + "</option>")
		}
		b.WriteString("</select></label>\n")
	case "Button":
		variant := esc("variant")
		if variant == "" {
			variant = "secondary"
		}
		fmt.Fprintf(b, `<button type="button" class="c button %s" data-id="%s">%s</button>`+"\n", variant, html.EscapeString(n.ID), esc("label"))
	}
}

// previewCSS styles the fragment, on the demo page and in a saved preview.
const previewCSS = `
main.screen { max-width: 36rem; padding: 1.5rem 2rem; border: 1px solid #c9ced6; border-radius: 10px; background: #fff; color: #1c2430; font: 15px/1.5 system-ui, sans-serif; }
main.screen h1 { margin: 0 0 1rem; font-size: 1.4rem; }
.section { margin: 0 0 1.25rem; padding: 0.75rem 1rem 1rem; border: 1px solid #e3e6eb; border-radius: 8px; }
.section h2 { margin: 0 0 0.5rem; font-size: 1.05rem; }
.row { display: flex; gap: 0.5rem; min-height: 1rem; margin: 0.5rem 0; }
.input, .select { display: grid; gap: 0.2rem; margin: 0.5rem 0; }
.input input, .select select { padding: 0.4rem 0.5rem; border: 1px solid #aab2bf; border-radius: 6px; font: inherit; }
.toggle { display: block; margin: 0.5rem 0; }
.button { padding: 0.4rem 0.9rem; border: 1px solid #7d8796; border-radius: 6px; background: #fff; color: inherit; font: inherit; }
.button.primary { border-color: #1f5fbf; background: #1f5fbf; color: #fff; }
.button.danger { border-color: #b3261e; background: #b3261e; color: #fff; }
`

// previewPage is a whole page with the screen on it, for a file.
func previewPage(n *node) string {
	title, _ := n.Props["title"].(string)
	return "<!doctype html>\n<meta charset=\"utf-8\">\n<title>" + html.EscapeString(title) + "</title>\n<style>" + previewCSS + "</style>\n" + renderScreen(n)
}
