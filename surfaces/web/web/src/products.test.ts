import { describe, expect, it } from "vitest";
import { countText, productsOf } from "./products.js";
import type { SessionRow } from "./sessions.js";

const row = (id: string, product: string, status: SessionRow["status"] = ""): SessionRow => ({ id, title: id, status, updated: 0, kind: product, product, provider: "", preset: "", sources: "", sourceIds: [], sourceNames: [] });

describe("the home page (#728)", () => {
  it("counts each product's sessions and skips a product with no pages", () => {
    const products = [
      { name: "chat", path: "/chat/", title: "Chat", description: "" },
      { name: "coding", path: "/code/", title: "", description: "Edits files" },
      { name: "element", path: "", title: "", description: "" },
    ];
    const rows = [row("a", ""), row("b", "", "waiting"), row("coding-1", "coding", "running")];
    expect(productsOf(products, rows, "?layout=mobile")).toEqual([
      { title: "Chat", description: "", href: "/chat/sessions?layout=mobile", sessions: 2, waiting: 1 },
      { title: "coding", description: "Edits files", href: "/code/sessions?layout=mobile", sessions: 1, waiting: 0 },
    ]);
  });

  it("says the counts", () => {
    expect(countText({ sessions: 0, waiting: 0 })).toBe("0 sessions");
    expect(countText({ sessions: 1, waiting: 1 })).toBe("1 session · 1 waiting for an answer");
  });
});
