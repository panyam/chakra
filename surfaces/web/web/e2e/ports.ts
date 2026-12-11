// The ports the e2e servers listen on. scripts/ci.sh sets each one to a free
// port, so two runs can sit side by side. Unset, they keep the fixed ports.
const port = (name: string, fallback: number) => Number(process.env[name]) || fallback;

export const serverPort = port("E2E_PORT", 8099);
export const pagesPort = port("E2E_PAGES_PORT", 8098);
export const roomsAppPort = port("E2E_ROOMS_APP_PORT", 8097);
export const roomsAgentPort = port("E2E_ROOMS_AGENT_PORT", 8096);
export const copilotAppPort = port("E2E_COPILOT_APP_PORT", 8095);
export const copilotAgentPort = port("E2E_COPILOT_AGENT_PORT", 8094);
export const freePorts = !!process.env.E2E_PORT;

export const server = `http://127.0.0.1:${serverPort}`;
