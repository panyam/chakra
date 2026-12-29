import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { FrameSchema, RunnerEventSchema, type Frame } from "@panyam/chakra-web";

type FrameInit = MessageInitShape<typeof FrameSchema>;
type RunnerInit = MessageInitShape<typeof RunnerEventSchema>;
type RunnerKind = NonNullable<NonNullable<RunnerInit["event"]>["case"]>;

const kebab = (s: string) => s.replace(/[A-Z]/g, (c) => "-" + c.toLowerCase());

// frame builds the frame of one event for a test, with the kind the server
// gives it.
export function frame(event: NonNullable<FrameInit["event"]>, rest: { runId?: string } = {}): Frame {
  return create(FrameSchema, { ...rest, kind: kebab(event.case ?? ""), event });
}

function inner(event: NonNullable<RunnerInit["event"]>, step = 0) {
  const c = event.case as RunnerKind;
  return { kind: c === "stepDone" ? "step" : kebab(c), step, event };
}

// runner builds the frame of an event of the main agent's turn.
export function runner(event: NonNullable<RunnerInit["event"]>, step = 0): Frame {
  return frame({ case: "runnerEvent", value: inner(event, step) });
}

// subAgent builds the frame of an event of a sub-agent's turn.
export function subAgent(scope: string, depth: number, event: NonNullable<RunnerInit["event"]>): Frame {
  return frame({ case: "subAgentEvent", value: { scope, depth, event: inner(event) } });
}
