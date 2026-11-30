package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/lendradev/aimem/internal/engine"
)

// rpcCall drives one MCP request through the server handler and returns the
// decoded response.
func rpcCall(t *testing.T, eng *engine.Engine, method string, params any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	var id json.RawMessage = json.RawMessage(`1`)
	resp := handleRPC(eng, rpcRequest{JSONRPC: "2.0", ID: id, Method: method, Params: raw}, mcpTools())
	if resp == nil {
		return nil
	}
	out, err := json.Marshal(resp)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(out, &decoded); err != nil {
		t.Fatal(err)
	}
	return decoded
}

// mcpTools returns the same tool definitions the server serves.
func mcpTools() []toolDef {
	return buildTools()
}

// openTestEngine opens an engine pointed at the temp scopes set by withEnv.
func openTestEngine(t *testing.T) *engine.Engine {
	t.Helper()
	eng, err := openEngine("")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeEngine(eng) })
	return eng
}

func resultMap(t *testing.T, resp map[string]any) map[string]any {
	t.Helper()
	res, ok := resp["result"].(map[string]any)
	if !ok {
		t.Fatalf("response has no result object: %v", resp)
	}
	return res
}

func TestMCPServerDiscoverAdvertisesModernVersion(t *testing.T) {
	withEnv(t)
	eng := openTestEngine(t)

	resp := rpcCall(t, eng, "server/discover", map[string]any{})
	res := resultMap(t, resp)

	if res["resultType"] != "complete" {
		t.Fatalf("resultType = %v, want complete", res["resultType"])
	}
	versions, ok := res["supportedVersions"].([]any)
	if !ok || len(versions) == 0 {
		t.Fatalf("supportedVersions = %v, want a non-empty list", res["supportedVersions"])
	}
	found := false
	for _, v := range versions {
		if v == protocolVersionModern {
			found = true
		}
	}
	if !found {
		t.Fatalf("supportedVersions = %v, want it to contain %s", versions, protocolVersionModern)
	}
	if _, ok := res["capabilities"]; !ok {
		t.Fatal("discover result has no capabilities")
	}
	if _, ok := res["instructions"]; !ok {
		t.Fatal("discover result has no instructions")
	}
}

func TestMCPInitializeEchoesRequestedLegacyVersion(t *testing.T) {
	withEnv(t)
	eng := openTestEngine(t)

	for _, want := range []string{"2024-11-05", "2025-06-18", "2025-11-25"} {
		resp := rpcCall(t, eng, "initialize", map[string]any{"protocolVersion": want})
		res := resultMap(t, resp)
		if res["protocolVersion"] != want {
			t.Fatalf("protocolVersion = %v, want %s", res["protocolVersion"], want)
		}
		if _, ok := res["instructions"]; !ok {
			t.Fatal("initialize result has no instructions")
		}
	}
}

func TestMCPInitializeFallsBackForUnknownVersion(t *testing.T) {
	withEnv(t)
	eng := openTestEngine(t)

	resp := rpcCall(t, eng, "initialize", map[string]any{"protocolVersion": "1999-01-01"})
	res := resultMap(t, resp)
	if res["protocolVersion"] != legacyProtocolVersions[0] {
		t.Fatalf("protocolVersion = %v, want %s", res["protocolVersion"], legacyProtocolVersions[0])
	}
}

func TestMCPToolsCarryAnnotations(t *testing.T) {
	withEnv(t)
	eng := openTestEngine(t)

	resp := rpcCall(t, eng, "tools/list", map[string]any{})
	res := resultMap(t, resp)
	tools, ok := res["tools"].([]any)
	if !ok {
		t.Fatalf("tools/list result has no tools array: %v", res)
	}
	if len(tools) != 3 {
		t.Fatalf("got %d tools, want 3", len(tools))
	}
	for _, entry := range tools {
		tool := entry.(map[string]any)
		annotations, ok := tool["annotations"].(map[string]any)
		if !ok {
			t.Fatalf("tool %v has no annotations", tool["name"])
		}
		if _, ok := annotations["readOnlyHint"]; !ok {
			t.Fatalf("tool %v has no readOnlyHint", tool["name"])
		}
	}
	recall := tools[0].(map[string]any)
	recallAnnotations := recall["annotations"].(map[string]any)
	if recallAnnotations["readOnlyHint"] != true {
		t.Fatalf("memory_recall readOnlyHint = %v, want true", recallAnnotations["readOnlyHint"])
	}
}

func TestMCPToolCallReportsExecutionErrorAsResult(t *testing.T) {
	withEnv(t)
	eng := openTestEngine(t)

	resp := rpcCall(t, eng, "tools/call", map[string]any{
		"name":      "memory_remember",
		"arguments": map[string]any{"title": ""},
	})
	if _, hasErr := resp["error"]; hasErr {
		t.Fatalf("validation failure must not be a protocol error: %v", resp)
	}
	res := resultMap(t, resp)
	if res["isError"] != true {
		t.Fatalf("isError = %v, want true", res["isError"])
	}
}

func TestMCPToolCallRoundTrip(t *testing.T) {
	withEnv(t)
	eng := openTestEngine(t)

	resp := rpcCall(t, eng, "tools/call", map[string]any{
		"name":      "memory_remember",
		"arguments": map[string]any{"title": "Go is the language", "kind": "decision"},
	})
	res := resultMap(t, resp)
	if res["isError"] == true {
		t.Fatalf("remember failed: %v", res)
	}
	content, ok := res["content"].([]any)
	if !ok || len(content) == 0 {
		t.Fatalf("result has no content: %v", res)
	}
	block := content[0].(map[string]any)
	text := block["text"].(string)
	if !strings.HasPrefix(text, "saved ") {
		t.Fatalf("text = %q, want it to start with saved", text)
	}

	recall := rpcCall(t, eng, "tools/call", map[string]any{
		"name":      "memory_recall",
		"arguments": map[string]any{"query": "Go language"},
	})
	recallRes := resultMap(t, recall)
	recallContent := recallRes["content"].([]any)
	recallText := recallContent[0].(map[string]any)["text"].(string)
	if !strings.Contains(recallText, "Go is the language") {
		t.Fatalf("recall text = %q, want it to contain the stored title", recallText)
	}
}

func TestMCPUnknownMethodReturnsMethodNotFound(t *testing.T) {
	withEnv(t)
	eng := openTestEngine(t)

	resp := rpcCall(t, eng, "does/not/exist", map[string]any{})
	errObj, ok := resp["error"].(map[string]any)
	if !ok {
		t.Fatalf("unknown method did not return an error: %v", resp)
	}
	if code := errObj["code"]; code != float64(-32601) {
		t.Fatalf("code = %v, want -32601", code)
	}
}

// The modern revision requires every result to carry resultType, and the
// paginated ones also need ttlMs and cacheScope. A client that negotiates
// 2026-07-28 complains when they are missing.
func TestMCPModernResultsCarryRequiredFields(t *testing.T) {
	withEnv(t)
	eng := openTestEngine(t)

	list := resultMap(t, rpcCall(t, eng, "tools/list", map[string]any{}))
	for _, field := range []string{"resultType", "ttlMs", "cacheScope"} {
		if _, ok := list[field]; !ok {
			t.Fatalf("tools/list result has no %s: %v", field, list)
		}
	}

	call := resultMap(t, rpcCall(t, eng, "tools/call", map[string]any{
		"name":      "memory_recall",
		"arguments": map[string]any{"query": "anything"},
	}))
	if _, ok := call["resultType"]; !ok {
		t.Fatalf("tools/call result has no resultType: %v", call)
	}
}
