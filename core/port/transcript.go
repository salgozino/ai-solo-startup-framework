package port

import (
	"context"
	"time"
)

// Transcript entry kinds.
const (
	TranscriptText       = "text"        // what the agent said
	TranscriptToolCall   = "tool_call"   // a tool it called, with the arguments
	TranscriptToolResult = "tool_result" // what the tool returned
)

// TranscriptEntry is one step of a turn, for a human to read afterwards. It is display
// only: nothing in the framework acts on it (action intents come from the MCP sink).
type TranscriptEntry struct {
	TS      time.Time `json:"ts"`
	Kind    string    `json:"kind"`
	Tool    string    `json:"tool,omitempty"`
	Text    string    `json:"text,omitempty"`   // text
	Input   string    `json:"input,omitempty"`  // tool_call: the arguments as JSON
	Output  string    `json:"output,omitempty"` // tool_result
	IsError bool      `json:"is_error,omitempty"`
	// Truncated reports that the recorder cut the entry to its size limit.
	Truncated bool `json:"truncated,omitempty"`
}

type transcriptObserverKey struct{}

// WithTranscriptObserver returns a context that asks RunTask to report each step of the
// turn as the CLI reports it. Adapters whose CLI does not expose its steps never call it.
func WithTranscriptObserver(ctx context.Context, fn func(TranscriptEntry)) context.Context {
	return context.WithValue(ctx, transcriptObserverKey{}, fn)
}

// ObserveTranscript reports one step to the observer set by WithTranscriptObserver, if any.
func ObserveTranscript(ctx context.Context, e TranscriptEntry) {
	if fn, ok := ctx.Value(transcriptObserverKey{}).(func(TranscriptEntry)); ok && fn != nil {
		fn(e)
	}
}
