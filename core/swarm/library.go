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
	// SkillNames are the skills this role may read: directories under swarm.yaml's skills:
	// dir, each with a SKILL.md. They are listed in the system prompt, never inlined.
	SkillNames []string `yaml:"skills"`

	// Skills are SkillNames resolved by ResolveSkills.
	Skills []Skill `yaml:"-"`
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

// Skill is an Agent Skills directory (<name>/SKILL.md) a role may read.
type Skill struct {
	Name        string
	Description string
	Dir         string // absolute directory of the skill
	Path        string // absolute path of its SKILL.md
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

// LoadRole reads one role file with the same rules as LoadLibrary (the role bench compares
// a library role with another version of it).
func LoadRole(path string) (*Role, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	return loadRole(abs)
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
	seen := map[string]bool{}
	for _, s := range r.SkillNames {
		if !roleNameRE.MatchString(s) {
			return nil, fmt.Errorf("library: %s: skill %q must match %s", path, s, roleNameRE)
		}
		if seen[s] {
			return nil, fmt.Errorf("library: %s: skill %q is listed twice", path, s)
		}
		seen[s] = true
	}
	return r, nil
}

// ResolveSkills fills every role's Skills from dir (swarm.yaml's skills:, "" when it is not
// set). A declared skill that is missing or invalid is an error: the swarm does not start.
func ResolveSkills(lib map[string]*Role, dir string) error {
	for _, r := range sortedRoles(lib) {
		if len(r.SkillNames) == 0 {
			continue
		}
		if dir == "" {
			return fmt.Errorf("library: role %q declares skills but swarm.yaml has no skills: directory", r.Name)
		}
		r.Skills = nil
		for _, name := range r.SkillNames {
			s, err := loadSkill(dir, name)
			if err != nil {
				return fmt.Errorf("library: role %q: skill %q: %w", r.Name, name, err)
			}
			r.Skills = append(r.Skills, s)
		}
	}
	return nil
}

func loadSkill(root, name string) (Skill, error) {
	skillDir := filepath.Join(root, name)
	path := filepath.Join(skillDir, "SKILL.md")
	raw, err := os.ReadFile(path)
	if err != nil {
		return Skill{}, err
	}
	rest, ok := bytes.CutPrefix(raw, []byte("---\n"))
	front, _, found := bytes.Cut(rest, []byte("\n---"))
	if !ok || !found {
		return Skill{}, fmt.Errorf("%s: missing frontmatter (--- ... ---)", path)
	}
	// Other Agent Skills keys (license, metadata, allowed-tools...) are allowed.
	var meta struct {
		Name        string `yaml:"name"`
		Description string `yaml:"description"`
	}
	if err := yaml.Unmarshal(front, &meta); err != nil {
		return Skill{}, fmt.Errorf("%s: %w", path, err)
	}
	switch {
	case meta.Name != name:
		return Skill{}, fmt.Errorf("%s: name %q must equal the directory name %q", path, meta.Name, name)
	case strings.TrimSpace(meta.Description) == "":
		return Skill{}, fmt.Errorf("%s: description is required (the agent decides by it when to read the skill)", path)
	}
	return Skill{Name: name, Description: strings.TrimSpace(meta.Description), Dir: skillDir, Path: path}, nil
}

// SystemPrompt is the role's system prompt as providers receive it: the Markdown body,
// plus a list of its skills by reference. The agent reads a skill when its task calls for
// it; the framework never inlines one, so an unused skill costs no tokens.
func (r *Role) SystemPrompt() string {
	if len(r.Skills) == 0 {
		return r.Prompt + "\n"
	}
	var b strings.Builder
	b.WriteString(r.Prompt + "\n\n## Skills\n\n")
	b.WriteString("Specialized guidance you can read with your file tools. Read a skill's SKILL.md when your task calls for it; files it mentions are relative to its directory.\n\n")
	for _, s := range r.Skills {
		fmt.Fprintf(&b, "- %s: %s (%s)\n", s.Name, s.Description, s.Path)
	}
	return b.String()
}

func sortedRoles(lib map[string]*Role) []*Role {
	out := make([]*Role, 0, len(lib))
	for _, r := range lib {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
