import { describe, expect, it } from "vitest";
import { fromJson } from "@bufbuild/protobuf";
import { ToolResultSchema, type ToolResultJson } from "@panyam/chakra-web";
import { frame, runner as re } from "../testframes.js";
import { foldCards, renderCard, type ToolCard, type ToolRenderer } from "./cards.js";

const cars: ToolResultJson = { structuredContent: { cars: ["Civic", "Corolla"] }, content: [{ type: "text", text: "2 cars" }] };
const end = (name: string, result: ToolResultJson = cars) =>
  re({ case: "toolEnd", value: { call: { id: "c1", name, argsJson: `{"make": "any"}` }, result: fromJson(ToolResultSchema, result) } });
const only = (...names: string[]) => (n: string) => names.includes(n);

describe("foldCards", () => {
  it("keeps a finished call's result at its turn's anchor", () => {
    const cards = foldCards([], end("search_cars"), 2, only("search_cars"));
    expect(cards).toEqual([{ call: { id: "c1", name: "search_cars", args: { make: "any" } }, result: cars, anchor: 2 }]);
  });

  it("keeps a card whose arguments aren't JSON, without them", () => {
    const ev = re({ case: "toolEnd", value: { call: { id: "c1", name: "search_cars", argsJson: "{" }, result: fromJson(ToolResultSchema, cars) } });
    expect(foldCards([], ev, 0, only("search_cars"))[0].call).toEqual({ id: "c1", name: "search_cars", args: undefined });
  });

  it("holds nothing for a tool without a renderer, a failed call, or another event", () => {
    const none: ToolCard[] = [];
    const wants = only("search_cars");
    expect(foldCards(none, end("weather"), 0, wants)).toBe(none);
    expect(foldCards(none, end("search_cars", { isError: true, content: [{ type: "text", text: "boom" }] }), 0, wants)).toBe(none);
    expect(foldCards(none, re({ case: "toolDenied", value: { call: { id: "c1", name: "search_cars" } } }), 0, wants)).toBe(none);
    expect(foldCards(none, re({ case: "turnBegin", value: {} }), 0, wants)).toBe(none);
    expect(foldCards(none, frame({ case: "message", value: { text: "hi" } }), 0, wants)).toBe(none);
  });

  it("keeps earlier cards when the next turn begins", () => {
    const first = foldCards([], end("search_cars"), 1, only("search_cars"));
    const second = foldCards(first, end("search_cars"), 3, only("search_cars"));
    expect(second.map((c) => c.anchor)).toEqual([1, 3]);
  });
});

describe("renderCard", () => {
  const card: ToolCard = { call: { id: "c1", name: "search_cars" }, result: cars, anchor: 0 };
  const node = { nodeName: "DIV" } as unknown as Node;

  it("calls the tool's renderer with the result and the call", () => {
    let seen: unknown[] = [];
    const renderers = new Map<string, ToolRenderer>([["search_cars", (r, c) => ((seen = [r, c]), node)]]);
    expect(renderCard(card, renderers)).toEqual({ node });
    expect(seen).toEqual([cars, card.call]);
  });

  it("returns null without a renderer or when the renderer declines", () => {
    expect(renderCard(card, new Map())).toBeNull();
    expect(renderCard(card, new Map([["search_cars", () => null]]))).toBeNull();
  });

  it("returns a renderer's error instead of throwing", () => {
    const renderers = new Map<string, ToolRenderer>([["search_cars", () => { throw new Error("bad data"); }]]);
    expect(renderCard(card, renderers)).toEqual({ error: "bad data" });
  });
});
