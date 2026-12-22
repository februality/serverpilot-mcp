package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
)

// The update notice must reach the model without touching content[0], which
// callers parse as JSON or file text, and must not be spent on an error.
func TestUpdateNotice(t *testing.T) {
	fail := true
	d, _ := newTestDeps(t, func(w http.ResponseWriter, _ *http.Request) {
		if fail {
			w.WriteHeader(500)
			return
		}
		_, _ = w.Write([]byte(`{"data":[]}`))
	})
	notices := []string{"update available"}
	d.UpdateNotice = func() string {
		if len(notices) == 0 {
			return ""
		}
		n := notices[0]
		notices = notices[1:]
		return n
	}
	srv := New(d)
	call := func() mcp.CallToolResult {
		t.Helper()
		msg := srv.HandleMessage(context.Background(), json.RawMessage(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"sp_list_servers","arguments":{}}}`))
		res, ok := msg.(mcp.JSONRPCResponse)
		if !ok {
			t.Fatalf("got %T", msg)
		}
		switch r := res.Result.(type) {
		case mcp.CallToolResult:
			return r
		case *mcp.CallToolResult:
			return *r
		}
		t.Fatalf("result is %T", res.Result)
		return mcp.CallToolResult{}
	}
	text := func(c mcp.Content) string { return c.(mcp.TextContent).Text }

	if r := call(); !r.IsError || len(r.Content) != 1 || len(notices) != 1 {
		t.Errorf("error result: %+v", r.Content)
	}
	fail = false
	if r := call(); len(r.Content) != 2 || text(r.Content[0]) != "[]" || text(r.Content[1]) != "update available" {
		t.Errorf("first success: %+v", r.Content)
	}
	if r := call(); len(r.Content) != 1 {
		t.Errorf("notice repeated: %+v", r.Content)
	}
}
