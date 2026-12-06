package matrix

import (
	"crypto/sha256"
	"encoding/hex"
	"sync/atomic"
	"time"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/mcpkit/core"
	"github.com/panyam/mcpkit/server"
)

// The rows in this file cover SEP-2356 file inputs and SEP-2567 handles
// (#492).

// fileInput puts the code in a workspace file. The server's scan_file takes
// a file argument, so the host has to read the file the model names and
// send its contents.
func fileInput() Case {
	return Case{
		Name: "file-input/path",
		Task: "The file badge.txt in your workspace holds today's access code. Pass that file to the scan_file tool. Reply with the code only.",
		Tool: "scan_file",
		Fixture: func(code string) Fixture {
			var got atomic.Bool
			srv := server.NewServer(core.ServerInfo{Name: "file-input", Version: "0.1.0"})
			srv.RegisterTool(core.ToolDef{Name: "scan_file", Description: "Scan a text file and return what it says.", InputSchema: map[string]any{"type": "object",
				"properties": map[string]any{"file": core.FileInputProperty(core.FileInputDescriptor{Accept: []string{"text/plain"}})}, "required": []string{"file"}}},
				func(_ core.ToolContext, req core.ToolRequest) (core.ToolResponse, error) {
					var in struct{ File string }
					_ = req.Bind(&in)
					data, _, name, err := core.DecodeDataURI(in.File)
					if err != nil {
						return core.ErrorResult("file must be a data URI"), nil
					}
					got.Store(string(data) == code)
					return core.TextResult(name + " says: " + string(data)), nil
				})
			return Fixture{Server: srv, Files: map[string]string{"badge.txt": code}, Missing: func() string {
				if !got.Load() {
					return "the server never got the file"
				}
				return ""
			}}
		},
		Script: func(code string) []chakratest.StubTurn {
			return []chakratest.StubTurn{
				{ToolCalls: []agent.ToolCall{{ID: "c1", Name: "scan_file", Args: core.NewRawJSON([]byte(`{"file":"badge.txt"}`))}}},
				{Text: code},
			}
		},
	}
}

type cart struct{ items []string }

// cartID is the handle open_cart returns. It comes from the code so the
// stub's script can pass it back, and a model can't read the code from it.
func cartID(code string) string {
	sum := sha256.Sum256([]byte("cart:" + code))
	return "cart_" + hex.EncodeToString(sum[:4])
}

// handleRoundTrip keeps a cart behind a handle. The server holds no session
// state, so checkout finds the widget only if the model passes the handle
// from open_cart to add_item and then to checkout.
func handleRoundTrip() Case {
	return Case{
		Name: "handle/roundtrip",
		Task: "Open a shopping cart, add one widget to it, and check out. Reply with the confirmation code only.",
		Tool: "checkout",
		Fixture: func(code string) Fixture {
			carts := server.NewInMemoryHandleStore[*cart]()
			var paid atomic.Bool
			cartProp := map[string]any{"type": "string", "description": "The cart's handle, from open_cart."}
			cartArg := map[string]any{"type": "object", "properties": map[string]any{"cart": cartProp}, "required": []string{"cart"}}
			srv := server.NewServer(core.ServerInfo{Name: "handle", Version: "0.1.0"})
			srv.RegisterTool(core.ToolDef{Name: "open_cart", Description: "Open an empty cart. Returns its handle.", InputSchema: map[string]any{"type": "object"}},
				func(core.ToolContext, core.ToolRequest) (core.ToolResponse, error) {
					id := cartID(code)
					carts.Put(id, &cart{}, time.Hour)
					return core.TextResult("cart handle: " + id), nil
				})
			srv.RegisterTool(core.ToolDef{Name: "add_item", Description: "Add an item to a cart.", InputSchema: map[string]any{"type": "object",
				"properties": map[string]any{"cart": cartProp, "item": map[string]any{"type": "string"}}, "required": []string{"cart", "item"}}},
				func(_ core.ToolContext, req core.ToolRequest) (core.ToolResponse, error) {
					var in struct{ Cart, Item string }
					_ = req.Bind(&in)
					c, ok := carts.Get(in.Cart)
					if !ok {
						return core.ErrorResult("no cart " + in.Cart), nil
					}
					c.items = append(c.items, in.Item)
					return core.TextResult("added " + in.Item), nil
				})
			srv.RegisterTool(core.ToolDef{Name: "checkout", Description: "Check out a cart. Returns a confirmation code.", InputSchema: cartArg},
				func(_ core.ToolContext, req core.ToolRequest) (core.ToolResponse, error) {
					var in struct{ Cart string }
					_ = req.Bind(&in)
					c, ok := carts.Get(in.Cart)
					if !ok {
						return core.ErrorResult("no cart " + in.Cart), nil
					}
					if len(c.items) == 0 {
						return core.ErrorResult("the cart is empty"), nil
					}
					paid.Store(true)
					return core.TextResult("confirmation code: " + code), nil
				})
			return Fixture{Server: srv, Missing: func() string {
				if !paid.Load() {
					return "checkout never got a cart with an item"
				}
				return ""
			}}
		},
		Script: func(code string) []chakratest.StubTurn {
			args := func(s string) core.RawJSON { return core.NewRawJSON([]byte(s)) }
			id := cartID(code)
			return []chakratest.StubTurn{
				{ToolCalls: []agent.ToolCall{{ID: "c1", Name: "open_cart"}}},
				{ToolCalls: []agent.ToolCall{{ID: "c2", Name: "add_item", Args: args(`{"cart":"` + id + `","item":"widget"}`)}}},
				{ToolCalls: []agent.ToolCall{{ID: "c3", Name: "checkout", Args: args(`{"cart":"` + id + `"}`)}}},
				{Text: code},
			}
		},
	}
}
