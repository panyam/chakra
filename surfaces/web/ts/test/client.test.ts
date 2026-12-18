import { afterEach, describe, expect, it, vi } from "vitest";
import { AUTH_HEADER, TOKEN_HEADER, hostClient, scoped } from "../src/client.js";

describe("hostClient", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("sends the token in its own header and as a bearer token", async () => {
    let headers: Headers | undefined;
    vi.stubGlobal("fetch", async (_url: string, init: RequestInit) => {
      headers = new Headers(init.headers);
      return new Response(JSON.stringify({ profiles: [] }), { headers: { "Content-Type": "application/json" } });
    });
    await hostClient("t0k", "http://agent.test").listProfiles({});
    expect(headers?.get(TOKEN_HEADER)).toBe("t0k");
    expect(headers?.get(AUTH_HEADER)).toBe("Bearer t0k");
  });

  it("sends neither header without a token", async () => {
    let headers: Headers | undefined;
    vi.stubGlobal("fetch", async (_url: string, init: RequestInit) => {
      headers = new Headers(init.headers);
      return new Response("{}", { headers: { "Content-Type": "application/json" } });
    });
    await hostClient("", "http://agent.test").listProfiles({});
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
