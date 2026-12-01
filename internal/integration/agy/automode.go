package agy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"unicode"

	"github.com/bobmcallan/satelle/internal/integration/common"
	"github.com/bobmcallan/satelle/internal/reporeg"
)

const (
	settingsDisplay = "~/.gemini/antigravity-cli/settings.json"
	permissionsFile = "agy-permissions.json"
	hooksKey        = "hooks"
	permissionsKey  = "permissions"
	allowKey        = "allow"
	denyKey         = "deny"
	unsandboxed     = "unsandboxed"
)

func (Hook) AutoModeDisplay() (string, error) { return settingsDisplay, nil }

func (Hook) AutoModeSource() (common.AutoModeSource, error) {
	return common.AutoModeSource{
		File:    permissionsFile,
		Parts:   true,
		Missing: "satelle init does not write it; create it holding a JSON object with string arrays allow and deny",
	}, nil
}

func (Hook) ParseAutoMode(body []byte) (common.AutoModeRules, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	var top map[string]json.RawMessage
	if err := dec.Decode(&top); err != nil {
		return common.AutoModeRules{}, fmt.Errorf("does not decode as a JSON object: %w", err)
	}
	if top == nil {
		return common.AutoModeRules{}, errors.New("does not decode as a JSON object")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return common.AutoModeRules{}, errors.New("holds data after its JSON object")
	}
	if _, ok := top[hooksKey]; ok {
		return common.AutoModeRules{}, errors.New("holds a top-level hooks key; agy-permissions.json holds only allow and deny")
	}
	var unknown []string
	for k := range top {
		if k != allowKey && k != denyKey {
			unknown = append(unknown, fmt.Sprintf("%q", k))
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return common.AutoModeRules{}, fmt.Errorf("unknown key %s; agy-permissions.json holds only allow and deny", strings.Join(unknown, ", "))
	}
	var r common.AutoModeRules
	for _, list := range []struct {
		key string
		dst *[]string
	}{{allowKey, &r.Allow}, {denyKey, &r.Deny}} {
		raw, ok := top[list.key]
		if !ok {
			continue
		}
		rules, err := stringList(raw)
		if err != nil {
			return common.AutoModeRules{}, fmt.Errorf("%s %w", list.key, err)
		}
		for _, rule := range rules {
			if err := checkRule(rule); err != nil {
				return common.AutoModeRules{}, fmt.Errorf("%s rule %q %w", list.key, rule, err)
			}
		}
		*list.dst = common.AppendMissing(nil, rules)
	}
	return r, nil
}

func stringList(raw json.RawMessage) ([]string, error) {
	if string(bytes.TrimSpace(raw)) == "null" {
		return nil, errors.New("is null, not an array of strings")
	}
	var out []string
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, errors.New("is not an array of strings")
	}
	return out, nil
}

func checkRule(rule string) error {
	if rule != strings.TrimSpace(rule) {
		return errors.New("has leading or trailing whitespace")
	}
	if strings.IndexFunc(rule, unicode.IsControl) >= 0 {
		return errors.New("holds a control character")
	}
	action, _, ok := strings.Cut(rule, "(")
	if !ok || !strings.HasSuffix(rule, ")") {
		return errors.New("is not of the form <action>(<arguments>)")
	}
	if action == unsandboxed {
		return errors.New("is an unsandboxed(...) rule, which satelle never grants")
	}
	if !slices.Contains(actions, action) {
		return fmt.Errorf("names action %q, not one of %s", action, strings.Join(slices.DeleteFunc(slices.Clone(actions), func(a string) bool { return a == unsandboxed }), ", "))
	}
	return nil
}

func (Hook) FormatAutoMode(r common.AutoModeRules) ([]byte, error) {
	type block struct {
		Allow []string `json:"allow"`
		Deny  []string `json:"deny"`
	}
	type doc struct {
		Permissions block `json:"permissions"`
	}
	return common.EncodeSettings(doc{Permissions: block{Allow: nonNil(r.Allow), Deny: nonNil(r.Deny)}})
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func (Hook) MergeAutoMode(prev []byte, r common.AutoModeRules) (common.AutoModeMerge, error) {
	top := map[string]json.RawMessage{}
	if len(bytes.TrimSpace(prev)) > 0 {
		if err := json.Unmarshal(prev, &top); err != nil {
			return common.AutoModeMerge{}, fmt.Errorf("settings do not decode as a JSON object: %w", err)
		}
		if top == nil {
			return common.AutoModeMerge{}, errors.New("settings do not decode as a JSON object")
		}
	}
	if raw, ok := top[hooksKey]; ok && string(bytes.TrimSpace(raw)) != "null" {
		return common.AutoModeMerge{}, errors.New("settings set a top-level hooks key, which satelle's agy dispatch refuses; remove it")
	}
	perms := map[string]json.RawMessage{}
	if raw, ok := top[permissionsKey]; ok {
		if err := json.Unmarshal(raw, &perms); err != nil || perms == nil {
			return common.AutoModeMerge{}, errors.New("settings permissions is not a JSON object")
		}
	}
	var added []string
	for _, list := range []struct {
		key  string
		want []string
	}{{allowKey, r.Allow}, {denyKey, r.Deny}} {
		var have []string
		if raw, ok := perms[list.key]; ok {
			var err error
			if have, err = stringList(raw); err != nil {
				return common.AutoModeMerge{}, fmt.Errorf("settings permissions.%s %w", list.key, err)
			}
		}
		merged := common.AppendMissing(slices.Clone(have), list.want)
		if len(merged) == len(have) {
			continue
		}
		for _, rule := range merged[len(have):] {
			added = append(added, list.key+" "+rule)
		}
		enc, err := common.EncodeSettings(merged)
		if err != nil {
			return common.AutoModeMerge{}, err
		}
		perms[list.key] = bytes.TrimSpace(enc)
	}
	if len(added) == 0 {
		return common.AutoModeMerge{Body: prev}, nil
	}
	block, err := common.EncodeSettings(perms)
	if err != nil {
		return common.AutoModeMerge{}, err
	}
	top[permissionsKey] = bytes.TrimSpace(block)
	body, err := common.EncodeSettings(top)
	if err != nil {
		return common.AutoModeMerge{}, err
	}
	return common.AutoModeMerge{Body: body, Changed: true, Added: added}, nil
}

func (h Hook) AssessAutoMode(in common.AssessInput) (common.Assessment, error) {
	deny := map[string]bool{}
	allow := map[string]bool{}
	seen := map[common.Provenance]bool{}
	var prov []common.Provenance
	note := func(rule, source string) {
		if p := (common.Provenance{Rule: rule, Source: source}); !seen[p] {
			seen[p] = true
			prov = append(prov, p)
		}
	}
	for _, c := range in.Existing {
		r, err := h.ParseAutoMode(c.Body)
		if err != nil {
			return common.Assessment{}, fmt.Errorf("%s: %w", c.Rel, err)
		}
		for _, rule := range r.Deny {
			deny[rule] = true
			note(rule, c.Rel)
		}
	}
	propose := func(rule, source string) error {
		if err := checkRule(rule); err != nil {
			return fmt.Errorf("%s: proposed rule %q %w", source, rule, err)
		}
		if !deny[rule] {
			allow[rule] = true
			note(rule, source)
		}
		return nil
	}
	for _, c := range in.Commands {
		if err := propose("command("+c.Value+")", c.Source); err != nil {
			return common.Assessment{}, err
		}
	}
	for _, p := range in.Paths {
		if err := grantablePath(p.Value); err != nil {
			return common.Assessment{}, fmt.Errorf("%s: %w", p.Source, err)
		}
		for _, action := range []string{"read_file", "write_file"} {
			if err := propose(action+"("+p.Value+"/**)", p.Source); err != nil {
				return common.Assessment{}, err
			}
		}
	}
	body, err := common.EncodeSettings(struct {
		Allow []string `json:"allow"`
		Deny  []string `json:"deny"`
	}{sortedKeys(allow), sortedKeys(deny)})
	if err != nil {
		return common.Assessment{}, err
	}
	sort.Slice(prov, func(i, j int) bool {
		if prov[i].Rule != prov[j].Rule {
			return prov[i].Rule < prov[j].Rule
		}
		return prov[i].Source < prov[j].Source
	})
	return common.Assessment{Body: body, Provenance: prov}, nil
}

func sortedKeys(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func grantablePath(p string) error {
	if !filepath.IsAbs(p) || p == "/" || filepath.Clean(p) != p || !reporeg.ShellSafePath(p) {
		return fmt.Errorf("mapped path %s is not a valid checkout path: it must be a clean absolute path other than / holding only the characters A-Z a-z 0-9 . _ / + @ -", reporeg.PathLiteral(p))
	}
	return nil
}
