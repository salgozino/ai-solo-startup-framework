package claudecode

import (
	"bytes"
	"encoding/json"
	"strings"
	"time"

	"github.com/salgozino/ai-solo-startup-framework/core/port"
)

// parseTranscript reads the steps of a turn out of a stream-json stream, for display only:
// assistant text, tool_use blocks (name, input) and the tool_result blocks that answer
// them. ActionIntents never come from here (they come from the MCP sink). Thinking blocks
// are never read. Shapes verified against claude 2.1.330: tool_result content is a string
// or an array of {"type":"text"} blocks.
func parseTranscript(raw []byte) []port.TranscriptEntry {
	type block struct {
		Type      string          `json:"type"`
		Text      string          `json:"text"`
		ID        string          `json:"id"`
		Name      string          `json:"name"`
		Input     json.RawMessage `json:"input"`
		ToolUseID string          `json:"tool_use_id"`
		Content   json.RawMessage `json:"content"`
		IsError   bool            `json:"is_error"`
	}
	var out []port.TranscriptEntry
	names := map[string]string{}
	now := time.Now()
	for _, line := range bytes.Split(raw, []byte("\n")) {
		var ev struct {
			Type    string `json:"type"`
			Message *struct {
				Content []block `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(bytes.TrimSpace(line), &ev) != nil || ev.Message == nil {
			continue
		}
		for _, b := range ev.Message.Content {
			switch {
			case ev.Type == "assistant" && b.Type == "text" && strings.TrimSpace(b.Text) != "":
				out = append(out, port.TranscriptEntry{TS: now, Kind: port.TranscriptText, Text: b.Text})
			case ev.Type == "assistant" && b.Type == "tool_use":
				names[b.ID] = b.Name
				out = append(out, port.TranscriptEntry{TS: now, Kind: port.TranscriptToolCall, Tool: b.Name, Input: compactJSON(b.Input)})
			case ev.Type == "user" && b.Type == "tool_result":
				out = append(out, port.TranscriptEntry{TS: now, Kind: port.TranscriptToolResult, Tool: names[b.ToolUseID],
					Output: resultText(b.Content), IsError: b.IsError})
			}
		}
	}
	return out
}

func resultText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) == nil {
		var sb strings.Builder
		for _, p := range parts {
			if p.Type == "text" {
				sb.WriteString(p.Text)
			}
		}
		return sb.String()
	}
	return string(raw)
}

func compactJSON(raw json.RawMessage) string {
	var v any
	if len(raw) == 0 || json.Unmarshal(raw, &v) != nil {
		return string(raw)
	}
	b, err := json.Marshal(v)
	if err != nil {
		return string(raw)
	}
	return string(b)
}
