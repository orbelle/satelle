package item

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
)

type ActOutcome struct {
	Identity string
	Result   string
	Version  int
}

type RequestAct struct {
	Script string         `json:"script"`
	Params map[string]any `json:"params"`
}

func ActInput(body string) (map[string]json.RawMessage, []string) {
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(body), &fields) != nil {
		return nil, nil
	}
	raw, ok := fields["act"]
	if !ok {
		return nil, nil
	}
	var input map[string]json.RawMessage
	if json.Unmarshal(raw, &input) != nil || input == nil {
		return nil, []string{"act is not an object"}
	}
	var problems []string
	for _, k := range sortedFields(input) {
		if _, ok := actScalar(input[k]); !ok {
			problems = append(problems, fmt.Sprintf("act field %s is not a string, number or boolean", k))
		}
	}
	return input, problems
}

func UndeclaredActFields(input map[string]json.RawMessage, params []string) []string {
	var out []string
	for _, k := range sortedFields(input) {
		if !slices.Contains(params, k) {
			out = append(out, k)
		}
	}
	return out
}

func DeclaredActParams(input map[string]json.RawMessage, params []string) map[string]any {
	out := map[string]any{}
	for _, p := range params {
		raw, ok := input[p]
		if !ok {
			continue
		}
		if v, ok := actScalar(raw); ok {
			out[p] = v
		}
	}
	return out
}

func actScalar(raw json.RawMessage) (any, bool) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	if d.Decode(&v) != nil {
		return nil, false
	}
	switch v.(type) {
	case string, json.Number, bool:
		return v, true
	}
	return nil, false
}

func sortedFields(m map[string]json.RawMessage) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
