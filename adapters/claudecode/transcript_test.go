package claudecode

import (
	"testing"

	"github.com/salgozino/ai-solo-startup-framework/core/port"
)

// Shapes copied from a real `claude -p --output-format stream-json --verbose` run
// (2.1.330, claude-haiku-4-5) that read a file and ran ls.
const claudeStream = `{"type":"system","subtype":"init"}
{"type":"assistant","message":{"content":[{"type":"thinking","thinking":"secret plan","signature":"x"}]}}
{"type":"assistant","message":{"content":[{"type":"tool_use","id":"toolu_1","name":"Read","input":{"file_path":"/tmp/note.txt"},"caller":"x"}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"1\thello\n"}]}}
{"type":"assistant","message":{"content":[{"type":"tool_use","id":"toolu_2","name":"Bash","input":{"command":"ls","description":"List"}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_2","is_error":true,"content":[{"type":"text","text":"denied"}]}]}}
{"type":"assistant","message":{"content":[{"type":"text","text":"done"}]}}
{"type":"result","total_cost_usd":0.01}
`

func TestParseTranscript_ToolCallsResultsAndText(t *testing.T) {
	got := parseTranscript([]byte(claudeStream))
	want := []port.TranscriptEntry{
		{Kind: port.TranscriptToolCall, Tool: "Read", Input: `{"file_path":"/tmp/note.txt"}`},
		{Kind: port.TranscriptToolResult, Tool: "Read", Output: "1\thello\n"},
		{Kind: port.TranscriptToolCall, Tool: "Bash", Input: `{"command":"ls","description":"List"}`},
		{Kind: port.TranscriptToolResult, Tool: "Bash", Output: "denied", IsError: true},
		{Kind: port.TranscriptText, Text: "done"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		g := got[i]
		g.TS = want[i].TS
		if g != want[i] {
			t.Errorf("entry %d = %+v, want %+v", i, g, want[i])
		}
	}
}
