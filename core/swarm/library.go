package swarm

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Role is one entry of the agent library: a Markdown file whose frontmatter declares the
// role and whose body is the agent's system prompt.
type Role struct {
	// Name is how a coordinator staffs a task with this role.
	Name string `yaml:"name"`
	// Description is what the coordinator reads to choose a role.
	Description string `yaml:"description"`
	// Tier selects the provider and model (declared in swarm.yaml).
	Tier string `yaml:"tier"`
	// CanDelegate lets the role create tasks (coordinators and leads).
	CanDelegate bool `yaml:"can_delegate"`
	// Reviewer marks a review-panel role: it only ever runs review tasks.
	Reviewer bool `yaml:"reviewer"`
	// AllowedActions are the risk_policy action kinds this role may request.
	AllowedActions []string `yaml:"allowed_actions"`
	// MCPServers are the role's own stdio MCP servers (pi provider only).
	MCPServers map[string]RoleMCPServer `yaml:"mcp_servers"`
	// MaxTurns overrides limits.max_turns_per_task for this role when positive.
	MaxTurns int `yaml:"max_turns"`
	// Env names environment variables this role's sandboxed turns receive (all others are
	// dropped, see swarm.yaml sandbox.env).
	Env []string `yaml:"env"`

	// Path is the role file; providers pass it as the system prompt file.
	Path string `yaml:"-"`
	// Prompt is the Markdown body.
	Prompt string `yaml:"-"`
}

// RoleMCPServer is a stdio MCP server a role declares.
type RoleMCPServer struct {
	Command string   `yaml:"command"`
	Args    []string `yaml:"args"`
}

var roleNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// LoadLibrary reads every *.md file in dir as a Role. Unknown frontmatter keys are
// rejected, like the rest of the configuration.
func LoadLibrary(dir string) (map[string]*Role, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("library: %w", err)
	}
	lib := map[string]*Role{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		path, err := filepath.Abs(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		r, err := loadRole(path)
		if err != nil {
			return nil, err
		}
		if prev, dup := lib[r.Name]; dup {
			return nil, fmt.Errorf("library: role %q is declared by both %s and %s", r.Name, prev.Path, path)
		}
		lib[r.Name] = r
	}
	if len(lib) == 0 {
		return nil, fmt.Errorf("library: %s has no role files (*.md)", dir)
	}
	return lib, nil
}

func loadRole(path string) (*Role, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("library: %w", err)
	}
	rest, ok := bytes.CutPrefix(raw, []byte("---\n"))
	front, body, found := bytes.Cut(rest, []byte("\n---\n"))
	if !ok || !found {
		return nil, fmt.Errorf("library: %s: missing frontmatter (--- ... ---)", path)
	}
	r := &Role{Path: path, Prompt: strings.TrimSpace(string(body))}
	dec := yaml.NewDecoder(bytes.NewReader(front))
	dec.KnownFields(true)
	if err := dec.Decode(r); err != nil {
		return nil, fmt.Errorf("library: %s: %w", path, err)
	}
	switch {
	case !roleNameRE.MatchString(r.Name):
		return nil, fmt.Errorf("library: %s: name %q must match %s", path, r.Name, roleNameRE)
	case strings.TrimSpace(r.Description) == "":
		return nil, fmt.Errorf("library: %s: description is required (coordinators choose roles by it)", path)
	case r.Tier == "":
		return nil, fmt.Errorf("library: %s: tier is required", path)
	case r.Reviewer && r.CanDelegate:
		return nil, fmt.Errorf("library: %s: a reviewer cannot delegate", path)
	case r.Prompt == "":
		return nil, fmt.Errorf("library: %s: the prompt body is empty", path)
	case r.MaxTurns < 0:
		return nil, fmt.Errorf("library: %s: max_turns must not be negative", path)
	}
	for name, srv := range r.MCPServers {
		if srv.Command == "" {
			return nil, fmt.Errorf("library: %s: mcp_servers.%s: command is required", path, name)
		}
	}
	return r, nil
}

func sortedRoles(lib map[string]*Role) []*Role {
	out := make([]*Role, 0, len(lib))
	for _, r := range lib {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
