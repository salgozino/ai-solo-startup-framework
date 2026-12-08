package mcp_test

import (
	"context"
	"errors"
	"sort"
	"strings"
	"testing"
	"time"

	gomcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/salgozino/ai-solo-startup-framework/config"
	"github.com/salgozino/ai-solo-startup-framework/core/swarm"
	transportmcp "github.com/salgozino/ai-solo-startup-framework/transport/mcp"
)

// board records what the tools hand to the kernel.
type board struct {
	taskID  string
	created swarm.CreateTasksIn
}

func (b *board) ListLibrary(id string) (string, error) { b.taskID = id; return "roles", nil }
func (b *board) CreateTasks(id string, in swarm.CreateTasksIn) (string, error) {
	b.taskID, b.created = id, in
	return "Created: a=t1", nil
}
func (b *board) CompleteTask(id string, in swarm.CompleteTaskIn) (string, error) {
	return "", errors.New("complete_task rejected: this turn delegated work")
}
func (b *board) SubmitReview(string, swarm.SubmitReviewIn) (string, error) { return "ok", nil }
func (b *board) PostMessage(string, swarm.PostMessageIn) (string, error)   { return "ok", nil }
func (b *board) ReadBoard(string) (string, error)                          { return "board", nil }
func (b *board) ReadTask(string, swarm.ReadTaskIn) (string, error)         { return "task", nil }

func toolText(t *testing.T, r *gomcp.CallToolResult) string {
	t.Helper()
	if len(r.Content) == 0 {
		t.Fatal("tool result has no content")
	}
	return r.Content[0].(*gomcp.TextContent).Text
}

func TestSwarm_ToolsReplaceFinishTaskAndKeepPolicyActions(t *testing.T) {
	reg := transportmcp.NewRegistry()
	srv := transportmcp.New("acme", map[string]config.Policy{"telegram_send": {}}, reg, transportmcp.WithSwarm(&board{}))
	addr := startServer(t, srv)
	token, _ := reg.Mint("acme", "engineer", "t7", time.Now().Add(time.Hour))
	session := connectMCPClient(t, addr, token)

	res, err := session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range res.Tools {
		names = append(names, tool.Name)
	}
	sort.Strings(names)
	want := "complete_task,create_tasks,list_library,post_message,read_board,read_task,submit_review,telegram_send"
	if got := strings.Join(names, ","); got != want {
		t.Fatalf("tools = %s\nwant    %s", got, want)
	}
}

func TestSwarm_ToolCallsReachTheBoardAsTheTokensTask(t *testing.T) {
	b := &board{}
	reg := transportmcp.NewRegistry()
	srv := transportmcp.New("acme", nil, reg, transportmcp.WithSwarm(b))
	addr := startServer(t, srv)
	token, _ := reg.Mint("acme", "lead", "t7", time.Now().Add(time.Hour))
	session := connectMCPClient(t, addr, token)

	res, err := session.CallTool(context.Background(), &gomcp.CallToolParams{Name: "create_tasks", Arguments: map[string]any{
		"tasks": []map[string]any{{"key": "a", "title": "A", "role": "engineer", "brief": "do", "outputs": []string{"src"}, "review_by": []string{"reviewer-x"}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError || toolText(t, res) != "Created: a=t1" {
		t.Fatalf("result = %q isError=%v", toolText(t, res), res.IsError)
	}
	if b.taskID != "t7" {
		t.Errorf("board saw task %q, want the token's task t7", b.taskID)
	}
	if got := b.created.Tasks; len(got) != 1 || got[0].Role != "engineer" || got[0].Outputs[0] != "src" || got[0].ReviewBy[0] != "reviewer-x" {
		t.Errorf("decoded input = %+v", got)
	}

	// A kernel rejection is a tool error carrying the kernel's own words.
	res, err = session.CallTool(context.Background(), &gomcp.CallToolParams{Name: "complete_task", Arguments: map[string]any{"summary": "x"}})
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(toolText(t, res), "this turn delegated work") {
		t.Errorf("rejection = %q isError=%v", toolText(t, res), res.IsError)
	}
}

func TestSwarm_ToolCallForAnotherTenantIsRefused(t *testing.T) {
	b := &board{}
	reg := transportmcp.NewRegistry()
	srv := transportmcp.New("acme", nil, reg, transportmcp.WithSwarm(b))
	addr := startServer(t, srv)
	token, _ := reg.Mint("other", "lead", "t7", time.Now().Add(time.Hour))
	session := connectMCPClient(t, addr, token)
	res, err := session.CallTool(context.Background(), &gomcp.CallToolParams{Name: "read_board", Arguments: map[string]any{}})
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(toolText(t, res), "unauthorized") || b.taskID != "" {
		t.Errorf("foreign-tenant call was not refused: %q", toolText(t, res))
	}
}
