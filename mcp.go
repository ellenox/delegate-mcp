package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"strings"
	"sync"
	"time"
)

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

func delegateTaskToolDef() map[string]any {
	return map[string]any{
		"name": "delegate_task",
		"description": "Delegate bounded drafts, reviews, or summaries to the helper service. Supply context or " +
			"repo-relative sources with optional inclusive start/end lines. grep_summary supports literal " +
			"search. Log/diff-enabled tasks (log_summary, triage, snapshot_diff, diff_review, changelog, " +
			"migration_notes) can also read .log/.txt/.diff/.patch files from the system temp directory " +
			"or workspace. Use report=true for token counts and a call_id. Set answer_words to the shortest " +
			"length that covers what you need: most of the wait is the helper writing. As a guide, 150-300 " +
			"for a summary, 400-700 for a trace, review or audit. Omit it for code, tests, schemas and full " +
			"documents. Issue independent calls in parallel in the same turn (up to 3 concurrent).",
		"annotations": map[string]any{
			"readOnlyHint": true,
		},
		"inputSchema": map[string]any{
			"type":     "object",
			"required": []string{"task_type", "instructions"},
			"properties": map[string]any{
				"task_type": map[string]any{
					"type": "string",
					"enum": taskTypeEnum,
				},
				"instructions": map[string]any{
					"type":      "string",
					"minLength": 1,
					"maxLength": 4096,
				},
				"context": map[string]any{
					"type":      "string",
					"default":   "",
					"maxLength": MaxContextChars,
				},
				"output_format": map[string]any{
					"type":      "string",
					"default":   "code_only",
					"minLength": 1,
					"maxLength": 256,
				},
				"sources": map[string]any{
					"type":     "array",
					"maxItems": 12,
					"items": map[string]any{
						"type":                 "object",
						"additionalProperties": false,
						"required":             []string{"path"},
						"properties": map[string]any{
							"path":  map[string]any{"type": "string", "minLength": 1, "maxLength": 300},
							"start": map[string]any{"type": "integer", "minimum": 1, "default": 1},
							"end":   map[string]any{"type": []string{"integer", "null"}, "minimum": 1},
						},
					},
				},
				"search": map[string]any{
					"type":      []string{"string", "null"},
					"minLength": 1,
					"maxLength": 256,
				},
				"answer_words": map[string]any{
					"type":    []string{"integer", "null"},
					"minimum": 50,
					"maximum": 4000,
				},
				"report": map[string]any{
					"type":    "boolean",
					"default": false,
				},
				"retry_of": map[string]any{
					"type":    []string{"string", "null"},
					"pattern": "^[0-9a-f]{12}$",
				},
			},
		},
	}
}

func delegateUsageToolDef() map[string]any {
	return map[string]any{
		"name": "delegate_usage",
		"description": "Summarize logged helper calls. Optionally record a reviewed outcome by call_id. " +
			"Token counts come from the helper service only; missing counts are unknown.",
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"call_id":  map[string]any{"type": []string{"string", "null"}, "pattern": "^[0-9a-f]{12}$"},
				"decision": map[string]any{"type": []string{"string", "null"}, "enum": []any{"accepted", "rejected", nil}},
			},
		},
	}
}

type MCPServer struct {
	engine      *Engine
	store       *LogStore
	exposeUsage bool
	writeMu     sync.Mutex
	out         io.Writer
}

func (s *MCPServer) writeResp(resp rpcResponse) {
	b, err := json.Marshal(resp)
	if err != nil {
		return
	}
	b = append(b, '\n')
	s.writeMu.Lock()
	_, _ = s.out.Write(b)
	s.writeMu.Unlock()
}

func (s *MCPServer) handleCall(req rpcRequest) {
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		proto := p.ProtocolVersion
		if proto == "" {
			proto = "2025-11-25"
		}
		s.writeResp(rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": proto,
				"capabilities": map[string]any{
					"tools": map[string]any{},
				},
				"serverInfo": map[string]any{
					"name":    "delegate-helper",
					"version": versionString,
				},
			},
		})
	case "ping":
		s.writeResp(rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}})
	case "tools/list":
		tools := []map[string]any{delegateTaskToolDef()}
		if s.exposeUsage && s.store != nil {
			tools = append(tools, delegateUsageToolDef())
		}
		s.writeResp(rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{"tools": tools},
		})
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			s.writeResp(rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32602, Message: "Invalid params"}})
			return
		}
		switch p.Name {
		case "delegate_task":
			var args DelegateArgs
			dec := json.NewDecoder(strings.NewReader(string(p.Arguments)))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&args); err != nil {
				s.writeToolError(req.ID, "Invalid arguments: "+err.Error())
				return
			}
			text, err := s.engine.Run(context.Background(), args)
			if err != nil {
				s.writeToolError(req.ID, err.Error())
				return
			}
			s.writeToolOK(req.ID, text)
		case "delegate_usage":
			if !s.exposeUsage || s.store == nil {
				s.writeToolError(req.ID, "delegate_usage is not enabled.")
				return
			}
			var args struct {
				CallID   string `json:"call_id"`
				Decision string `json:"decision"`
			}
			if len(p.Arguments) > 0 {
				if err := json.Unmarshal(p.Arguments, &args); err != nil {
					s.writeToolError(req.ID, "Invalid arguments: "+err.Error())
					return
				}
			}
			if args.CallID != "" && !retryOfRe.MatchString(args.CallID) {
				s.writeToolError(req.ID, "Invalid call_id.")
				return
			}
			if args.Decision != "" && args.Decision != "accepted" && args.Decision != "rejected" {
				s.writeToolError(req.ID, "decision must be 'accepted' or 'rejected'.")
				return
			}
			text, err := s.store.UsageJSON(args.CallID, args.Decision)
			if err != nil {
				s.writeToolError(req.ID, err.Error())
				return
			}
			s.writeToolOK(req.ID, text)
		default:
			s.writeResp(rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32601, Message: "Unknown tool: " + p.Name}})
		}
	default:
		if len(req.ID) > 0 && string(req.ID) != "null" {
			s.writeResp(rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32601, Message: "Method not found: " + req.Method}})
		}
	}
}

func (s *MCPServer) writeToolOK(id json.RawMessage, text string) {
	s.writeResp(rpcResponse{
		JSONRPC: "2.0",
		ID:      id,
		Result: map[string]any{
			"content": []map[string]any{{"type": "text", "text": text}},
			"isError": false,
		},
	})
}

func (s *MCPServer) writeToolError(id json.RawMessage, text string) {
	s.writeResp(rpcResponse{
		JSONRPC: "2.0",
		ID:      id,
		Result: map[string]any{
			"content": []map[string]any{{"type": "text", "text": text}},
			"isError": true,
		},
	})
}

func (s *MCPServer) ServeStdio(in io.Reader) error {
	reader := bufio.NewReader(in)
	var wg sync.WaitGroup
	for {
		line, err := reader.ReadString('\n')
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			var req rpcRequest
			if jErr := json.Unmarshal([]byte(trimmed), &req); jErr != nil {
				s.writeResp(rpcResponse{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &rpcError{Code: -32700, Message: "Parse error"}})
			} else if strings.HasPrefix(req.Method, "notifications/") || len(req.ID) == 0 || string(req.ID) == "null" {
				// Notifications receive no response.
			} else if req.Method == "tools/call" {
				wg.Add(1)
				go func(r rpcRequest) {
					defer wg.Done()
					s.handleCall(r)
				}(req)
			} else {
				s.handleCall(req)
			}
		}
		if err != nil {
			if err == io.EOF {
				break
			}
			wg.Wait()
			return err
		}
	}
	wg.Wait()
	return nil
}

func runStdio() error {
	loader, err := NewConfigLoader(resolveConfigPath())
	if err != nil {
		return err
	}
	cfg := loader.Current()
	if err := EnsureHelperRunning(cfg.HelperURL, 2*time.Second); err != nil {
		return err
	}
	var store *LogStore
	if dbPath := resolveDBPathFromConfig(cfg); dbPath != "" {
		if s, err := OpenLogStore(dbPath); err == nil {
			store = s
			defer store.Close()
		}
	}
	exposeUsage := store != nil && os.Getenv("DELEGATE_USAGE") != "off"
	srv := &MCPServer{
		engine:      NewEngineWithLoader(loader, store),
		store:       store,
		exposeUsage: exposeUsage,
		out:         os.Stdout,
	}
	return srv.ServeStdio(os.Stdin)
}
