// SPDX-License-Identifier: MIT OR Apache-2.0

// Command huesos builds and animates 2D cutout rigs: its seven commands from the shell, or
// served to an agent over MCP.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"

	"github.com/smoreg/senor-huesos/internal/mcp"
	"github.com/smoreg/senor-huesos/internal/project"
	"github.com/smoreg/senor-huesos/internal/tools"
)

const usage = `huesos builds and animates 2D cutout rigs.

  huesos <command> [--root DIR] [--out DIR] [JSON | field=value ...]
  huesos mcp [--root DIR]        serve the commands over MCP on stdio
  huesos help [command]          what a command takes
  huesos version

A field's value is written as it is: frame=3, overlays=bones,mesh, ops='[{"op": …}]'; @FILE
reads it from a file. Paths are relative to the root (default: the current folder). Pictures
are written to --out (default: a new folder in the temporary directory) and listed in the answer.

Commands:
`

func main() {
	if err := run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "huesos:", err)
		os.Exit(1)
	}
}

func run(args []string, in io.Reader, out, errOut io.Writer) error {
	if len(args) == 0 {
		return help(out, "")
	}
	cmd, rest := args[0], args[1:]
	root, pics := ".", ""
	var fields []string
	for i := 0; i < len(rest); i++ {
		switch a := rest[i]; {
		case a == "--root" || a == "--out":
			if i+1 >= len(rest) {
				return fmt.Errorf("%s needs a folder", a)
			}
			i++
			if a == "--root" {
				root = rest[i]
			} else {
				pics = rest[i]
			}
		case strings.HasPrefix(a, "--root="):
			root = strings.TrimPrefix(a, "--root=")
		case strings.HasPrefix(a, "--out="):
			pics = strings.TrimPrefix(a, "--out=")
		default:
			fields = append(fields, a)
		}
	}
	switch cmd {
	case "help", "-h", "--help":
		name := ""
		if len(fields) > 0 {
			name = fields[0]
		}
		return help(out, name)
	case "version", "--version":
		fmt.Fprintln(out, "huesos", version())
		return nil
	}
	env, err := tools.NewEnv(root)
	if err != nil {
		return err
	}
	if cmd == "mcp" {
		if len(fields) > 0 {
			return fmt.Errorf("mcp takes only --root, not %s", fields[0])
		}
		fmt.Fprintf(errOut, "huesos %s: MCP on stdio, root %s\n", version(), env.Root)
		return (&mcp.Server{Env: env, Version: version()}).Serve(in, out)
	}
	t := tools.Find(cmd)
	if t == nil {
		return fmt.Errorf("no command %q; the commands are info, new, edit, render, check, export, history, mcp, help and version", cmd)
	}
	raw, err := arguments(t, fields)
	if err != nil {
		return err
	}
	a, err := t.Run(env, raw)
	if err != nil {
		return err
	}
	data := a.JSON(true)
	if len(a.Pictures) > 0 {
		if pics == "" { // a folder of its own, so commands run at once do not share files
			if pics, err = os.MkdirTemp("", "huesos-"); err != nil {
				return err
			}
		}
		var paths []string
		for _, p := range a.Pictures {
			path, err := filepath.Abs(filepath.Join(pics, cmd+"-"+p.Name))
			if err != nil {
				return err
			}
			if err := project.WriteFile(path, p.PNG); err != nil {
				return err
			}
			paths = append(paths, path)
		}
		list, _ := json.Marshal(paths)
		data = append([]byte("{\n  \"pictures\": "+string(list)+","), data[1:]...)
	}
	_, err = fmt.Fprintln(out, string(data))
	return err
}

// field is what a command's schema says of an argument.
type field struct {
	Type  string `json:"type"`
	Items struct {
		Type string `json:"type"`
	} `json:"items"`
	Description string `json:"description"`
}

// describe reads a command's arguments from its schema.
func describe(t *tools.Tool) (map[string]field, []string) {
	var s struct {
		Properties map[string]field `json:"properties"`
		Required   []string         `json:"required"`
	}
	if err := json.Unmarshal(t.Schema, &s); err != nil {
		panic(err) // the schemas are the program's own
	}
	return s.Properties, s.Required
}

// arguments reads a command's arguments: one JSON object, or field=value pairs.
func arguments(t *tools.Tool, pairs []string) (json.RawMessage, error) {
	if len(pairs) == 1 && strings.HasPrefix(strings.TrimSpace(pairs[0]), "{") {
		return json.RawMessage(pairs[0]), nil
	}
	known, _ := describe(t)
	m := map[string]json.RawMessage{}
	for _, f := range pairs {
		k, v, ok := strings.Cut(f, "=")
		if !ok {
			return nil, fmt.Errorf("%q is neither a JSON object nor field=value", f)
		}
		if _, dup := m[k]; dup {
			return nil, fmt.Errorf("field %s is given twice", k)
		}
		if file, ok := strings.CutPrefix(v, "@"); ok {
			data, err := os.ReadFile(file)
			if err != nil {
				return nil, err
			}
			v = strings.TrimSpace(string(data))
		}
		p, ok := known[k]
		if !ok {
			return nil, fmt.Errorf("%s has no field %q; its fields: %s", t.Name, k, strings.Join(t.Fields(), ", "))
		}
		m[k] = value(p.Type, p.Items.Type, v)
	}
	return json.Marshal(m)
}

// value turns a field's text into JSON of its type: text stays text even when it looks like a
// number, and a list may be written with commas.
func value(typ, item, text string) json.RawMessage {
	isJSON := json.Valid([]byte(text))
	switch {
	case typ == "string" && (!isJSON || !strings.HasPrefix(text, `"`)), typ != "string" && typ != "array" && !isJSON:
		out, _ := json.Marshal(text)
		return out
	case typ == "array" && (!isJSON || !strings.HasPrefix(text, "[")):
		list := []json.RawMessage{}
		for _, x := range strings.Split(text, ",") {
			if x = strings.TrimSpace(x); x != "" {
				list = append(list, value(item, "", x))
			}
		}
		out, _ := json.Marshal(list)
		return out
	}
	return json.RawMessage(text)
}

func help(out io.Writer, name string) error {
	switch name {
	case "", "help", "version":
		fmt.Fprint(out, usage)
		for _, t := range tools.All() {
			first, _, _ := strings.Cut(t.Description, ". ")
			first, _, _ = strings.Cut(first, ": ")
			fmt.Fprintf(out, "  %-8s %s\n", t.Name, strings.TrimSuffix(first, "."))
		}
		return nil
	case "mcp":
		fmt.Fprint(out, "huesos mcp [--root DIR]: serves the commands as MCP tools on stdio. They read and write only\n"+
			"inside the root folder (default: the current one); messages for people go to stderr.\n")
		return nil
	}
	t := tools.Find(name)
	if t == nil {
		return fmt.Errorf("no command %q; the commands are info, new, edit, render, check, export, history, mcp, help and version", name)
	}
	known, needed := describe(t)
	fmt.Fprintf(out, "%s\n\nFields:\n", t.Description)
	for _, f := range t.Fields() {
		typ := known[f].Type
		if typ == "array" {
			typ = "list"
		}
		if slices.Contains(needed, f) {
			typ += ", needed"
		}
		fmt.Fprintf(out, "  %-12s %s (%s)\n", f, known[f].Description, typ)
	}
	return nil
}

func version() string {
	v := "0.1.0"
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return v
	}
	rev, dirty := "", ""
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			rev = s.Value
		case "vcs.modified":
			if s.Value == "true" {
				dirty = "+"
			}
		}
	}
	if len(rev) >= 7 {
		return v + " (" + rev[:7] + dirty + ")"
	}
	return v
}
