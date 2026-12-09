package claude

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"unicode"

	"github.com/bobmcallan/satelle/internal/integration/common"
)

const (
	hookFile      = ".claude/settings.json"
	autoModeFile  = "~/.claude/settings.json"
	autoModeSeed  = "$defaults"
	gateMatcher   = "Edit|Write|MultiEdit|NotebookEdit|Bash|Grep|Glob"
	projectDirVar = "CLAUDE_PROJECT_DIR"
	callerMarker  = "CLAUDECODE"
	shellToolName = "Bash"
)

var keys = common.PayloadKeys{
	Event:     []string{"hook_event_name"},
	Session:   []string{"session_id"},
	Model:     []string{"model"},
	Tool:      []string{"tool_name"},
	ToolInput: []string{"tool_input"},
	Path:      []string{"file_path", "notebook_path", "path"},
	Command:   []string{"command"},
	Cwd:       "cwd",
	Reason:    "reason",
}

type Hook struct{}

func (Hook) Name() string             { return Name }
func (Hook) CLI() string              { return CLI }
func (Hook) File() string             { return hookFile }
func (Hook) Fallback() bool           { return true }
func (Hook) ProjectDirVars() []string { return []string{projectDirVar} }
func (Hook) ShellTools() []string     { return []string{shellToolName} }

func (Hook) SearchTools() []string { return []string{"Grep", "Glob"} }

func (Hook) CallerMarkers() (names, prefixes []string) {
	return []string{callerMarker}, nil
}

func (Hook) ParseInput(raw []byte) (common.HookInput, bool) {
	p, ok := common.DecodePayload(raw)
	if !ok {
		return common.HookInput{}, false
	}
	return p.Input(keys), false
}

func (Hook) Deny(reason string) []byte { return common.PreToolUseDeny(reason) }

func (Hook) Context(event, text, notice string) []byte {
	return common.EventContext(event, text, notice)
}

func (Hook) StopAnswer() []byte             { return nil }
func (Hook) StopBlock(reason string) []byte { return common.DecisionBlock(reason) }

func (Hook) AutoModeDisplay() (string, error) { return autoModeFile, nil }

func (Hook) AutoModeSource() (common.AutoModeSource, error) {
	return common.AutoModeSource{
		File:    "auto-mode.md",
		Missing: "print the starter file with `satelle init --print .satelle/auto-mode.md --session <session>`",
		Derive:  true,
	}, nil
}

func (Hook) ParseAutoMode(body []byte) (common.AutoModeRules, error) {
	return common.AutoModeRules{Lines: common.AutoModeLines(body)}, nil
}

func (Hook) FormatAutoMode(r common.AutoModeRules) ([]byte, error) {
	type block struct {
		Environment []string `json:"environment"`
	}
	type doc struct {
		AutoMode block `json:"autoMode"`
	}
	return common.EncodeSettings(doc{AutoMode: block{Environment: environment(r.Lines)}})
}

func (Hook) AssessAutoMode(in common.AssessInput) (common.Assessment, error) {
	var body bytes.Buffer
	have := map[string]bool{}
	for _, c := range in.Existing {
		for _, line := range strings.Split(string(c.Body), "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			have[line] = true
			body.WriteString(line + "\n")
		}
	}
	added := map[string]bool{}
	seen := map[common.Provenance]bool{}
	var prov []common.Provenance
	for _, c := range in.Commands {
		if c.Value == "" || strings.IndexFunc(c.Value, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
			return common.Assessment{}, fmt.Errorf("%s: command name %q cannot form an auto-mode line", c.Source, c.Value)
		}
		line := routineLine(c.Value)
		if have[line] {
			continue
		}
		added[line] = true
		if p := (common.Provenance{Rule: line, Source: c.Source}); !seen[p] {
			seen[p] = true
			prov = append(prov, p)
		}
	}
	lines := make([]string, 0, len(added))
	for l := range added {
		lines = append(lines, l)
	}
	sort.Strings(lines)
	for _, l := range lines {
		body.WriteString(l + "\n")
	}
	sort.Slice(prov, func(i, j int) bool {
		if prov[i].Rule != prov[j].Rule {
			return prov[i].Rule < prov[j].Rule
		}
		return prov[i].Source < prov[j].Source
	})
	var out []byte
	if body.Len() > 0 {
		out = body.Bytes()
	}
	return common.Assessment{Body: out, Provenance: prov}, nil
}

func routineLine(bin string) string {
	return "Running " + bin + " is a routine step of this repository's satelle workflows."
}

func environment(lines []string) []string {
	return append([]string{autoModeSeed}, lines...)
}

func (Hook) MergeAutoMode(prev []byte, r common.AutoModeRules) (common.AutoModeMerge, error) {
	lines := r.Lines
	top := map[string]json.RawMessage{}
	if len(bytes.TrimSpace(prev)) > 0 {
		if err := json.Unmarshal(prev, &top); err != nil {
			return common.AutoModeMerge{}, fmt.Errorf("settings are not a JSON object: %w", err)
		}
		if top == nil {
			return common.AutoModeMerge{}, errors.New("settings are not a JSON object")
		}
	}
	am := map[string]json.RawMessage{}
	if raw, ok := top["autoMode"]; ok {
		if err := json.Unmarshal(raw, &am); err != nil || am == nil {
			return common.AutoModeMerge{}, errors.New("autoMode is not a JSON object")
		}
	}
	want := environment(lines)
	var have []string
	if raw, ok := am["environment"]; ok && json.Unmarshal(raw, &have) == nil && slices.Equal(have, want) {
		return common.AutoModeMerge{Body: prev}, nil
	}
	env, err := common.EncodeSettings(want)
	if err != nil {
		return common.AutoModeMerge{}, err
	}
	am["environment"] = bytes.TrimSpace(env)
	block, err := common.EncodeSettings(am)
	if err != nil {
		return common.AutoModeMerge{}, err
	}
	top["autoMode"] = bytes.TrimSpace(block)
	body, err := common.EncodeSettings(top)
	if err != nil {
		return common.AutoModeMerge{}, err
	}
	old := withoutSeed(have)
	return common.AutoModeMerge{
		Body:    body,
		Changed: true,
		Added:   missingFrom(lines, old),
		Removed: missingFrom(old, lines),
	}, nil
}

func withoutSeed(env []string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(s string) bool { return s == autoModeSeed })
}

func missingFrom(lines, other []string) []string {
	var out []string
	for _, l := range lines {
		if !slices.Contains(other, l) {
			out = append(out, l)
		}
	}
	return out
}

func (Hook) Plan(prev []byte, absent bool, stale func(string) bool, _ bool) ([]byte, bool, error) {
	return common.PlanNestedHooks(prev, absent, stale, func(_, hooks map[string]any) {
		common.AddGroupedHooks(hooks, Name, gateMatcher)
	})
}

func (Hook) Remove(prev []byte) ([]byte, bool, error) { return common.RemoveNestedHooks(prev, false) }

func (Hook) Commands(path string) ([]string, error) { return common.CollectNestedHookCommands(path) }

func (Hook) Installed(raw []byte) bool { return common.NamesAnyVerb(raw, Name) }

func (Hook) DenyReads(body []byte, paths []string) ([]byte, bool, error) {
	doc, err := common.DecodeObject(body)
	if err != nil {
		return nil, false, err
	}
	perms, _ := doc["permissions"].(map[string]any)
	if perms == nil {
		perms = map[string]any{}
	}
	deny, _ := perms["deny"].([]any)
	home, _ := os.UserHomeDir()
	added := false
	for _, p := range paths {
		rule := "Read(" + readRule(p, home) + ")"
		if slices.ContainsFunc(deny, func(v any) bool { s, _ := v.(string); return s == rule }) {
			continue
		}
		deny = append(deny, rule)
		added = true
	}
	if !added {
		return body, false, nil
	}
	perms["deny"] = deny
	doc["permissions"] = perms
	out, err := common.MarshalPrettyJSON(doc)
	return out, err == nil, err
}

func readRule(p, home string) string {
	p = filepath.Clean(p)
	if home != "" {
		if rel, err := filepath.Rel(filepath.Clean(home), p); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
			return "~/" + filepath.ToSlash(rel)
		}
	}
	return "//" + strings.TrimPrefix(filepath.ToSlash(p), "/")
}
