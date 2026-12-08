package pi

import (
	"strings"
	"testing"

	"github.com/salgozino/ai-solo-startup-framework/core/port"
)

// Shapes copied from a real `pi -p --mode json` run (pi 1.6.0, anthropic/claude-haiku-4-5)
// that read a file and ran `ls`: assistant toolCall blocks, then toolResult messages.
const toolStream = `{"type":"session"}
{"type":"message_end","message":{"role":"user","content":[{"type":"text","text":"Read note.txt"}]}}
{"type":"message_end","message":{"role":"assistant","content":[{"type":"thinking","thinking":"secret plan","thinkingSignature":"x"},{"type":"toolCall","id":"toolu_1","name":"read","arguments":{"path":"note.txt","offset":null,"limit":null}},{"type":"toolCall","id":"toolu_2","name":"bash","arguments":{"command":"ls","timeout":null}}],"usage":{"input":10,"output":2,"cost":{"total":0.01}}}}
{"type":"tool_execution_end","toolCallId":"toolu_1","toolName":"read","isError":false}
{"type":"message_end","message":{"role":"toolResult","toolCallId":"toolu_1","toolName":"read","isError":false,"timestamp":1796670030201,"content":[{"type":"text","text":"hello\n"}]}}
{"type":"message_end","message":{"role":"toolResult","toolCallId":"toolu_2","toolName":"bash","isError":true,"timestamp":1796670030202,"content":[{"type":"text","text":"ls: denied"}]}}
{"type":"message_end","message":{"role":"assistant","content":[{"type":"thinking","thinking":"ok"},{"type":"text","text":"done"}],"usage":{"input":5,"output":1,"cost":{"total":0.01}}}}
`

func TestParseStream_ReportsTheTurnsStepsInOrder(t *testing.T) {
	var steps []port.TranscriptEntry
	res, err := parseStream(strings.NewReader(toolStream), 1<<20, nil, func(e port.TranscriptEntry) { steps = append(steps, e) })
	if err != nil {
		t.Fatal(err)
	}
	if res.text != "done" {
		t.Errorf("text = %q", res.text)
	}
	want := []port.TranscriptEntry{
		{Kind: port.TranscriptToolCall, Tool: "read", Input: `{"limit":null,"offset":null,"path":"note.txt"}`},
		{Kind: port.TranscriptToolCall, Tool: "bash", Input: `{"command":"ls","timeout":null}`},
		{Kind: port.TranscriptToolResult, Tool: "read", Output: "hello\n"},
		{Kind: port.TranscriptToolResult, Tool: "bash", Output: "ls: denied", IsError: true},
		{Kind: port.TranscriptText, Text: "done"},
	}
	if len(steps) != len(want) {
		t.Fatalf("steps = %+v", steps)
	}
	for i, w := range want {
		got := steps[i]
		if got.TS.IsZero() {
			t.Errorf("step %d has no time", i)
		}
		got.TS = w.TS
		if got != w {
			t.Errorf("step %d = %+v, want %+v", i, got, w)
		}
	}
	// thinking is never recorded
	for _, s := range steps {
		if strings.Contains(s.Text+s.Input+s.Output, "secret plan") {
			t.Errorf("thinking leaked into the transcript: %+v", s)
		}
	}
}
