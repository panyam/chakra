// This file is agentchat's Mermaid. Its build is one script, which agentchat
// runs in a hidden browser (surfaces/chat/chrome.go).
import { renderSvg } from "./mermaid-lib.js";

Object.assign(globalThis, { chakraMermaid: renderSvg });
