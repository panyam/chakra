import { For, createSignal } from "solid-js";
import { SolidIsland } from "@panyam/tsappkit-solid";
import type { EventBus } from "@panyam/tsappkit";
import type { Client } from "@connectrpc/connect";
import type { HostService, ProfileInfo } from "@panyam/chakra-web";
import { countText, productsOf } from "./products.js";
import type { SessionsStore } from "./sessions.js";
import { Banner } from "./SessionsPage.js";

// homeIsland lists the server's products, each a link to its sessions. The
// server redirects past this page when it has one product.
export function homeIsland(el: HTMLElement, client: Client<typeof HostService>, store: SessionsStore, bus: EventBus | null): SolidIsland {
  const [profiles, setProfiles] = createSignal<ProfileInfo[]>([]);
  client.listProfiles({}).then((r) => setProfiles(r.profiles), store.diagnose);
  return new SolidIsland(
    "home",
    el,
    () => (
      <div class="ss">
        <Banner store={store} />
        <For each={productsOf(profiles(), store.rows, store.page.query)}>
          {(p) => (
            <div class="ss-row">
              <a class="ss-row-main" href={p.href}>
                <span class="ss-name">{p.title}</span>
                <span class="ss-sub">{[p.description, countText(p)].filter(Boolean).join(" · ")}</span>
              </a>
            </div>
          )}
        </For>
      </div>
    ),
    bus,
  );
}
