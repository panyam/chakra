// @panyam/chakra-web is the TypeScript client for chakra's HostService
// (surfaces/web): the Connect client, the Watch stream that resumes after a
// drop, and the generated messages, such as the Frame that Watch sends.
export { AUTH_HEADER, TOKEN_HEADER, hostClient, scoped, sessionFiles, type SessionFiles } from "./client.js";
export { WatchStream, type WatchOptions, type WatchState } from "./watch.js";
export * from "./gen/chakra/web/v1/events_pb.js";
export * from "./gen/chakra/web/v1/host_pb.js";
export * from "./gen/chakra/web/v1/tools_pb.js";
