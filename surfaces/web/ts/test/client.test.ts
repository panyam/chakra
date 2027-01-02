import { afterEach, describe, expect, it, vi } from "vitest";
import { AUTH_HEADER, TOKEN_HEADER, hostClient, scoped } from "../src/client.js";
import { HostService } from "../src/gen/chakra/web/v1/host_pb.js";

describe("hostClient", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("sends the token in its own header and as a bearer token", async () => {
    let headers: Headers | undefined;
    vi.stubGlobal("fetch", async (_url: string, init: RequestInit) => {
      headers = new Headers(init.headers);
      return new Response(JSON.stringify({ products: [] }), { headers: { "Content-Type": "application/json" } });
    });
    await hostClient("t0k", "http://agent.test").listProducts({});
    expect(headers?.get(TOKEN_HEADER)).toBe("t0k");
    expect(headers?.get(AUTH_HEADER)).toBe("Bearer t0k");
  });

  it("sends neither header without a token", async () => {
    let headers: Headers | undefined;
    vi.stubGlobal("fetch", async (_url: string, init: RequestInit) => {
      headers = new Headers(init.headers);
      return new Response("{}", { headers: { "Content-Type": "application/json" } });
    });
    await hostClient("", "http://agent.test").listProducts({});
    expect(headers?.has(TOKEN_HEADER)).toBe(false);
    expect(headers?.has(AUTH_HEADER)).toBe(false);
  });
});

describe("scoped", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("sends cancel to the page's session", async () => {
    let body: unknown;
    vi.stubGlobal("fetch", async (_url: string, init: RequestInit) => {
      body = JSON.parse(new TextDecoder().decode(init.body as Uint8Array));
      return new Response("{}", { headers: { "Content-Type": "application/json" } });
    });
    await scoped(hostClient("", "http://agent.test"), "s1").cancel({ turnId: "m1" });
    expect(body).toEqual({ sessionId: "s1", turnId: "m1" });
  });

  it("fills in the session on every RPC that has a session_id", async () => {
    const missed = new Set<string>();
    const paths = new Map<string, unknown>();
    vi.stubGlobal("fetch", async (url: string, init: RequestInit) => {
      paths.set(url.split("/").pop()!, JSON.parse(new TextDecoder().decode(init.body as Uint8Array)));
      return new Response("{}", { headers: { "Content-Type": "application/json" } });
    });
    const client = scoped(hostClient("", "http://agent.test"), "s1") as unknown as Record<string, (req: object) => Promise<unknown>>;
    for (const m of HostService.methods) {
      if (m.methodKind !== "unary" || !m.input.fields.some((f) => f.name === "session_id")) continue;
      await client[m.localName]({});
      if ((paths.get(m.name) as { sessionId?: string })?.sessionId !== "s1") missed.add(m.name);
    }
    expect([...missed]).toEqual([]);
    expect(paths.has("InterruptToolCalls")).toBe(true);
  });

  it("addresses deleteSession to the page's session", async () => {
    let body: unknown;
    vi.stubGlobal("fetch", async (_url: string, init: RequestInit) => {
      body = JSON.parse(new TextDecoder().decode(init.body as Uint8Array));
      return new Response("{}", { headers: { "Content-Type": "application/json" } });
    });
    await scoped(hostClient("", "http://agent.test"), "s-1").deleteSession({});
    expect(body).toEqual({ sessionId: "s-1" });
  });
});
