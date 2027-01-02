import { describe, expect, it } from "vitest";
import { DEFAULT_VIEW, applyView, filtering, foldersOf, parseView, sortBy, viewQuery, type SessionView } from "./sessionView.js";
import type { SessionRow } from "./sessions.js";

const NOW = new Date(2026, 5, 15, 12).getTime();
const HOUR = 60 * 60_000;

const row = (id: string, r: Partial<SessionRow> & { folders?: string[] } = {}): SessionRow => {
  const { folders = [], ...rest } = r;
  return {
    id,
    title: id,
    status: "",
    updated: NOW,
    kind: "",
    product: "",
    provider: "",
    preset: "",
    sources: folders.join(", "),
    sourceIds: folders.map((f) => `/w/${f}`),
    sourceNames: folders,
    ...rest,
  };
};

const rows = [
  row("a", { title: "Fix login 10", updated: NOW - 2 * HOUR, folders: ["app/main"] }),
  row("b", { title: "fix login 9", updated: NOW - 40 * 24 * HOUR, status: "waiting", folders: ["api/main", "notes"] }),
  row("c", { title: "Write docs", updated: NOW - HOUR, status: "running" }),
  row("d", { title: "Old notes", updated: NOW - 13 * HOUR, provider: "my key" }),
];
const ids = (v: Partial<SessionView>) => applyView(rows, { ...DEFAULT_VIEW, ...v }, NOW).map((r) => r.id).join("");

describe("applyView", () => {
  it("has the last used session first by default", () => {
    expect(ids({})).toBe("cadb");
  });

  it.each([
    [{ sort: "used", desc: false }, "bdac"],
    [{ sort: "title", desc: false }, "badc"],
    [{ sort: "title", desc: true }, "cdab"],
    [{ sort: "status", desc: false }, "bcad"],
    [{ sort: "status", desc: true }, "adcb"],
    [{ sort: "folder", desc: false }, "bacd"],
    [{ sort: "folder", desc: true }, "abcd"],
    [{ sort: "provider", desc: true }, "dcab"],
  ] as [Partial<SessionView>, string][])("sorts by %o", (v, want) => {
    expect(ids(v)).toBe(want);
  });

  it.each([
    [{ q: "LOGIN" }, "ab"],
    [{ q: "main fix" }, "ab"],
    [{ q: "notes" }, "db"],
    [{ q: "my key" }, "d"],
    [{ q: "nothing" }, ""],
    [{ status: "waiting" }, "b"],
    [{ status: "idle" }, "ad"],
    [{ folder: "/w/notes" }, "b"],
    [{ used: "today" }, "ca"],
    [{ used: "7d" }, "cad"],
    [{ used: "30d" }, "cad"],
    [{ q: "fix", used: "today" }, "a"],
  ] as [Partial<SessionView>, string][])("filters by %o", (v, want) => {
    expect(ids(v)).toBe(want);
  });

  it("finds a session by its id", () => {
    expect(applyView([row("coding-1a2b", { title: "x" }), row("y")], { ...DEFAULT_VIEW, q: "1a2b" }, NOW)).toHaveLength(1);
  });

  it("leaves the given rows in their order", () => {
    ids({ sort: "title", desc: false });
    expect(rows.map((r) => r.id).join("")).toBe("abcd");
  });
});

describe("the view in the URL", () => {
  it("round-trips, and keeps the layout", () => {
    const v: SessionView = { sort: "title", desc: true, q: "fix login", status: "waiting", folder: "/w/app main", used: "7d" };
    const q = viewQuery(v, "?layout=mobile");
    expect(parseView(q)).toEqual(v);
    expect(new URLSearchParams(q).get("layout")).toBe("mobile");
    expect(viewQuery(DEFAULT_VIEW, q)).toBe("?layout=mobile");
  });

  it("is empty for the default view", () => {
    expect(viewQuery(DEFAULT_VIEW, "")).toBe("");
    expect(parseView("")).toEqual(DEFAULT_VIEW);
  });

  it("ignores values it doesn't know", () => {
    expect(parseView("?sort=-size&status=asleep&used=1y")).toEqual(DEFAULT_VIEW);
  });
});

it("sorts by a new column in its natural order, then reverses it", () => {
  const byTitle = sortBy(DEFAULT_VIEW, "title");
  expect([byTitle.sort, byTitle.desc]).toEqual(["title", false]);
  expect(sortBy(byTitle, "title").desc).toBe(true);
  expect(sortBy(byTitle, "used").desc).toBe(true);
  expect(sortBy(DEFAULT_VIEW, "used").desc).toBe(false);
});

it("knows when it can hide a session", () => {
  expect(filtering({ ...DEFAULT_VIEW, q: "  ", sort: "title" })).toBe(false);
  expect(filtering({ ...DEFAULT_VIEW, used: "7d" })).toBe(true);
});

it("lists each folder once, by name", () => {
  expect(foldersOf([...rows, row("e", { folders: ["notes"] })]).map((f) => f.name)).toEqual(["api/main", "app/main", "notes"]);
});
