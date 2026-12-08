// Package port defines the seam between the framework core and external providers/gateways.
// Nothing in core/ imports adapters/ or gateways/; only cmd/company wires concretes to these ports.
package port

import (
	"context"
	"time"

	"github.com/salgozino/ai-solo-startup-framework/core/address"
)

// ActionIntent is an action a provider wants to perform (e.g. "telegram_send").
// The policy engine classifies each intent before any external effect occurs.
type ActionIntent struct {
	// Kind is the action identifier declared in risk_policy (e.g. "telegram_send").
	Kind string
	// Payload carries action-specific data (e.g. message body, recipient hint).
	Payload map[string]any
}

// ProviderCapabilities is the set of capabilities a provider declares.
// The supervisor queries this before or independently of any specific invocation.
// Zero value is valid: zero ContextBudget means no cap; nil ActionKinds means no tool kinds declared.
type ProviderCapabilities struct {
	// ContextBudget is the maximum number of characters for assembled BoundedContext.
	// Zero means no cap.
	ContextBudget int
	// ActionKinds lists the action kinds this provider can emit as MCP tool calls.
	ActionKinds []string
}

// ProviderResult is the outcome of a RunTask call.
// It carries the task output and any action intents the provider wants to perform.
type ProviderResult struct {
	// Output is the human-readable or structured result from the task.
	Output string
	// ActionIntents lists any actions the provider requests; classified by the policy engine.
	ActionIntents []ActionIntent
	// Usage is what the provider CLI reported for this invocation. Zero when it reported
	// nothing; it is never estimated.
	Usage Usage
}

// Usage is the token and cost accounting of one RunTask call, as reported by the CLI.
type Usage struct {
	InputTokens     int64   `json:"input_tokens"`
	OutputTokens    int64   `json:"output_tokens"`
	CacheReadTokens int64   `json:"cache_read_tokens"`
	CostUSD         float64 `json:"cost_usd"`
}

// Add returns the field-wise sum of u and v.
func (u Usage) Add(v Usage) Usage {
	return Usage{InputTokens: u.InputTokens + v.InputTokens, OutputTokens: u.OutputTokens + v.OutputTokens,
		CacheReadTokens: u.CacheReadTokens + v.CacheReadTokens, CostUSD: u.CostUSD + v.CostUSD}
}

type usageObserverKey struct{}

// WithUsageObserver returns a context that asks RunTask to report usage as the CLI
// reports it, one call per increment, instead of only in the final ProviderResult. A
// caller that logs each increment keeps an exact account even when the turn is killed or
// the process dies mid-turn. The increments sum to ProviderResult.Usage. Adapters whose
// CLI reports usage only at the end never call it.
func WithUsageObserver(ctx context.Context, fn func(Usage)) context.Context {
	return context.WithValue(ctx, usageObserverKey{}, fn)
}

// ObserveUsage reports one usage increment to the observer set by WithUsageObserver, if any.
func ObserveUsage(ctx context.Context, u Usage) {
	if fn, ok := ctx.Value(usageObserverKey{}).(func(Usage)); ok && fn != nil {
		fn(u)
	}
}

type processObserverKey struct{}

// WithProcessObserver returns a context that asks RunTask to report the pid of the CLI
// process it starts. A caller that records it can find and stop that process after its
// own crash, when nothing else still holds a handle on it.
func WithProcessObserver(ctx context.Context, fn func(pid int)) context.Context {
	return context.WithValue(ctx, processObserverKey{}, fn)
}

// ObserveProcess reports a started CLI process to the observer set by WithProcessObserver.
func ObserveProcess(ctx context.Context, pid int) {
	if fn, ok := ctx.Value(processObserverKey{}).(func(int)); ok && fn != nil {
		fn(pid)
	}
}

type workDirKey struct{}

// WithWorkDir returns a context that asks RunTask to start the provider CLI in dir.
// It is per call, not per adapter: one adapter serves many tasks, each with its own
// workspace. Without it the CLI inherits the framework process's working directory.
func WithWorkDir(ctx context.Context, dir string) context.Context {
	return context.WithValue(ctx, workDirKey{}, dir)
}

// WorkDir returns the directory set by WithWorkDir, or "".
func WorkDir(ctx context.Context) string {
	dir, _ := ctx.Value(workDirKey{}).(string)
	return dir
}

// TaskResult holds the outcome of a completed task.
type TaskResult struct {
	// Output is the human-readable or structured result from the task.
	Output string
	// Metadata carries arbitrary key-value pairs the provider may include.
	Metadata map[string]any
}

// TaskOptions carries optional parameters for SendTask.
type TaskOptions struct {
	Tenant       string
	BudgetTokens int
	SessionID    string
	// Blocking, when true, makes SendTask wait until the task reaches a terminal state.
	Blocking bool
}

// Provider is the port that the framework core uses for local task execution and lifecycle
// reporting. Implementations live in adapters/; cmd/company injects them.
//
// Provider is scoped to local execution and lifecycle reporting, not A2A networking: it
// declares no method for sending a message to, streaming from, or resolving the address of a
// peer agent over A2A. Outbound A2A networking (addressing a peer, sending to it, and blocking
// for its terminal result) is exclusively the responsibility of the dedicated delegation port
// (agent-delegation capability, core/port.Delegator) and the A2A client (a2a-client capability,
// transport/a2a); Provider MUST NOT be extended to reintroduce it.
//
// Contract invariants:
//   - Provider is stateless from the caller's perspective; no session state is retained.
type Provider interface {
	// Complete reports that taskID finished successfully with the given result.
	// Idempotent: calling Complete on an already-complete task MUST return nil.
	Complete(taskID string, result TaskResult) error

	// CompleteError reports that taskID finished with a failure.
	// Idempotent: calling CompleteError on an already-failed task MUST return nil.
	CompleteError(taskID string, agentErr error) error

	// SendTask dispatches a capability task to target with the given input and options.
	// Returns the assigned taskID. opts may be nil.
	SendTask(ctx context.Context, target address.A2AAddress, capability string, input map[string]any, opts *TaskOptions) (taskID string, err error)

	// RunTask executes the task locally (e.g. by spawning a Claude Code subprocess).
	// Returns a ProviderResult that may include action intents for policy classification.
	// The supervisor calls this when it is acting as the executing agent, not as a router.
	RunTask(ctx context.Context, taskID string, input string) (ProviderResult, error)

	// Capabilities returns the provider's declared capability set.
	// The supervisor queries this before context assembly to apply the declared ContextBudget
	// when no operator override is configured. Safe to call from any goroutine.
	Capabilities() ProviderCapabilities
}

// BoundedContext carries the assembled context passed into a task invocation.
// It is pre-capped by the supervisor according to ProviderCapabilities.ContextBudget.
type BoundedContext struct {
	// Messages is the ordered slice of prior messages/resolutions, oldest first.
	Messages []ContextMessage
	// Truncated is true when the original context exceeded the budget and was trimmed.
	Truncated bool
	// TruncationMarker is the marker prepended when Truncated is true.
	TruncationMarker string
}

// ContextMessage is a single entry in a BoundedContext.
type ContextMessage struct {
	Role    string
	Content string
	At      time.Time
}

// ResumePoint carries data the supervisor provides when resuming a previously parked task.
// The provider receives it as part of the invocation; no provider-side session is required.
type ResumePoint struct {
	// TaskID is the original task being resumed.
	TaskID string
	// ApprovalToken is the opaque token minted by the policy engine for this resumption.
	ApprovalToken string
	// Input carries the resume-specific input (e.g. human verdict, new message parts).
	Input string
}
