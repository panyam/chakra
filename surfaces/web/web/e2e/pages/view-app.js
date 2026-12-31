// A page with its own messages and no chakra server.
import { registerBlock, registerContent } from "@panyam/chakra-web/view";

registerBlock("shout", { draw: async ({ text }) => Object.assign(document.createElement("b"), { textContent: text.toUpperCase() }) });
registerBlock("broken", { draw: () => Promise.reject(new Error("no such shape")) });

registerContent("text/csv", {
  draw: ({ text }, { maxLines }) => {
    const table = document.createElement("table");
    for (const row of text.split("\n").slice(0, maxLines)) table.insertRow().append(...row.split(",").map((c) => Object.assign(document.createElement("td"), { textContent: c })));
    return table;
  },
});
registerContent("text/x-broken", { draw: () => Promise.reject(new Error("no such shape")) });

const view = document.querySelector("chakra-chat-view");
window.sent = [];
for (const name of ["chat-send", "chat-ask", "chat-field", "chat-stop", "chat-dismiss", "chat-link"]) {
  view.addEventListener(name, (e) => window.sent.push([name, e.detail]));
}
