package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
)

// MCPRequest is one HTTP request the stub MCP server received. A GET or
// DELETE has no Method.
type MCPRequest struct {
	Method string          `json:"method"`
	Tool   string          `json:"tool,omitempty"`
	Args   json.RawMessage `json:"args,omitempty"`
	Query  string          `json:"query,omitempty"`
	Header http.Header     `json:"header"`
}

// mcpStub is the stub MCP server, with every request it got.
type mcpStub struct {
	*httptest.Server
	mu       sync.Mutex
	requests []MCPRequest
}

func (s *mcpStub) seen() []MCPRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]MCPRequest(nil), s.requests...)
}

// specMCPServer is a streamable-HTTP MCP server. Its echo tool returns the
// message it gets, and each of tools returns its fixed result. It answers
// each POST with plain JSON.
func specMCPServer(tools []SpecTool) *mcpStub {
	s := &mcpStub{}
	defs := []any{map[string]any{
		"name":        "echo",
		"description": "Echo the message back.",
		"inputSchema": map[string]any{
			"type":       "object",
			"properties": map[string]any{"message": map[string]any{"type": "string"}},
		},
		"annotations": map[string]any{"readOnlyHint": true},
	}}
	results := map[string]string{}
	for _, t := range tools {
		results[t.Name] = t.Result
		defs = append(defs, map[string]any{
			"name":        t.Name,
			"description": t.Name,
			"inputSchema": map[string]any{"type": "object"},
			"annotations": map[string]any{"readOnlyHint": t.ReadOnly, "destructiveHint": !t.ReadOnly},
		})
	}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		record := func(m MCPRequest) {
			m.Query, m.Header = r.URL.RawQuery, r.Header.Clone()
			s.mu.Lock()
			s.requests = append(s.requests, m)
			s.mu.Unlock()
		}
		if r.Method != http.MethodPost {
			record(MCPRequest{})
			if r.Method == http.MethodDelete {
				w.WriteHeader(http.StatusOK)
				return
			}
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				Name            string          `json:"name"`
				Arguments       json.RawMessage `json:"arguments"`
				ProtocolVersion string          `json:"protocolVersion"`
			} `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		record(MCPRequest{Method: req.Method, Tool: req.Params.Name, Args: req.Params.Arguments})
		if len(req.ID) == 0 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		var result any
		var rpcErr any
		switch req.Method {
		case "initialize":
			v := req.Params.ProtocolVersion
			if v == "" {
				v = "2025-06-18"
			}
			w.Header().Set("Mcp-Session-Id", "spec")
			result = map[string]any{
				"protocolVersion": v,
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": "spec", "version": "1"},
			}
		case "ping":
			result = map[string]any{}
		case "tools/list":
			result = map[string]any{"tools": defs}
		case "tools/call":
			text, ok := results[req.Params.Name]
			if req.Params.Name == "echo" {
				var a struct {
					Message string `json:"message"`
				}
				json.Unmarshal(req.Params.Arguments, &a)
				text, ok = a.Message, true
			}
			if !ok {
				rpcErr = map[string]any{"code": -32602, "message": "unknown tool " + req.Params.Name}
				break
			}
			result = map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}}
		default:
			rpcErr = map[string]any{"code": -32601, "message": "method not found: " + req.Method}
		}
		resp := map[string]any{"jsonrpc": "2.0", "id": req.ID}
		if rpcErr != nil {
			resp["error"] = rpcErr
		} else {
			resp["result"] = result
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
	}))
	return s
}

// modelRequest is what the scripted model saw in one request: how many
// messages, how many of them were tool results and their text, and the tools
// it was offered.
type modelRequest struct {
	N            int      `json:"n"`
	Messages     int      `json:"messages"`
	ToolMessages int      `json:"toolMessages"`
	ToolResults  []string `json:"toolResults"`
	Tools        []string `json:"tools"`
}

// scriptedModel serves an OpenAI-compatible streaming endpoint that answers
// each request with the next reply in script, and records each request. A
// sub-agent shares the connection, so the script interleaves parent and
// child turns in the order the host asks for them.
type scripted struct {
	*httptest.Server
	mu       sync.Mutex
	requests []modelRequest
}

func (s *scripted) seen() []modelRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]modelRequest(nil), s.requests...)
}

func scriptedModel(script []SpecReply) *scripted {
	s := &scripted{}
	next := 0
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
			Tools []struct {
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			} `json:"tools"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		io.Copy(io.Discard, r.Body)
		s.mu.Lock()
		req := modelRequest{N: len(s.requests) + 1, Messages: len(body.Messages), Tools: []string{}}
		for _, m := range body.Messages {
			if m.Role == "tool" {
				req.ToolMessages++
				req.ToolResults = append(req.ToolResults, contentText(m.Content))
			}
		}
		for _, t := range body.Tools {
			req.Tools = append(req.Tools, t.Function.Name)
		}
		s.requests = append(s.requests, req)
		if next >= len(script) {
			s.mu.Unlock()
			http.Error(w, "the script has no more replies", http.StatusInternalServerError)
			return
		}
		rep := script[next]
		next++
		n := next
		s.mu.Unlock()
		var calls []sseCall
		for i, c := range rep.Calls {
			args := c.Args
			if args == "" {
				args = "{}"
			}
			id := c.ID
			if id == "" {
				id = fmt.Sprintf("call_%d_%d", n, i)
			}
			calls = append(calls, sseCall{id: id, name: c.Tool, args: args})
		}
		writeSSE(w, calls, rep.Text)
	}))
	return s
}

// contentText is a chat message's text. Its content is a string or a list of
// parts.
func contentText(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var parts []struct {
		Text string `json:"text"`
	}
	json.Unmarshal(raw, &parts)
	for _, p := range parts {
		text += p.Text
	}
	return text
}

type sseCall struct{ id, name, args string }

// writeSSE writes one streamed chat completion: the calls, or else text,
// then 1000 prompt tokens and 100 completion tokens of usage.
func writeSSE(w http.ResponseWriter, calls []sseCall, text string) {
	w.Header().Set("Content-Type", "text/event-stream")
	send := func(v any) {
		b, _ := json.Marshal(v)
		fmt.Fprintf(w, "data: %s\n\n", b)
	}
	choice := func(delta map[string]any, finish any) map[string]any {
		return map[string]any{"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}}}
	}
	if len(calls) > 0 {
		for i, c := range calls {
			send(choice(map[string]any{"tool_calls": []any{map[string]any{
				"index": i, "id": c.id, "type": "function",
				"function": map[string]any{"name": c.name, "arguments": c.args},
			}}}, nil))
		}
		send(choice(map[string]any{}, "tool_calls"))
	} else {
		send(choice(map[string]any{"content": text}, nil))
		send(choice(map[string]any{}, "stop"))
	}
	send(map[string]any{"choices": []any{}, "usage": map[string]any{"prompt_tokens": 1000, "completion_tokens": 100}})
	fmt.Fprint(w, "data: [DONE]\n\n")
}
