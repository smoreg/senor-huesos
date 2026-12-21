// SPDX-License-Identifier: MIT OR Apache-2.0

// Package mcp serves huesos's commands over the Model Context Protocol on stdio: JSON-RPC 2.0
// messages, one a line.
package mcp

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/smoreg/senor-huesos/internal/jsonx"
	"github.com/smoreg/senor-huesos/internal/tools"
)

// versions are the protocol versions the server speaks, newest first.
var versions = []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}

// instructions tell the client how the commands go together.
const instructions = `huesos builds and animates 2D cutout rigs without a window: every answer comes with checks and pictures.
A project is a folder (skeleton.json, images/, huesos.json) under the server's root; paths are relative to the root.
The loop: new (from a parts kit, a skeleton JSON or empty) -> edit with ops (info what=ops explains them) -> read the checks and the picture -> render what you want to look at -> export.
Points are canvas px (Y down), as the parts were drawn; angles are screen degrees counter-clockwise from +x. Every edit is a step; history undoes it.`

// Server answers MCP requests with the commands.
type Server struct {
	Env     *tools.Env
	Version string
}

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// Serve answers requests from in on out until in ends.
func (s *Server) Serve(in io.Reader, out io.Writer) error {
	r := bufio.NewReaderSize(in, 1<<20)
	w := bufio.NewWriter(out)
	for {
		line, err := r.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			if answer := s.answer(line); answer != nil {
				data, merr := json.Marshal(answer)
				if merr != nil {
					return merr
				}
				if _, werr := w.Write(append(data, '\n')); werr != nil {
					return werr
				}
				if werr := w.Flush(); werr != nil {
					return werr
				}
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// answer handles one line: a message, or a batch of them (protocol 2025-03-26). It returns nil
// when nothing is to be answered.
func (s *Server) answer(line []byte) any {
	if bytes.TrimSpace(line)[0] == '[' {
		var batch []json.RawMessage
		if err := json.Unmarshal(line, &batch); err == nil && len(batch) > 0 {
			var out []*response
			for _, m := range batch {
				if r := s.handle(m); r != nil {
					out = append(out, r)
				}
			}
			if len(out) == 0 {
				return nil
			}
			return out
		}
	}
	if r := s.handle(line); r != nil {
		return r
	}
	return nil
}

func (s *Server) handle(line []byte) *response {
	var q request
	if err := json.Unmarshal(line, &q); err != nil {
		return &response{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &rpcError{-32700, "parse error: " + err.Error()}}
	}
	notification := len(q.ID) == 0 || string(q.ID) == "null"
	if q.JSONRPC != "2.0" || q.Method == "" {
		if notification {
			return nil
		}
		return &response{JSONRPC: "2.0", ID: q.ID, Error: &rpcError{-32600, "not a JSON-RPC 2.0 request"}}
	}
	result, rerr := s.call(q.Method, q.Params)
	if notification {
		return nil
	}
	if rerr != nil {
		return &response{JSONRPC: "2.0", ID: q.ID, Error: rerr}
	}
	return &response{JSONRPC: "2.0", ID: q.ID, Result: result}
}

func (s *Server) call(method string, params json.RawMessage) (any, *rpcError) {
	switch method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(params, &p) // a client that names no version gets the newest
		v := versions[0]
		if slices.Contains(versions, p.ProtocolVersion) {
			v = p.ProtocolVersion
		}
		return map[string]any{
			"protocolVersion": v,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "huesos", "version": s.Version},
			"instructions":    instructions,
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": toolList()}, nil
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &rpcError{-32602, "tools/call: " + jsonx.Explain(params, &p, err).Error()}
		}
		t := tools.Find(p.Name)
		if t == nil {
			return nil, &rpcError{-32602, fmt.Sprintf("no tool %q", p.Name)}
		}
		return s.run(t, p.Arguments), nil
	}
	if strings.HasPrefix(method, "notifications/") {
		return nil, nil
	}
	return nil, &rpcError{-32601, "method not found: " + method}
}

type content struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	Data     string `json:"data,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
}

type callResult struct {
	Content []content `json:"content"`
	IsError bool      `json:"isError,omitempty"`
}

// run calls a command: its data as compact JSON text, its pictures as PNG images. A failure is
// a result marked as an error, so the model reads what went wrong.
func (s *Server) run(t *tools.Tool, args json.RawMessage) callResult {
	a, err := t.Run(s.Env, args)
	if err != nil {
		return callResult{Content: []content{{Type: "text", Text: err.Error()}}, IsError: true}
	}
	res := callResult{Content: []content{{Type: "text", Text: string(a.JSON(false))}}}
	for _, p := range a.Pictures {
		res.Content = append(res.Content, content{Type: "image", Data: base64.StdEncoding.EncodeToString(p.PNG), MimeType: "image/png"})
	}
	return res
}

// readOnly are the commands that change no files; overwrites, the ones that replace files for
// good (an edit can be undone, an exported file cannot).
var (
	readOnly   = map[string]bool{"info": true, "render": true, "check": true}
	overwrites = map[string]bool{"export": true}
)

func toolList() []map[string]any {
	var out []map[string]any
	for _, t := range tools.All() {
		out = append(out, map[string]any{
			"name":        t.Name,
			"description": t.Description,
			"inputSchema": t.Schema,
			"annotations": map[string]any{"title": "huesos " + t.Name, "readOnlyHint": readOnly[t.Name],
				"destructiveHint": overwrites[t.Name], "openWorldHint": false},
		})
	}
	return out
}
