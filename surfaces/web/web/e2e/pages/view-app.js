// A page with its own messages and no chakra server.
import { registerBlock } from "@panyam/chakra-web/view";

registerBlock("shout", { draw: async ({ text }) => Object.assign(document.createElement("b"), { textContent: text.toUpperCase() }) });
registerBlock("broken", { draw: () => Promise.reject(new Error("no such shape")) });

const view = document.querySelector("chakra-chat-view");
window.sent = [];
for (const name of ["chat-send", "chat-ask", "chat-field", "chat-stop", "chat-dismiss", "chat-link"]) {
  view.addEventListener(name, (e) => window.sent.push([name, e.detail]));
}
