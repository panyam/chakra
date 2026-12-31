// Package web is the browser surface. It serves the page and the frontend
// bundle beside the server package's HostService (#701), and the frontend
// drives a running agent through that service.
package web

import (
	"embed"
	"html/template"
	"io/fs"
	"net/http"
	"strings"
)

//go:embed static
var embeddedStatic embed.FS

// staticAssets returns the /static file tree. It holds the esbuild-built
// DockView + Solid frontend. surfaces/web/web builds into this directory, and
// the directory is committed, so a plain `go build` needs no Node step.
func staticAssets() fs.FS {
	sub, err := fs.Sub(embeddedStatic, "static")
	if err != nil {
		// The embed directive guarantees the directory exists, so this cannot
		// happen at runtime. Return the root FS rather than panic.
		return embeddedStatic
	}
	return sub
}

// shellData is the server-rendered shell's template model. Page is "home",
// "list" or "session", and Profile, Base and Session say which product and
// session it shows. writeShell fills in the rest. Dockview is true on a
// session page in the desktop layout, and makes the page link the dockview
// stylesheet. Query is the ?layout= to keep on links to other pages.
type shellData struct {
	Page     string
	Profile  string
	Base     string
	Session  string
	Layout   string
	Dockview bool
	Query    string
	Spec     pageSpec
}

// pageSpec is the JSON in #page-spec, and tsappkit's IslandPage reads it. It
// lists which islands the page mounts and the [data-slot] for each. It has
// goapplib's page.Spec shape. It is written here rather than imported, so this
// module avoids goapplib's dependency graph for one struct. The island names
// must be keys of the registry in web/src/page.ts.
type pageSpec struct {
	Layout  string       `json:"layout"`
	Islands []pageIsland `json:"islands"`
}

type pageIsland struct {
	Name   string         `json:"name"`
	Slot   string         `json:"slot"`
	Config map[string]any `json:"config"`
}

// specFor lists the islands for a page and layout. The home and list pages
// are one island each, the same in both layouts. A session page has the topbar's
// back link, status line and Share button, and a banner for when it can't show the session.
// Its panels are in the dock on a desktop and in the mobile overlays on a
// phone.
func specFor(page, layout string) pageSpec {
	names := []string{page}
	if page == "session" {
		names = []string{"back", "status", "share", "banner", "dock"}
		if layout == "mobile" {
			names[4] = "mobile"
		}
	}
	spec := pageSpec{Layout: layout}
	for _, n := range names {
		spec.Islands = append(spec.Islands, pageIsland{Name: n, Slot: n, Config: map[string]any{}})
	}
	return spec
}

// shellTemplate renders the goapplib/diffpp shell pattern with the stdlib
// html/template, so this one static page needs no goapplib/templar dependency.
// The page is self-contained. It links the esbuild bundle from /static/ and
// lays out the island holes that the frontend adopts. The CSS is inlined, so
// the surface is one file to serve. The CSS is theme-aware, through
// prefers-color-scheme for light and dark and through a forced data-theme.
// The page spec's islands mount into the [data-slot] elements.
var shellTemplate = template.Must(template.New("shell").Parse(shellHTML))

// writeShell renders the page d describes, in the layout pickLayout chooses.
// The session page's layout <select> switches layouts through ?layout=.
func writeShell(w http.ResponseWriter, r *http.Request, d shellData) {
	d.Layout = pickLayout(r)
	d.Dockview = d.Page == "session" && d.Layout == "dockview"
	d.Spec = specFor(d.Page, d.Layout)
	if r.URL.Query().Get("layout") == d.Layout {
		d.Query = "?layout=" + d.Layout
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = shellTemplate.Execute(w, d)
}

// pickLayout reads ?layout=. With none, it picks mobile for a phone's user
// agent and dockview otherwise. Every major mobile browser's user agent
// contains "Mobi". The layout select and the mobile More drawer pass ?layout=
// explicitly, so either layout can be forced on any device.
func pickLayout(r *http.Request) string {
	switch r.URL.Query().Get("layout") {
	case "mobile":
		return "mobile"
	case "dockview":
		return "dockview"
	}
	if strings.Contains(r.UserAgent(), "Mobi") {
		return "mobile"
	}
	return "dockview"
}

const shellHTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover">
<title>agentweb — mcpkit</title>
{{if .Dockview}}<link rel="stylesheet" href="/static/dockview.css">{{end}}
<style>
:root {
  --bg: #ffffff; --fg: #1a1a1a; --muted: #6b7280; --line: #e5e7eb;
  --panel: #f8fafc; --accent: #2563eb; --user: #eef2ff; --sys: #fff7ed; --err: #b91c1c;
}
@media (prefers-color-scheme: dark) {
  :root {
    --bg: #0f1115; --fg: #e6e6e6; --muted: #9aa1ac; --line: #262b33;
    --panel: #161a20; --accent: #60a5fa; --user: #1b2130; --sys: #2a2015; --err: #f87171;
  }
}
:root[data-theme="light"] { --bg:#fff; --fg:#1a1a1a; --muted:#6b7280; --line:#e5e7eb; --panel:#f8fafc; --user:#eef2ff; --sys:#fff7ed; }
:root[data-theme="dark"] { --bg:#0f1115; --fg:#e6e6e6; --muted:#9aa1ac; --line:#262b33; --panel:#161a20; --user:#1b2130; --sys:#2a2015; }
* { box-sizing: border-box; }
html, body { height: 100%; margin: 0; }
body { font: 14px/1.5 system-ui, -apple-system, sans-serif; background: var(--bg); color: var(--fg); display: flex; flex-direction: column; }
.topbar { display: flex; align-items: center; gap: 1rem; padding: .5rem .9rem; border-bottom: 1px solid var(--line); background: var(--panel); }
.topbar-brand { font-weight: 600; letter-spacing: .2px; color: inherit; text-decoration: none; white-space: nowrap; }
.topbar-back { color: var(--accent); text-decoration: none; white-space: nowrap; }
.topbar-back-waiting { color: #d97706; font-weight: 600; }
body[data-page="session"][data-layout="mobile"] .topbar-brand { display: none; }
.topbar-status { color: var(--muted); font-size: 12px; flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.topbar label { white-space: nowrap; }
.topbar-select { background: var(--bg); color: var(--fg); border: 1px solid var(--line); border-radius: 6px; padding: .2rem .4rem; }
#workspace { flex: 1; min-height: 0; display: flex; flex-direction: column; }
/* DockView chrome */
.ws-north { display: flex; align-items: center; justify-content: space-between; padding: .3rem .7rem; border-bottom: 1px solid var(--line); color: var(--muted); font-size: 12px; }
#dockview-container { flex: 1; min-height: 0; }
.ws-dock-panel { height: 100%; background: var(--bg); }
.dock-menu { position: relative; }
.dock-menu-btn { background: var(--bg); color: var(--fg); border: 1px solid var(--line); border-radius: 6px; padding: .15rem .5rem; cursor: pointer; }
.dock-menu-list { position: absolute; right: 0; top: 100%; margin-top: 4px; background: var(--panel); border: 1px solid var(--line); border-radius: 6px; min-width: 160px; z-index: 20; box-shadow: 0 6px 20px rgba(0,0,0,.15); }
.dock-menu-item { display: block; width: 100%; text-align: left; background: none; border: 0; color: var(--fg); padding: .4rem .6rem; cursor: pointer; }
.dock-menu-item:hover { background: var(--line); }
/* Conversation panel */
.conv { display: flex; flex-direction: column; height: 100%; }
.conv-compose { flex: none; }
.conv-log { flex: 1; min-height: 0; overflow-y: auto; padding: 1rem; display: flex; flex-direction: column; gap: .8rem; }
.conv-turn { display: flex; flex-direction: column; gap: .2rem; max-width: 46rem; }
.conv-role { font-size: 11px; text-transform: uppercase; letter-spacing: .5px; color: var(--muted); }
.conv-text { white-space: pre-wrap; padding: .5rem .7rem; border-radius: 8px; border: 1px solid var(--line); background: var(--panel); }
.conv-user { align-self: flex-end; align-items: flex-end; }
.conv-user .conv-text { background: var(--user); }
.conv-system .conv-text { background: var(--sys); font-size: 13px; }
.conv-streaming .conv-text { border-style: dashed; }
.conv-activity { color: var(--muted); font-size: 12px; font-style: italic; }
.conv-error { color: var(--err); font-size: 13px; }
.conv-from { color: var(--muted); font-size: 10px; text-transform: none; letter-spacing: 0; font-style: italic; }
.conv-resolved { display: flex; align-items: center; gap: .5rem; align-self: center; color: var(--muted); font-size: 12px; font-style: italic; padding: .1rem .2rem; }
.conv-resolved-dismiss { border: 0; background: none; color: var(--muted); cursor: pointer; font-size: 12px; line-height: 1; padding: 0 .2rem; }
.conv-ask { border-top: 1px solid var(--line); background: var(--sys); padding: .7rem 1rem; display: flex; flex-direction: column; gap: .5rem; min-height: 0; max-height: 75%; }
.conv-ask > * { flex: none; }
.conv-ask > .conv-ask-msg { flex: 0 1 auto; min-height: 0; overflow-y: auto; }
.conv-ask-msg { font-weight: 500; white-space: pre-wrap; overflow-wrap: anywhere; }
.conv-ask-actions { display: flex; gap: .5rem; }
.conv-ask-fields { display: flex; flex-wrap: wrap; gap: .3rem 1rem; }
.conv-ask-field { display: flex; align-items: center; gap: .35rem; cursor: pointer; }
.conv-approve, .conv-decline { border: 1px solid var(--line); border-radius: 6px; padding: .3rem .8rem; cursor: pointer; }
.conv-approve { background: var(--accent); color: #fff; border-color: var(--accent); }
.conv-decline { background: var(--bg); color: var(--fg); }
.conv-compose { display: flex; gap: .5rem; align-items: flex-end; padding: .7rem 1rem; border-top: 1px solid var(--line); background: var(--panel); }
.conv-ta { flex: 1; resize: none; font: inherit; padding: .5rem .6rem; border: 1px solid var(--line); border-radius: 8px; background: var(--bg); color: var(--fg); }
.conv-send { width: 38px; height: 38px; border-radius: 50%; border: 0; background: var(--accent); color: #fff; font-size: 18px; cursor: pointer; }
.conv-send:disabled { opacity: .4; cursor: default; }
.conv-stop { flex: none; width: 38px; height: 38px; border-radius: 50%; border: 1px solid var(--line); background: var(--bg); color: var(--fg); font-size: 14px; cursor: pointer; }
/* Observability panels (#1198) */
.obs { display: flex; flex-direction: column; height: 100%; min-height: 0; font-size: 13px; }
.obs-list { flex: 1; min-height: 0; overflow-y: auto; padding: .5rem .4rem; display: flex; flex-direction: column; gap: 2px; }
.obs-empty { color: var(--muted); font-size: 12px; padding: 1rem; line-height: 1.5; }
/* Sub-agent tree */
.sa-row { display: flex; align-items: baseline; gap: .5rem; padding: .2rem .4rem; border-radius: 6px; }
.sa-row:hover { background: var(--panel); }
.sa-dot { font-size: 11px; width: 1em; }
.sa-idle { color: var(--muted); }
.sa-running { color: var(--accent); }
.sa-done { color: #16a34a; }
.sa-error { color: var(--err); }
.sa-name { font-weight: 600; }
.sa-tools { font-size: 11px; color: var(--muted); border: 1px solid var(--line); border-radius: 999px; padding: 0 .4rem; }
.sa-activity { color: var(--muted); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
/* Timeline */
.tl-filter { display: flex; align-items: center; gap: .5rem; padding: .5rem .6rem; border-bottom: 1px solid var(--line); background: var(--panel); }
.tl-filter-label { font-size: 11px; text-transform: uppercase; letter-spacing: .5px; color: var(--muted); }
.tl-select { background: var(--bg); color: var(--fg); border: 1px solid var(--line); border-radius: 6px; padding: .15rem .4rem; }
.tl-row { display: flex; gap: .5rem; align-items: baseline; padding: .15rem .4rem; }
.tl-kind { font-family: ui-monospace, SFMono-Regular, Menlo, monospace; font-size: 11px; color: var(--accent); min-width: 9rem; }
.tl-summary { color: var(--fg); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
/* Memory */
.mem-head { display: flex; align-items: center; justify-content: space-between; padding: .5rem .6rem; border-bottom: 1px solid var(--line); background: var(--panel); }
.mem-title { font-weight: 600; }
.mem-refresh { background: var(--bg); color: var(--fg); border: 1px solid var(--line); border-radius: 6px; padding: .2rem .6rem; cursor: pointer; }
.mem-refresh:disabled { opacity: .5; cursor: default; }
.mem-summary { padding: .5rem .6rem; }
.mem-pre { white-space: pre-wrap; margin: 0; font-size: 12px; }
.mem-section-label { font-size: 11px; text-transform: uppercase; letter-spacing: .5px; color: var(--muted); padding: .4rem .6rem 0; }
.mem-compactions { flex: 0 1 auto; }
.mem-row { display: flex; gap: .5rem; align-items: baseline; padding: .2rem .4rem; }
.mem-badge { font-size: 11px; color: var(--accent); border: 1px solid var(--line); border-radius: 999px; padding: 0 .4rem; }
.mem-saved { color: #16a34a; }
/* Tools & offload */
.tool-banner { padding: .35rem .6rem; background: var(--sys); color: var(--fg); font-size: 12px; border-bottom: 1px solid var(--line); }
.tool-row { border-bottom: 1px solid var(--line); }
.tool-head { display: flex; gap: .5rem; align-items: baseline; padding: .3rem .5rem; cursor: pointer; }
.tool-head:hover { background: var(--panel); }
.tool-status { font-size: 10px; text-transform: uppercase; letter-spacing: .3px; border-radius: 4px; padding: 0 .35rem; border: 1px solid var(--line); }
.tool-ok { color: #16a34a; }
.tool-error, .tool-unavailable { color: var(--err); }
.tool-running { color: var(--accent); }
.tool-denied, .tool-cancelled { color: var(--muted); }
.tool-name { font-weight: 600; }
.tool-offload { font-size: 11px; color: var(--accent); border: 1px solid var(--accent); border-radius: 999px; padding: 0 .4rem; }
.tool-preview { color: var(--muted); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.tool-detail { padding: .2rem .7rem .5rem; }
.tool-detail-label { font-size: 11px; text-transform: uppercase; letter-spacing: .5px; color: var(--muted); margin-top: .3rem; }
.tool-proc { font-size: 11px; color: var(--muted); border: 1px solid var(--line); border-radius: 999px; padding: 0 .4rem; white-space: nowrap; }
.tool-live { white-space: pre-wrap; word-break: break-word; margin: 0 .5rem .4rem; padding: .3rem .45rem; max-height: 14em; overflow: auto; font-size: 12px; font-family: ui-monospace, SFMono-Regular, Menlo, monospace; background: var(--panel); border: 1px solid var(--line); border-radius: 4px; }
.tool-term { margin: 0 .5rem .4rem; padding: .3rem; height: 18em; overflow: hidden; background: #000; border-radius: 4px; }
.tool-pre { white-space: pre-wrap; word-break: break-word; margin: .1rem 0 0; font-size: 12px; font-family: ui-monospace, SFMono-Regular, Menlo, monospace; }
/* Budget gauges */
.obs-budget { padding: .8rem .7rem; gap: .8rem; }
.bg-tiles { display: grid; grid-template-columns: repeat(2, 1fr); gap: .5rem; }
.bg-tile { border: 1px solid var(--line); border-radius: 10px; background: var(--panel); padding: .6rem; }
.bg-value { font-size: 20px; font-weight: 700; }
.bg-label { font-size: 11px; text-transform: uppercase; letter-spacing: .5px; color: var(--muted); }
.bg-bar-label, .bg-last { font-size: 12px; color: var(--muted); }
.bg-bar { display: flex; height: 12px; border-radius: 999px; overflow: hidden; border: 1px solid var(--line); }
.bg-bar-in { background: var(--accent); }
.bg-bar-out { background: #16a34a; }
/* Home and session list pages */
.page { flex: 1; min-height: 0; overflow-y: auto; }
.ss { width: 100%; max-width: 46rem; margin: 0 auto; padding: .6rem .3rem 2rem; font-size: 14px; }
.ss-title { font-size: 18px; margin: 0; padding: .4rem .6rem; }
.ss a.ss-row-main { text-decoration: none; }
.ss-banner { margin: .6rem; padding: .6rem .7rem; border-radius: 8px; background: var(--sys); border: 1px solid var(--line); }
.ss-error { margin: .4rem .6rem; color: var(--err); font-size: 12px; overflow-wrap: anywhere; }
.ss-head { display: flex; align-items: center; justify-content: space-between; padding: .4rem .6rem 0 0; }
.ss-sources { margin: .5rem .6rem; padding: .4rem .7rem .5rem; border: 1px solid var(--line); border-radius: 8px; min-width: 0; }
.ss-sources legend { padding: 0 .3rem; font-size: 12px; color: var(--muted); }
.ss-source { display: flex; align-items: center; gap: .5rem; padding: .3rem 0; cursor: pointer; }
.ss-source .ss-name { flex: none; max-width: 60%; }
.ss-source .ss-sub { flex: 1; min-width: 0; }
.ss-inuse { flex: 0 1 auto; min-width: 0; font-size: 12px; color: var(--warn, #b7791f); overflow-wrap: anywhere; }
.ss-row { display: flex; align-items: center; gap: .5rem; padding: .3rem .6rem; }
.ss-row-main { flex: 1; min-width: 0; display: flex; flex-direction: column; align-items: flex-start; background: none; border: 0; color: var(--fg); font: inherit; text-align: left; padding: .2rem 0; cursor: pointer; }
.ss-name { font-weight: 600; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; max-width: 100%; }
.ss-sub { font-size: 12px; color: var(--muted); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; max-width: 100%; }
.st { width: 100%; border-collapse: collapse; }
.st th, .st td { padding: .3rem .6rem; text-align: left; }
.st thead { border-bottom: 1px solid var(--line); }
.st-title { width: 100%; max-width: 0; }
.st-cell { max-width: 18rem; font-size: 12px; color: var(--muted); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.st-actions { white-space: nowrap; }
.st-actions .ss-btn + .ss-btn { margin-left: .4rem; }
.st-sort { background: none; border: 0; padding: 0; color: var(--muted); font: inherit; font-size: 12px; white-space: nowrap; cursor: pointer; }
.st-sort::after { content: "↓"; visibility: hidden; margin-left: .25rem; }
.st th[aria-sort="ascending"] .st-sort::after { content: "↑"; visibility: visible; }
.st th[aria-sort="descending"] .st-sort::after { visibility: visible; }
.st [data-status="running"] .ss-name::before, .st [data-status="waiting"] .ss-name::before { content: ""; display: inline-block; width: 8px; height: 8px; margin-right: .4rem; border-radius: 50%; background: var(--accent); }
.st [data-status="waiting"] .ss-name::before { background: #d97706; }
.st-controls { display: flex; flex-wrap: wrap; align-items: center; gap: .5rem .7rem; padding: .5rem .6rem; }
.st-controls label { display: flex; align-items: center; gap: .3rem; min-width: 0; font-size: 12px; color: var(--muted); }
.st-controls select { min-width: 0; max-width: 14rem; font-size: 13px; padding: .25rem .4rem; }
.st-search { flex: 1 1 12rem; min-width: 0; }
.st-count { display: flex; align-items: center; gap: .5rem; white-space: nowrap; }
.st-narrow, .st-controls label.st-narrow { display: none; }
@media (max-width: 640px) {
  .st thead, .st-cell, .st-wide { display: none; }
  .st-narrow { display: inline; }
  .st-controls label.st-narrow { display: flex; }
  .st-search { flex-basis: 100%; font-size: 16px; }
}
.ss-form { display: flex; flex-direction: column; gap: .4rem; padding: .4rem .6rem .6rem; }
.ss-field { display: flex; flex-direction: column; gap: .15rem; font-size: 12px; color: var(--muted); }
.ss-input { font: inherit; font-size: 14px; color: var(--fg); background: var(--bg); border: 1px solid var(--line); border-radius: 6px; padding: .4rem .5rem; }
.ss-btn { background: var(--bg); color: var(--fg); border: 1px solid var(--line); border-radius: 6px; padding: .35rem .7rem; font: inherit; font-size: 13px; cursor: pointer; }
.ss-btn:disabled { opacity: .5; cursor: default; }
.ss-primary { background: var(--accent); color: #fff; border-color: var(--accent); }
.ss-danger { color: #fff; background: #c0362c; border-color: #c0362c; }
.ss-rename { flex: 1; min-width: 0; display: flex; gap: .4rem; }
.ss-rename .ss-input { flex: 1; min-width: 0; }
.ss-note { margin: .6rem; font-size: 12px; color: var(--muted); }
.sh { width: min(44rem, calc(100vw - 1.5rem)); max-height: calc(100dvh - 1.5rem); padding: 0; border: 1px solid var(--line); border-radius: 10px; background: var(--bg); color: var(--fg); }
.sh::backdrop { background: rgba(0,0,0,.45); }
.sh-body { padding: .9rem 1rem; }
.sh-head { display: flex; align-items: center; justify-content: space-between; gap: 1rem; }
.sh-head h2 { font-size: 16px; margin: 0; }
.sh-links { display: flex; flex-wrap: wrap; justify-content: center; gap: 1.5rem; margin: 1rem 0; }
.sh-link { width: 17rem; max-width: 100%; display: flex; flex-direction: column; align-items: center; gap: .5rem; }
.sh-link a { font-size: 12px; color: var(--accent); overflow-wrap: anywhere; text-align: center; }
.sh-code { width: 100%; aspect-ratio: 1; }
.sh-warning { margin: 0; font-size: 13px; color: var(--warn, #b7791f); }
/* Mobile: the chat is the hero, a bottom bar switches panels, More holds the rest */
body[data-layout="mobile"] .topbar label { display: none; }
.mw { display: flex; flex-direction: column; height: 100%; min-height: 0; position: relative; }
.mw-backbar { display: flex; align-items: center; gap: .6rem; padding: .4rem .6rem; border-bottom: 1px solid var(--line); background: var(--panel); }
.mw-back { background: none; border: 0; color: var(--accent); font: inherit; padding: .3rem .2rem; cursor: pointer; }
.mw-backbar-title { font-weight: 600; }
.mw-content { flex: 1; min-height: 0; position: relative; }
.mw-pane { position: absolute; inset: 0; display: flex; flex-direction: column; overflow-y: auto; background: var(--bg); }
.mw-pane[hidden] { display: none; }
.mw-tabbar { display: flex; border-top: 1px solid var(--line); background: var(--panel); padding-bottom: env(safe-area-inset-bottom); }
.mw-tab { flex: 1; position: relative; background: none; border: 0; color: var(--muted); font: inherit; font-size: 13px; padding: .7rem .2rem; cursor: pointer; }
.mw-tab.active { color: var(--accent); font-weight: 600; box-shadow: inset 0 2px 0 var(--accent); }
.mw-dot { display: inline-block; width: 7px; height: 7px; border-radius: 50%; background: var(--accent); margin-left: .3rem; vertical-align: super; }
.mw-scrim { position: absolute; inset: 0; background: rgba(0,0,0,.35); z-index: 10; }
.mw-sheet { position: absolute; left: 0; right: 0; bottom: 0; z-index: 11; display: flex; flex-direction: column; background: var(--panel); border-top: 1px solid var(--line); border-radius: 14px 14px 0 0; padding: .5rem 0 calc(.5rem + env(safe-area-inset-bottom)); box-shadow: 0 -6px 20px rgba(0,0,0,.15); }
.mw-sheet-item { display: block; text-align: left; background: none; border: 0; color: var(--fg); font: inherit; font-size: 15px; padding: .85rem 1.2rem; text-decoration: none; cursor: pointer; }
.mw-sheet-item:hover { background: var(--line); }
</style>
</head>
<body data-page="{{.Page}}" data-layout="{{.Layout}}"{{if .Profile}} data-profile="{{.Profile}}"{{end}}{{if .Base}} data-base="{{.Base}}"{{end}}{{if .Session}} data-session-id="{{.Session}}"{{end}}>
<div class="topbar">
  <a class="topbar-brand" href="/{{.Query}}">agentweb{{if .Profile}} · {{.Profile}}{{end}}</a>
{{if eq .Page "session"}}
  <a class="topbar-back" href="{{.Base}}sessions{{.Query}}" data-slot="back">← Sessions</a>
  <span class="topbar-status" data-slot="status">connecting…</span>
  <span data-slot="share"></span>
  <label>Layout
    <select id="layout-select" class="topbar-select">
      <option value="dockview"{{if .Dockview}} selected{{end}}>Desktop (DockView)</option>
      <option value="mobile"{{if not .Dockview}} selected{{end}}>Mobile</option>
    </select>
  </label>
{{end}}
</div>
{{if eq .Page "session"}}
<div data-slot="banner"></div>
<div id="workspace" data-layout="{{.Layout}}"{{if not .Dockview}} data-slot="mobile"{{end}}>
{{if .Dockview}}
  <div class="ws-north"><span>Conversation workspace</span><div id="dock-menu" class="dock-menu"></div></div>
  <div id="dockview-container" data-slot="dock"></div>
{{end}}
</div>
{{else}}
<main class="page" data-slot="{{.Page}}"></main>
{{end}}
<script type="application/json" id="page-spec">{{.Spec}}</script>
<script type="module" src="/static/app.js"></script>
</body>
</html>
`
