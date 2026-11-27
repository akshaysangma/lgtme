package claude

import (
	"encoding/json"
	"testing"
)

// Lines as emitted by `claude -p --output-format stream-json --verbose
// --include-partial-messages`, plus a few malformed variants.
var eventSeeds = []string{
	`{"type":"system","subtype":"init","session_id":"0b6d3a52-6f57-4c1e-9a52-2f1d0c3e9b11","model":"claude-opus-4-5","tools":["Read","Grep","Glob","Bash"],"cwd":"/tmp/repo"}`,
	`{"type":"system","subtype":"api_retry","attempt":1,"max_retries":10,"retry_delay_ms":1200,"error":"overloaded_error","session_id":"s1"}`,
	`{"type":"stream_event","event":{"type":"message_start","message":{"id":"msg_1","role":"assistant","content":[]}},"session_id":"s1","parent_tool_use_id":null}`,
	`{"type":"stream_event","event":{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}},"session_id":"s1","parent_tool_use_id":null}`,
	`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"The diff looks "}},"session_id":"s1","parent_tool_use_id":null}`,
	`{"type":"stream_event","event":{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"path\":"}},"session_id":"s1","parent_tool_use_id":"toolu_01"}`,
	`{"type":"stream_event","event":{"type":"content_block_stop","index":0},"session_id":"s1"}`,
	`{"type":"assistant","message":{"id":"msg_1","role":"assistant","content":[{"type":"text","text":"Let me read the file."},{"type":"tool_use","id":"toolu_01","name":"Read","input":{"file_path":"/tmp/repo/main.go"}}]},"session_id":"s1","parent_tool_use_id":null}`,
	`{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_02","name":"Grep","input":{"pattern":"TODO"}}]},"session_id":"s1","parent_tool_use_id":"toolu_01"}`,
	`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_01","content":"package main\n","is_error":false}]},"session_id":"s1"}`,
	`{"type":"user","message":{"role":"user","content":"Review this pull request."},"session_id":"s1"}`,
	`{"type":"result","subtype":"success","is_error":false,"duration_ms":15234,"num_turns":4,"result":"LGTM with two nits.","session_id":"s1","total_cost_usd":0.0421}`,
	`{"type":"result","subtype":"error_during_execution","is_error":true,"error":{"type":"rate_limit_error","message":"slow down"},"session_id":"s1"}`,
	`{"type":"assistant","error":"authentication_failed","message":{"role":"assistant","content":[{"type":"text","text":"Invalid API key"}]}}`,
	`{"type":"control_request","request_id":"req_1","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"ls"}}}`,
	`{"type":"assistant","message":{"content":null}}`,
	`{"type":"assistant","message":{"content":[null,{"type":"tool_use"}]}}`,
	`{"type":"stream_event","event":{"delta":null}}`,
	`{"type":"stream_event","event":{"delta":{"type":"text_delta"}}}`,
	`{"type":"x","parent_tool_use_id":"","error":null}`,
	`{"error":12345}`,
	`{"message":{"content":"`,
	`[]`,
	`null`,
	``,
}

// FuzzEventDecode checks that decoding arbitrary input into Event never
// panics, and neither do the accessors on whatever decodes.
func FuzzEventDecode(f *testing.F) {
	for _, s := range eventSeeds {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		var ev Event
		if json.Unmarshal(data, &ev) != nil {
			return
		}
		if text, ok := ev.TextDelta(); !ok && text != "" {
			t.Fatalf("TextDelta returned %q with ok=false", text)
		}
		for _, b := range ev.ToolUses() {
			if b.Type != "tool_use" {
				t.Fatalf("ToolUses returned a %q block", b.Type)
			}
		}
		_ = ev.ErrorString()
		_ = ev.IsTopLevel()
		if ev.Message != nil {
			_ = ev.Message.Content.Text()
		}
	})
}
