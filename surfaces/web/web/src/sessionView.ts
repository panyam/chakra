import type { SessionRow } from "./sessions.js";

// SortKey is a column that the session list sorts by.
export type SortKey = "title" | "status" | "folder" | "provider" | "used";

export type StatusFilter = "" | "waiting" | "running" | "idle";
export type UsedFilter = "" | "today" | "7d" | "30d";

// SessionView is how the reader wants the list: its order, and which sessions
// it shows. An empty filter lets every session through.
export interface SessionView {
  sort: SortKey;
  desc: boolean;
  q: string;
  status: StatusFilter;
  // folder is a source's id. Two folders can share a name.
  folder: string;
  used: UsedFilter;
}

export const DEFAULT_VIEW: SessionView = { sort: "used", desc: true, q: "", status: "", folder: "", used: "" };

const SORT_KEYS: SortKey[] = ["title", "status", "folder", "provider", "used"];
const STATUSES: StatusFilter[] = ["waiting", "running", "idle"];
const USED: UsedFilter[] = ["today", "7d", "30d"];

const oneOf = <T extends string>(all: T[], v: string | null): T | undefined => all.find((x) => x === v);

// parseView reads a view from a URL's query. A value it doesn't know counts as
// not given, so an old or mistyped link still shows a list.
export function parseView(search: string): SessionView {
  const p = new URLSearchParams(search);
  const order = p.get("sort") ?? "";
  const sort = oneOf(SORT_KEYS, order.replace(/^-/, ""));
  return {
    ...(sort ? { sort, desc: order.startsWith("-") } : { sort: DEFAULT_VIEW.sort, desc: DEFAULT_VIEW.desc }),
    q: p.get("q") ?? "",
    status: oneOf(STATUSES, p.get("status")) ?? "",
    folder: p.get("folder") ?? "",
    used: oneOf(USED, p.get("used")) ?? "",
  };
}

// viewQuery writes a view into a URL's query, and returns "" for an empty one.
// It leaves out the defaults, and keeps other parameters such as ?layout=.
export function viewQuery(view: SessionView, search: string): string {
  const p = new URLSearchParams(search);
  // Always in this order, so one view has one URL.
  const set = (k: string, v: string) => {
    p.delete(k);
    if (v) p.set(k, v);
  };
  const isDefault = view.sort === DEFAULT_VIEW.sort && view.desc === DEFAULT_VIEW.desc;
  set("sort", isDefault ? "" : (view.desc ? "-" : "") + view.sort);
  set("q", view.q.trim());
  set("status", view.status);
  set("folder", view.folder);
  set("used", view.used);
  const q = p.toString();
  return q ? `?${q}` : "";
}

// sortBy is the view after a click on a column's header. The first click sorts
// by the column, and the next ones reverse it. Last used starts at the newest.
export function sortBy(view: SessionView, key: SortKey): SessionView {
  return { ...view, sort: key, desc: view.sort === key ? !view.desc : key === "used" };
}

// filtering says whether the view can hide a session.
export function filtering(view: SessionView): boolean {
  return !!(view.q.trim() || view.status || view.folder || view.used);
}

// applyView returns the rows that the view shows, in its order. Rows that tie
// have the most recent first. A row with nothing in the sorted column goes
// last in both directions.
export function applyView(rows: readonly SessionRow[], view: SessionView, now = Date.now()): SessionRow[] {
  const words = view.q.toLowerCase().split(/\s+/).filter(Boolean);
  const since = usedSince(view.used, now);
  const shown = rows.filter((r) => {
    if (view.status && (r.status || "idle") !== view.status) return false;
    if (view.folder && !r.sourceIds.includes(view.folder)) return false;
    if (r.updated < since) return false;
    const text = [r.title, r.sources, r.provider, r.kind, r.id].join("\n").toLowerCase();
    return words.every((w) => text.includes(w));
  });
  const sign = view.desc ? -1 : 1;
  return shown.sort((a, b) => {
    const [x, y] = [sortValue(a, view.sort), sortValue(b, view.sort)];
    if (!x !== !y) return x ? -1 : 1;
    return sign * compare(x, y) || b.updated - a.updated;
  });
}

// foldersOf is every folder that the rows work on, by name.
export function foldersOf(rows: readonly SessionRow[]): { id: string; name: string }[] {
  const names = new Map<string, string>();
  for (const r of rows) r.sourceIds.forEach((id, i) => names.set(id, r.sourceNames[i]));
  return [...names].map(([id, name]) => ({ id, name })).sort((a, b) => compare(a.name, b.name));
}

// A session that waits needs the reader, so it sorts first.
const STATUS_RANK = { waiting: 1, running: 2, "": 3 };

function sortValue(r: SessionRow, key: SortKey): string | number {
  switch (key) {
    case "title":
      return r.title;
    case "status":
      return STATUS_RANK[r.status];
    case "folder":
      return r.sources;
    case "provider":
      return r.provider;
    case "used":
      return r.updated;
  }
}

function compare(a: string | number, b: string | number): number {
  if (typeof a === "number" && typeof b === "number") return a - b;
  return String(a).localeCompare(String(b), undefined, { numeric: true, sensitivity: "base" });
}

const DAY = 24 * 60 * 60_000;

function usedSince(used: UsedFilter, now: number): number {
  switch (used) {
    case "today":
      return new Date(now).setHours(0, 0, 0, 0);
    case "7d":
      return now - 7 * DAY;
    case "30d":
      return now - 30 * DAY;
    default:
      return 0;
  }
}
