package matrix

import (
	"io"
	"log"
)

// Setup prepares the process for a table. It drops the standard logger's
// output, where the HTTP server logs every SSE stream it opens. Each column
// picks its own MCP wire (Model.Wire), so Setup leaves mcpkit's default
// alone.
func Setup() {
	log.SetOutput(io.Discard)
}
