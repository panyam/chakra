import { IslandPage, lazy, type EventBus, type LCMComponent, type Registry } from "@panyam/tsappkit";
import { hostClient, scoped, sessionFiles } from "@panyam/chakra-web";
import type { Client } from "@connectrpc/connect";
import type { HostService } from "@panyam/chakra-web";
import { createEffect, createRoot } from "solid-js";
import { createSessionsStore, type PageInfo, type SessionsStore } from "./sessions.js";
import { loadSettings } from "./settings.js";
import { clientName } from "./client-name.js";
import { createPanelStores, type PanelStores } from "./stores.js";
import { WatchStream } from "@panyam/chakra-web";
import { mobileOverlaysIsland } from "./MobileOverlays.js";
import { statusIsland } from "./StatusLine.js";
import { homeIsland } from "./HomePage.js";
import { sessionsIsland } from "./SessionsPage.js";
import { backIsland, bannerIsland } from "./SessionNav.js";
import { shareIsland } from "./ShareDialog.js";
import { statusFrom } from "./conversation.js";

// shell.go writes the page spec (#page-spec): which islands this layout mounts
// and into which [data-slot]. The registry says how to build each one. The dock
// is a lazy entry, so dockview-core loads only on the desktop layout and the
// mobile page never fetches it.

// PageContext is what a page's islands share. stores are the session page's
// panel projections, fed by one Watch subscription. On the other pages nothing
// feeds them.
export interface PageContext {
  client: Client<typeof HostService>;
  sessions: SessionsStore;
  stores: PanelStores;
}

// The names here are the ones shell.go's specFor writes, which shell_test.go
// pins; a name missing here is skipped with a console warning.
export const registry: Registry<PageContext, HTMLElement, LCMComponent, EventBus> = {
  home: (el, _island, ctx, bus) => homeIsland(el, ctx.client, ctx.sessions, bus),
  list: (el, _island, ctx, bus) => sessionsIsland(el, ctx.sessions, bus),
  back: (el, _island, ctx, bus) => backIsland(el, ctx.sessions, bus),
  banner: (el, _island, ctx, bus) => bannerIsland(el, ctx.sessions, bus),
  status: (el, _island, ctx, bus) => statusIsland(el, ctx.stores.conversation, bus),
  share: (el, _island, ctx, bus) => {
    ctx.stores.conversation.enableShare();
    return shareIsland(el, ctx.client, ctx.stores.conversation, ctx.sessions.page.sessionId, bus);
  },
  mobile: (el, _island, ctx, bus) => mobileOverlaysIsland(el, ctx.stores, bus),
  dock: lazy(() => import("./DockviewWorkspace.js")),
};

// LIST_EVERY_MS is how often a visible page reads the session list.
const LIST_EVERY_MS = 5000;

export class AgentWebPage extends IslandPage<PageContext> {
  protected registry() {
    return registry;
  }

  // The shell keeps its own [data-theme] variables and has no modal, toast or
  // theme-toggle markup, so BasePage's managers would only warn about missing
  // elements.
  protected override initializeBaseComponents(): void {}

  // Called once, before the first island mounts. On a session page the Watch
  // replays from offset 0 then follows live, fanning each event to every panel
  // projection, so a turn streamed once lands in whichever islands are mounted.
  //
  // Every call has the browser's access token, and every session call the id
  // in the URL (scoped), so the stores and the Watch stream address that
  // session without knowing about sessions. The first status call doubles as
  // the check that the session exists. When it fails, the banner says why and
  // the Watch never starts.
  protected makeContext(): PageContext {
    const storage = safeStorage();
    const { token } = loadSettings(storage);
    const base = hostClient(token);
    const page = pageInfo();
    const sessions = createSessionsStore(base, storage, page);
    const client = scoped(base, page.sessionId);
    const stores = createPanelStores(client, clientName(onPhone() ? "phone" : "browser", storage), sessionFiles(page.sessionId, token));
    const ctx = { client: base, sessions, stores };
    // Another client can add, rename or finish a session at any time.
    const refreshList = () => {
      if (!document.hidden) void sessions.refresh();
    };
    refreshList();
    setInterval(refreshList, LIST_EVERY_MS);
    document.addEventListener("visibilitychange", refreshList);
    if (page.page !== "session") return ctx;
    // A tab says which session it has.
    createRoot(() =>
      createEffect(() => {
        const title = sessions.rows.find((r) => r.id === page.sessionId)?.title;
        if (title) document.title = `${title} · agentweb`;
      }),
    );
    // The status line names the model and the session, and a turn can change
    // either (a command the model ran, a session it started); read it again
    // after each. Slash commands refresh it themselves (conversation.ts).
    const refreshStatus = () =>
      client.getStatus({}).then((st) => {
        stores.conversation.setStatus(statusFrom(st));
      });
    // Debounced, since the Watch replays a session's whole log on load.
    let pending: ReturnType<typeof setTimeout> | null = null;
    const watch = new WatchStream(client, (ev) => {
      stores.ingest(ev);
      if (ev.event.case === "turnDone") {
        if (pending) clearTimeout(pending);
        pending = setTimeout(() => {
          pending = null;
          void refreshStatus().catch(() => {});
        }, 200);
      }
    });
    window.addEventListener("beforeunload", () => watch.stop());
    void refreshStatus()
      .then(() => watch.start())
      .catch((e) => sessions.diagnose(e));
    return ctx;
  }

  // Switching layout reloads with the chosen ?layout=, which shell.go reads back
  // into the page spec.
  protected override bindSpecificEvents(): void {
    const sel = document.getElementById("layout-select") as HTMLSelectElement | null;
    sel?.addEventListener("change", () => {
      const u = new URL(location.href);
      u.searchParams.set("layout", sel.value);
      location.assign(u.toString());
    });
  }
}

// pageInfo reads what shell.go wrote on <body>. The layout is on links only
// when the URL forces one.
function pageInfo(): PageInfo {
  const d = document.body.dataset;
  const layout = new URLSearchParams(location.search).get("layout");
  return {
    page: (d.page ?? "session") as PageInfo["page"],
    product: d.product ?? "",
    base: d.base ?? "/",
    sessionId: d.sessionId ?? "",
    query: layout ? `?layout=${encodeURIComponent(layout)}` : "",
  };
}

// onPhone is true in the mobile layout, which shell.go picks for a phone.
function onPhone(): boolean {
  return document.querySelector('[data-slot="mobile"]') !== null;
}

// safeStorage returns localStorage, or null where touching it throws (some
// private modes, blocked site data). The page works without it; it just won't
// remember keys or sessions.
function safeStorage(): Storage | null {
  try {
    return window.localStorage;
  } catch {
    return null;
  }
}
