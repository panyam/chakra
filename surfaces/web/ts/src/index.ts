// @panyam/chakra-web is the TypeScript client for chakra's HostService
// (surfaces/web): the Connect client, the Watch stream that resumes after a
// drop, and the HostEvent shapes a Watch frame decodes to.
export { AUTH_HEADER, TOKEN_HEADER, hostClient, scoped } from "./client.js";
export { WatchStream, decodeFrame, type FrameLike, type WatchOptions, type WatchState } from "./watch.js";
export * from "./hostevent.js";
export * from "./gen/chakra/web/v1/host_pb.js";
