import { createEffect } from "solid-js";
import { SolidIsland } from "@panyam/tsappkit-solid";
import type { ChakraChatView, ChatViewEvents } from "@panyam/chakra-web/view";
import "@panyam/chakra-web/view";
import { chatState } from "./chat-items.js";
import type { ConversationStore } from "./conversation.js";

const actions = [
  { action: "accept", label: "Approve", primary: true },
  { action: "decline", label: "Decline" },
];

// chatPanel is the session's chat, for the desktop panel and the phone tab. It
// updates for as long as the Solid owner that called it.
export function chatPanel(store: ConversationStore): ChakraChatView {
  const view = document.createElement("chakra-chat-view");
  view.files = store.files;
  const on = <K extends keyof ChatViewEvents>(name: K, fn: (detail: ChatViewEvents[K]) => void) =>
    view.addEventListener(name, (e) => fn((e as CustomEvent<ChatViewEvents[K]>).detail));
  on("chat-send", ({ text }) => void store.submit(text));
  on("chat-ask", ({ action }) => void store.respondToAsk(action as "accept" | "decline"));
  on("chat-field", ({ name, value }) => store.setAskField(name, value));
  on("chat-stop", () => void store.stop());
  on("chat-dismiss", () => store.dismissResolved());
  createEffect(() => {
    view.state = {
      ...chatState(store, { answers: true, actions }),
      dismissible: true,
      stoppable: !!store.running(),
      placeholder: `${store.awaiting() ? "Add to the running turn…" : "Message the agent…"}  (Enter to send)`,
    };
  });
  return view;
}

// chatIsland mounts the chat into el, which holds nothing else.
export function chatIsland(el: HTMLElement, store: ConversationStore): SolidIsland {
  const island = new SolidIsland("conversation", el, () => chatPanel(store), null);
  island.activate();
  return island;
}
