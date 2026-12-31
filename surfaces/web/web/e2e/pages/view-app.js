// A page with its own messages and no chakra server.
import "@panyam/chakra-web/view";

const view = document.querySelector("chakra-chat-view");
window.sent = [];
for (const name of ["chat-send", "chat-ask", "chat-field", "chat-stop", "chat-dismiss", "chat-link"]) {
  view.addEventListener(name, (e) => window.sent.push([name, e.detail]));
}
