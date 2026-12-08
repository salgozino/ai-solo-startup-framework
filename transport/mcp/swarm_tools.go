package mcp

import (
	"context"

	gomcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/salgozino/ai-solo-startup-framework/core/swarm"
)

// SwarmBoard is the kernel as the swarm tools see it. Every method takes the id of the
// task whose turn is running — resolved here from the per-invocation bearer token, never
// taken from the model — and returns the text the model reads. An error is returned to the
// model as a tool error, so its text must say what to do instead.
type SwarmBoard interface {
	ListLibrary(taskID string) (string, error)
	CreateTasks(taskID string, in swarm.CreateTasksIn) (string, error)
	CompleteTask(taskID string, in swarm.CompleteTaskIn) (string, error)
	SubmitReview(taskID string, in swarm.SubmitReviewIn) (string, error)
	PostMessage(taskID string, in swarm.PostMessageIn) (string, error)
	ReadBoard(taskID string) (string, error)
	ReadTask(taskID string, in swarm.ReadTaskIn) (string, error)
}

// WithSwarm makes the server a swarm's tool endpoint: it registers the swarm tools next to
// the policy action tools and drops finish_task. Unlike action tools, swarm tools are
// synchronous: they run against the board and return its answer in the same call.
func WithSwarm(board SwarmBoard) Option {
	return func(o *options) { o.swarm = board }
}

type noInput struct{}

func registerSwarmTools(srv *gomcp.Server, tenant string, registry *Registry, board SwarmBoard) {
	addSwarmTool(srv, tenant, registry, swarm.ToolListLibrary,
		"List the agent roles you can staff tasks with, and the reviewer roles for review panels.",
		func(id string, _ noInput) (string, error) { return board.ListLibrary(id) })
	addSwarmTool(srv, tenant, registry, swarm.ToolCreateTasks,
		"Create every task of your next phase in one call. Your turn then ends; you are resumed with their results once all of them finished.",
		board.CreateTasks)
	addSwarmTool(srv, tenant, registry, swarm.ToolCompleteTask,
		"Close your task with a short summary and the paths of the files you produced. Rejected in a turn that created tasks.",
		board.CompleteTask)
	addSwarmTool(srv, tenant, registry, swarm.ToolSubmitReview,
		"Submit your review verdict for the deliverable under review.",
		board.SubmitReview)
	addSwarmTool(srv, tenant, registry, swarm.ToolPostMessage,
		"Send a short message to another task's agent. It is read at that task's next turn and recorded in the swarm log.",
		board.PostMessage)
	addSwarmTool(srv, tenant, registry, swarm.ToolReadBoard,
		"Read the swarm task board: every task with its status and result summary.",
		func(id string, _ noInput) (string, error) { return board.ReadBoard(id) })
	addSwarmTool(srv, tenant, registry, swarm.ToolReadTask,
		"Read one task in full: brief, status, result, artifacts, owned paths.",
		board.ReadTask)
}

func addSwarmTool[In any](srv *gomcp.Server, tenant string, registry *Registry, name, description string, call func(taskID string, in In) (string, error)) {
	gomcp.AddTool(srv, &gomcp.Tool{Name: name, Description: description},
		func(_ context.Context, req *gomcp.CallToolRequest, in In) (*gomcp.CallToolResult, any, error) {
			fail := func(msg string) (*gomcp.CallToolResult, any, error) {
				return &gomcp.CallToolResult{IsError: true, Content: []gomcp.Content{&gomcp.TextContent{Text: msg}}}, nil, nil
			}
			if req.Extra == nil || req.Extra.TokenInfo == nil {
				return fail("no auth token present")
			}
			inv, err := registry.Resolve(req.Extra.TokenInfo.UserID, tenant)
			if err != nil {
				return fail("unauthorized: " + err.Error())
			}
			out, err := call(inv.taskID, in)
			if err != nil {
				return fail(err.Error())
			}
			return &gomcp.CallToolResult{Content: []gomcp.Content{&gomcp.TextContent{Text: out}}}, nil, nil
		})
}
