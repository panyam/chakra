import type { SessionMessage } from "@panyam/chakra-web";

// sessionMessageText is a message from another session as one line. It starts
// with who sent it, so nobody takes it for the user's words.
export function sessionMessageText(m: SessionMessage): string {
  const from = m.from?.title || m.from?.sessionId || "another session";
  return `message from ${from}: ${[m.event, m.text].filter(Boolean).join(" ")}`;
}
