import type { Status } from "./conversation.js";

// pickerOptions is what the header's model picker lists: the session's
// connections when there is a choice to make, else nothing, and the picker
// stays hidden.
export function pickerOptions(s: Status): string[] {
  return (s.providers?.length ?? 0) >= 2 ? s.providers! : [];
}

// statusText renders the topbar line. It keeps the shell's own "connecting…"
// until getStatus answers, which always sets providers.
export function statusText(s: Status): string {
  if (!s.model && !s.session && !s.providers) return "connecting…";
  const sess = s.session ? ` · session ${s.session}` : "";
  const approvals = s.approval ? ` · approvals ${s.approval}` : "";
  return `model ${s.model || "—"}${approvals}${sess}`;
}
