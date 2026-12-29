import { Show } from "solid-js";
import { SolidIsland } from "@panyam/tsappkit-solid";
import type { EventBus } from "@panyam/tsappkit";
import type { SessionsStore } from "./sessions.js";
import { Banner } from "./SessionsPage.js";

// backIsland fills the session page's link to the list. It counts the other
// sessions that wait for an answer, since the page doesn't show them. The shell
// writes the link itself, so it works before the script loads.
export function backIsland(el: HTMLElement, store: SessionsStore, bus: EventBus | null): SolidIsland {
  return new SolidIsland(
    "back",
    el,
    () => (
      <>
        ← Sessions
        <Show when={store.waiting() > 0}>
          <span class="topbar-back-waiting"> ({store.waiting()} waiting)</span>
        </Show>
      </>
    ),
    bus,
  );
}

// bannerIsland shows on a session page only when the page can't show its
// session.
export function bannerIsland(el: HTMLElement, store: SessionsStore, bus: EventBus | null): SolidIsland {
  return new SolidIsland("banner", el, () => <Banner store={store} />, bus);
}
