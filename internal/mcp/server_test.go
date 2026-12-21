// SPDX-License-Identifier: MIT OR Apache-2.0

package mcp

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/smoreg/senor-huesos/internal/tools"
)

type reply struct {
	ID     json.RawMessage
	Result json.RawMessage
	Error  *struct {
		Code    int
		Message string
	}
}

// talk sends lines to a server and returns its replies by id ("null" for none).
func talk(t *testing.T, root string, lines ...string) map[string]reply {
	t.Helper()
	env, err := tools.NewEnv(root)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	s := &Server{Env: env, Version: "test"}
	if err := s.Serve(strings.NewReader(strings.Join(lines, "\n")), &out); err != nil {
		t.Fatal(err)
	}
	got := map[string]reply{}
	for _, l := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		list := []json.RawMessage{json.RawMessage(l)}
		if strings.HasPrefix(l, "[") {
			if err := json.Unmarshal([]byte(l), &list); err != nil {
				t.Fatal(err)
			}
		}
		for _, m := range list {
			var head map[string]json.RawMessage
			var r reply
			if err := json.Unmarshal(m, &head); err != nil || string(head["jsonrpc"]) != `"2.0"` {
				t.Fatalf("bad reply %s: %v", m, err)
			}
			if err := json.Unmarshal(m, &r); err != nil {
				t.Fatal(err)
			}
			if (head["result"] == nil) == (head["error"] == nil) {
				t.Fatalf("a reply has a result or an error: %s", m)
			}
			if _, dup := got[string(head["id"])]; dup {
				t.Fatalf("two replies to %s", head["id"])
			}
			got[string(head["id"])] = r
		}
	}
	return got
}

type result struct {
	Content []struct{ Type, Text, Data, MimeType string }
	IsError bool
}

func (r reply) call(t *testing.T) result {
	t.Helper()
	var c result
	if r.Error != nil || json.Unmarshal(r.Result, &c) != nil || len(c.Content) == 0 || c.Content[0].Type != "text" {
		t.Fatalf("not a tool result: %s, error %+v", r.Result, r.Error)
	}
	return c
}

func TestProtocol(t *testing.T) {
	got := talk(t, t.TempDir(),
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		``,
		`{"jsonrpc":"2.0","id":"a","method":"ping"}`,
		`{"jsonrpc":"2.0","id":2,"method":"initialize","params":{"protocolVersion":"1999-01-01"}}`,
		`{"jsonrpc":"2.0","id":3,"method":"resources/list"}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"nope"}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"info","arguments":{"projct":"x"}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"info","arguments":{"what":"ops"}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/list"}`,
		`[{"jsonrpc":"2.0","id":8,"method":"ping"},{"jsonrpc":"2.0","method":"notifications/cancelled"},{"jsonrpc":"2.0","id":9,"method":"ping"}]`,
		`{"id":10,"method":"ping"}`,
		`{broken`)
	if len(got) != 12 {
		t.Fatalf("%d replies: %v", len(got), got)
	}
	var init struct {
		ProtocolVersion, Instructions string
		Capabilities                  map[string]any
		ServerInfo                    struct{ Name, Version string }
	}
	json.Unmarshal(got["1"].Result, &init)
	if init.ProtocolVersion != "2025-06-18" || init.ServerInfo.Name != "huesos" || init.ServerInfo.Version != "test" || init.Capabilities["tools"] == nil || init.Instructions == "" {
		t.Fatalf("initialize %s", got["1"].Result)
	}
	json.Unmarshal(got["2"].Result, &init)
	if init.ProtocolVersion != versions[0] {
		t.Fatalf("unknown version answered with %s", init.ProtocolVersion)
	}
	for _, id := range []string{`"a"`, "8", "9"} {
		if string(got[id].Result) != "{}" {
			t.Fatalf("ping %s: %s", id, got[id].Result)
		}
	}
	for id, code := range map[string]int{"3": -32601, "4": -32602, "10": -32600, "null": -32700} {
		if e := got[id].Error; e == nil || e.Code != code {
			t.Fatalf("reply %s: error %+v, want %d", id, e, code)
		}
	}
	// What the model got wrong comes back as a result it can read.
	if r := got["5"].call(t); !r.IsError || !strings.Contains(r.Content[0].Text, `unknown field "projct" (fields: project, what,`) {
		t.Fatalf("%+v", r)
	}
	if r := got["6"].call(t); r.IsError || !json.Valid([]byte(r.Content[0].Text)) {
		t.Fatalf("%+v", r)
	}

	var list struct {
		Tools []struct {
			Name, Description string
			InputSchema       struct {
				Type       string
				Properties map[string]struct{ Type, Description string }
				Required   []string
			}
			Annotations map[string]any
		}
	}
	if err := json.Unmarshal(got["7"].Result, &list); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, x := range list.Tools {
		names = append(names, x.Name)
		if x.Description == "" || x.InputSchema.Type != "object" || x.Annotations["readOnlyHint"] != (x.Name == "info" || x.Name == "render" || x.Name == "check") {
			t.Errorf("tool %+v", x)
		}
		for n, p := range x.InputSchema.Properties {
			if p.Type == "" || p.Description == "" {
				t.Errorf("%s.%s: %+v", x.Name, n, p)
			}
		}
	}
	if strings.Join(names, " ") != "info new edit render check export history" {
		t.Fatalf("tools %v", names)
	}
	// The list is read with every conversation: it stays short.
	if n := len(got["7"].Result); n > 11000 {
		t.Errorf("the tool list takes %d characters", n)
	}
}

func TestPictures(t *testing.T) {
	root := t.TempDir()
	img := image.NewNRGBA(image.Rect(0, 0, 100, 100))
	for i := 2000; i < 6000; i++ {
		img.SetNRGBA(i%100, i/100, color.NRGBA{200, 100, 50, 255})
	}
	f, _ := os.Create(filepath.Join(root, "body.png"))
	png.Encode(f, img)
	f.Close()
	got := talk(t, root,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"new","arguments":{"project":"p","canvas":[100,100]}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"edit","arguments":{"project":"p","ops":[{"op":"add_bone","name":"body","from":[50,90],"to":[50,20]},{"op":"add_part","name":"body","image":"body.png","bone":"body"}]}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"render","arguments":{"project":"p","size":200}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"render","arguments":{"project":"../p"}}}`)
	if r := got["1"].call(t); r.IsError || len(r.Content) != 1 {
		t.Fatalf("new %+v", r)
	}
	for _, id := range []string{"2", "3"} {
		r := got[id].call(t)
		if r.IsError || len(r.Content) != 2 || r.Content[1].Type != "image" || r.Content[1].MimeType != "image/png" {
			t.Fatalf("%s: %+v", id, r.Content[0])
		}
		data, err := base64.StdEncoding.DecodeString(r.Content[1].Data)
		if err != nil {
			t.Fatal(err)
		}
		im, err := png.Decode(bytes.NewReader(data))
		if err != nil || max(im.Bounds().Dx(), im.Bounds().Dy()) < 150 {
			t.Fatalf("%s: picture %v, %v", id, im.Bounds(), err)
		}
	}
	if r := got["4"].call(t); !r.IsError || !strings.Contains(r.Content[0].Text, "outside the root") {
		t.Fatalf("%+v", r)
	}
}
