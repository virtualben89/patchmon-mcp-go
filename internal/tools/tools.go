// Package tools registers the PatchMon MCP tools.
package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"runtime/debug"
	"strings"
	"sync"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/virtualben89/patchmon-mcp-go/internal/patchmon"
)

const (
	maxOffset      = 1_000_000
	maxOutputBytes = 512 << 10
	workers        = 4 // parallel upstream requests per tool call
)

// Options controls which tools exist and how they behave.
type Options struct {
	AllowDelete bool
	DryRun      bool
}

type registry struct {
	srv    *mcp.Server
	client *patchmon.Client
	opts   Options
	names  []string
}

// Register adds all enabled tools and returns their names.
func Register(srv *mcp.Server, client *patchmon.Client, opts Options) []string {
	r := &registry{srv: srv, client: client, opts: opts}
	r.registerRead()
	if opts.AllowDelete {
		r.registerDelete()
	}
	return r.names
}

func ptr[T any](v T) *T { return &v }

type bounds struct{ min, max int }

type toolDef struct {
	name, title, description string
	destructive              bool
	enums                    map[string][]any
	bounds                   map[string]bounds
}

// add registers a typed tool whose result is returned as compact JSON.
func add[In any](r *registry, d toolDef, h func(context.Context, In) (any, error)) {
	schema, err := jsonschema.For[In](nil)
	if err != nil {
		panic(fmt.Sprintf("schema for %s: %v", d.name, err))
	}
	sanitizeSchema(schema)
	for prop, vals := range d.enums {
		s := schema.Properties[prop]
		if s.Items != nil {
			s = s.Items
		}
		s.Enum = vals
	}
	for prop, b := range d.bounds {
		schema.Properties[prop].Minimum = ptr(float64(b.min))
		schema.Properties[prop].Maximum = ptr(float64(b.max))
	}
	// No schema "default" values: go-sdk panics applying them to "arguments": null.

	ann := &mcp.ToolAnnotations{Title: d.title, OpenWorldHint: ptr(false)}
	if d.destructive {
		ann.DestructiveHint = ptr(true)
	} else {
		ann.ReadOnlyHint, ann.IdempotentHint = true, true
	}
	tool := &mcp.Tool{Name: d.name, Title: d.title, Description: d.description, InputSchema: schema, Annotations: ann}
	mcp.AddTool(r.srv, tool, func(ctx context.Context, _ *mcp.CallToolRequest, in In) (res *mcp.CallToolResult, _ any, _ error) {
		// A bug in one call must not take down the shared server.
		defer func() {
			if v := recover(); v != nil {
				slog.Error("tool panic", "tool", d.name, "panic", v, "stack", string(debug.Stack()))
				res = errorResult(fmt.Errorf("internal error in %s", d.name))
			}
		}()
		out, err := h(ctx, in)
		if err != nil {
			return errorResult(err), nil, nil
		}
		return jsonResult(out), nil, nil
	})
	r.names = append(r.names, d.name)
}

// sanitizeSchema turns `"type": ["null", T]` into `"type": T`, which more
// clients accept.
func sanitizeSchema(s *jsonschema.Schema) {
	if s == nil {
		return
	}
	var nonNull []string
	for _, t := range s.Types {
		if t != "null" {
			nonNull = append(nonNull, t)
		}
	}
	if len(nonNull) == 1 {
		s.Type, s.Types = nonNull[0], nil
	}
	for _, p := range s.Properties {
		sanitizeSchema(p)
	}
	sanitizeSchema(s.Items)
}

func errorResult(err error) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}}}
}

func jsonResult(v any) *mcp.CallToolResult {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return errorResult(fmt.Errorf("encoding the result failed: %w", err))
	}
	if buf.Len() > maxOutputBytes {
		return errorResult(fmt.Errorf("the result has %d KiB, more than the %d KiB limit: use filters, a smaller limit or full=false", buf.Len()>>10, maxOutputBytes>>10))
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: strings.TrimRight(buf.String(), "\n")}}}
}

// forEach runs fn(0..n-1) with bounded concurrency. A panic in fn is logged
// and handed to onPanic instead of killing the process.
func forEach(n int, fn func(int), onPanic func(int)) {
	sem := make(chan struct{}, workers)
	var wg sync.WaitGroup
	for i := range n {
		sem <- struct{}{}
		wg.Add(1)
		go func() {
			defer func() {
				if v := recover(); v != nil {
					slog.Error("worker panic", "panic", v, "stack", string(debug.Stack()))
					onPanic(i)
				}
				<-sem
				wg.Done()
			}()
			fn(i)
		}()
	}
	wg.Wait()
}

// limitOr applies the default for an omitted limit and checks the range.
func limitOr(name string, v, def, max int) (int, error) {
	if v == 0 {
		return def, nil
	}
	if v < 1 || v > max {
		return 0, fmt.Errorf("%s must be between 1 and %d", name, max)
	}
	return v, nil
}

// paginate cuts one page out of items and writes paging fields into out.
func paginate[T any](items []T, limit, offset int, out map[string]any) ([]T, error) {
	if offset < 0 || offset > maxOffset {
		return nil, fmt.Errorf("offset must be between 0 and %d", maxOffset)
	}
	out["total"] = len(items)
	start := min(offset, len(items))
	end := min(start+limit, len(items))
	if end < len(items) {
		out["next_offset"] = end
	}
	return append([]T{}, items[start:end]...), nil
}
