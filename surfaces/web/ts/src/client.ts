import { createClient, type Client, type Interceptor } from "@connectrpc/connect";
import { createConnectTransport } from "@connectrpc/connect-web";
import { HostService } from "./gen/chakra/web/v1/host_pb.js";

// TOKEN_HEADER carries the access token agentweb's --access-token asks for.
export const TOKEN_HEADER = "X-Agentweb-Token";

// AUTH_HEADER carries the same token as a bearer token, which is what a
// server's WithIdentity function reads to name the signed-in user.
export const AUTH_HEADER = "Authorization";

// hostClient returns a Connect client for HostService. baseUrl defaults to the
// page's own origin ("/"), where serve.go mounts the Connect handlers, so there
// is no CORS or proxy to configure. Connect server-streaming (Watch) rides the
// Connect protocol over HTTP/1.1, so no h2c is needed for local dev. A token,
// when given, goes on every call, in TOKEN_HEADER and as a bearer token.
export function hostClient(token = "", baseUrl = "/"): Client<typeof HostService> {
  const interceptors: Interceptor[] = [];
  if (token) {
    interceptors.push((next) => async (req) => {
      req.header.set(TOKEN_HEADER, token);
      req.header.set(AUTH_HEADER, `Bearer ${token}`);
      return next(req);
    });
  }
  return createClient(HostService, createConnectTransport({ baseUrl, interceptors }));
}

// SESSION_METHODS are the calls that act on one session and carry session_id.
const SESSION_METHODS: ReadonlySet<string> = new Set([
  "watch",
  "submit",
  "cancel",
  "listEvents",
  "getToolResult",
  "interruptToolCalls",
  "listCommands",
  "completeCommand",
  "dispatch",
  "respondToAsk",
  "listRuns",
  "getStatus",
  "updateSession",
  "closeSession",
  "deleteSession",
  "resizeProcess",
  "writeProcess",
  "messageSession",
  "getSessionLinks",
]);

// scoped returns a client whose session calls carry sessionId, so the stores
// and the Watch stream, which predate sessions and send none, address the
// page's active session. A call that names its own session_id keeps it. An
// empty sessionId returns the client unchanged (the server's default session).
export function scoped(client: Client<typeof HostService>, sessionId: string): Client<typeof HostService> {
  if (!sessionId) return client;
  return new Proxy(client, {
    get(target, prop, receiver) {
      const value = Reflect.get(target, prop, receiver);
      if (typeof value !== "function" || typeof prop !== "string" || !SESSION_METHODS.has(prop)) return value;
      return (req: { sessionId?: string } | undefined, opts?: unknown) =>
        (value as (r: unknown, o?: unknown) => unknown).call(target, { ...req, sessionId: req?.sessionId || sessionId }, opts);
    },
  });
}

// SessionFiles says where the images and files of one session are. A tool's
// result has a file's hash in stored, and the server has its bytes.
export interface SessionFiles {
  // url is the address of a file. A browser shows an image there, and
  // downloads most other types.
  url(hash: string, type: string): string;
  // load is set when the server wants an access token, since an <img> can't
  // send one. It gets the file with the token, and returns a URL that works in
  // this page only.
  load?(url: string): Promise<string>;
}

// sessionFiles returns the files of a session, with hostClient's arguments. An
// empty sessionId is the server's default session.
export function sessionFiles(sessionId: string, token = "", baseUrl = "/"): SessionFiles {
  const base = baseUrl.replace(/\/+$/, "");
  const url = (hash: string, type: string) => {
    const q = new URLSearchParams();
    if (sessionId) q.set("session_id", sessionId);
    if (type) q.set("type", type);
    return `${base}/${HostService.typeName}/blobs/${hash}?${q}`;
  };
  if (!token) return { url };
  const loaded = new Map<string, Promise<string>>();
  const load = (at: string) => {
    let p = loaded.get(at);
    if (!p) {
      p = fetch(at, { headers: { [TOKEN_HEADER]: token, [AUTH_HEADER]: `Bearer ${token}` } }).then(async (r) => {
        if (!r.ok) throw new Error((await r.text()).trim() || r.statusText);
        return URL.createObjectURL(await r.blob());
      });
      loaded.set(at, p);
      p.catch(() => loaded.delete(at)); // the next look tries again
    }
    return p;
  };
  return { url, load };
}
