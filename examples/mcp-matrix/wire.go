package matrix

import (
	"io"
	"log"

	"github.com/panyam/mcpkit/client"
)

// Setup prepares the process for a table. It pins every MCP client to the
// stateless wire of the 2026-07-28 spec (SEP-2575), since the host passes
// no wire of its own and mcpkit's default is still the legacy one. Setting
// MCPKIT_CLIENT_MODE overrides it, so MCPKIT_CLIENT_MODE=legacy runs the
// table on the old wire. Setup also drops the standard logger's output,
// where the HTTP server logs every SSE stream it opens.
func Setup() {
	client.SetDefaultClientMode(client.ClientModeStateless)
	log.SetOutput(io.Discard)
}
