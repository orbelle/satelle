package agy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
	"unicode"

	"github.com/bobmcallan/satelle/internal/integration/common"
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
