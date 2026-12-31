// A client's name is a label for people: "browser", "phone", or what an
// embedding page calls itself. Two browsers can have the same one, so a client
// knows its own messages by their id instead.
export interface ClientName {
  label: string;
  // id starts the id of every message and command this browser sends.
  id: string;
}

const KEY = "agentweb.client";

// clientName returns this browser's name. storage keeps its id, so after a
// reload the page still knows which messages are its own. With none, the id
// lasts as long as the page.
export function clientName(label: string, storage: Storage | null = null): ClientName {
  let id = "";
  try {
    id = storage?.getItem(KEY) ?? "";
    if (!id) {
      id = randomId();
      storage?.setItem(KEY, id);
    }
  } catch {
    // Storage is full or blocked.
  }
  return { label, id: id || randomId() };
}

export function messageId(me: ClientName): string {
  return `${me.id}.${randomId()}`;
}

export function isMine(me: ClientName, id: string): boolean {
  return id.startsWith(me.id + ".");
}

// otherClient is what to call the client labelled by, seen from me. It is
// empty for a client that gave no label.
export function otherClient(me: ClientName, by: string): string {
  if (by === "local" || by === "tui") return "terminal";
  return by && by === me.label ? `another ${by}` : by;
}

// randomId works on a page served over plain HTTP too, where crypto.randomUUID
// is missing.
function randomId(): string {
  return Array.from(crypto.getRandomValues(new Uint8Array(12)), (b) => b.toString(16).padStart(2, "0")).join("");
}
