import { For, Show, createEffect, createSignal } from "solid-js";
import { SolidIsland } from "@panyam/tsappkit-solid";
import type { EventBus } from "@panyam/tsappkit";
import { ConnectError, type Client } from "@connectrpc/connect";
import { LinkReach, type GetSessionLinksResponse, type HostService } from "@panyam/chakra-web";
import { encode } from "uqr";
import type { ConversationStore } from "./conversation.js";

// Code draws url as a QR code. It is black on white in either theme, because
// scanners expect that.
function Code(props: { url: string }) {
  const code = () => encode(props.url, { ecc: "L", border: 2 });
  const path = () =>
    code()
      .data.flatMap((row, y) => row.map((dark, x) => (dark ? `M${x} ${y}h1v1h-1z` : "")))
      .join("");
  return (
    <svg class="sh-code" role="img" aria-label={`QR code for ${props.url}`} viewBox={`0 0 ${code().size} ${code().size}`} shape-rendering="crispEdges">
      <rect width="100%" height="100%" fill="#fff" />
      <path d={path()} fill="#000" />
    </svg>
  );
}

// copyText works on a page opened by IP address too, where the browser has no
// clipboard API because the page isn't on HTTPS. It returns false when the
// browser refuses. near is where the helper goes, since a modal dialog makes
// the rest of the page unselectable.
async function copyText(text: string, near: HTMLElement): Promise<boolean> {
  if (navigator.clipboard) {
    return navigator.clipboard.writeText(text).then(
      () => true,
      () => false,
    );
  }
  const area = document.createElement("textarea");
  area.value = text;
  area.readOnly = true;
  area.style.position = "fixed";
  area.style.opacity = "0";
  near.append(area);
  area.select();
  const ok = document.execCommand("copy");
  area.remove();
  return ok;
}

function warning(r: GetSessionLinksResponse): string {
  if (r.tokenRequired) return "The page asks for the server's access token. The links don't contain it.";
  if (r.links.some((l) => l.reach === LinkReach.PUBLIC))
    return "Anyone who has a link controls this session, and a public one works from anywhere. There is no sign-in.";
  return "Anyone on your network who has a link controls this session.";
}

function Share(props: { client: Client<typeof HostService>; store: ConversationStore; sessionId: string }) {
  const [links, setLinks] = createSignal<GetSessionLinksResponse | null>(null);
  const [error, setError] = createSignal("");
  const [copied, setCopied] = createSignal("");
  let dialog!: HTMLDialogElement;

  // The addresses can change while the page is open, so each opening asks.
  const open = async () => {
    setLinks(null);
    setError("");
    setCopied("");
    if (!dialog.open) dialog.showModal();
    try {
      setLinks(await props.client.getSessionLinks({ sessionId: props.sessionId, origin: location.origin }));
    } catch (e) {
      setError(ConnectError.from(e).rawMessage);
    }
  };
  createEffect(() => {
    if (props.store.shareAsked()) void open();
  });

  return (
    <>
      <button type="button" class="ss-btn" onClick={() => void open()}>
        Share
      </button>
      <dialog
        ref={dialog}
        class="sh"
        aria-label="Share this session"
        onClick={(e) => {
          if (e.target === dialog) dialog.close(); // the backdrop
        }}
      >
        <div class="sh-body">
          <div class="sh-head">
            <h2>Open this session on another device</h2>
            <button type="button" class="ss-btn" onClick={() => dialog.close()}>
              Close
            </button>
          </div>
          <Show when={error()}>{(e) => <div class="ss-error">{e()}</div>}</Show>
          <Show when={links()}>
            {(r) => (
              <Show
                when={r().links.length > 0}
                fallback={
                  <p>
                    Only this machine can open this server. Start it on every interface, as in <code>agentweb --addr :8090</code>, or give its public
                    address with <code>--public-url</code>.
                  </p>
                }
              >
                <div class="sh-links">
                  <For each={r().links}>
                    {(l) => (
                      <div class="sh-link">
                        <div class="ss-sub">{l.reach === LinkReach.PUBLIC ? "Public" : "Your network"}</div>
                        <Code url={l.url} />
                        <a href={l.url}>{l.url}</a>
                        <button type="button" class="ss-btn" onClick={() => void copyText(l.url, dialog).then((ok) => setCopied(ok ? l.url : ""))}>
                          {copied() === l.url ? "Copied" : "Copy link"}
                        </button>
                      </div>
                    )}
                  </For>
                </div>
                <p class="sh-warning">{warning(r())}</p>
              </Show>
            )}
          </Show>
        </div>
      </dialog>
    </>
  );
}

// shareIsland is the session page's Share button and its dialog. Typing
// /share in the chat opens the same dialog.
export function shareIsland(
  el: HTMLElement,
  client: Client<typeof HostService>,
  store: ConversationStore,
  sessionId: string,
  bus: EventBus | null,
): SolidIsland {
  return new SolidIsland("share", el, () => <Share client={client} store={store} sessionId={sessionId} />, bus);
}
