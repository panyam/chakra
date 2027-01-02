import type { ProductInfo } from "@panyam/chakra-web";
import type { SessionRow } from "./sessions.js";

// Product is one card on the home page.
export interface Product {
  title: string;
  description: string;
  href: string;
  sessions: number;
  waiting: number;
}

// productsOf counts each product's sessions. A product with no pages isn't a
// product, and chat has its sessions. query is the ?layout= to keep.
export function productsOf(products: Pick<ProductInfo, "name" | "path" | "title" | "description">[], rows: SessionRow[], query = ""): Product[] {
  return products
    .filter((p) => p.path)
    .map((p) => {
      const mine = rows.filter((r) => r.product === (p.name === "chat" ? "" : p.name));
      return {
        title: p.title || p.name,
        description: p.description,
        href: `${p.path.replace(/\/$/, "")}/sessions${query}`,
        sessions: mine.length,
        waiting: mine.filter((r) => r.status === "waiting").length,
      };
    });
}

// countText says how many sessions a product has, and how many need the user.
export function countText(p: Pick<Product, "sessions" | "waiting">): string {
  const n = p.sessions === 1 ? "1 session" : `${p.sessions} sessions`;
  return p.waiting ? `${n} · ${p.waiting} waiting for an answer` : n;
}
