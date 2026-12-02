package common

import (
	"bytes"
	"encoding/json"
	"slices"
)

type AutoModeSource struct {
	File    string
	Parts   bool
	Missing string
	Derive  bool
}

type AutoModeRules struct {
	Lines []string
	Allow []string
	Deny  []string
}

type Sourced struct {
	Value  string
	Source string
}

type SourcedBody struct {
	Rel  string
	Body []byte
}

type AssessInput struct {
	Commands []Sourced
	Paths    []Sourced
	Existing []SourcedBody
}

type Provenance struct {
	Rule   string
	Source string
}

type Assessment struct {
	Body       []byte
	Provenance []Provenance
}

func (r *AutoModeRules) Merge(o AutoModeRules) {
	r.Lines = AppendMissing(r.Lines, o.Lines)
	r.Allow = AppendMissing(r.Allow, o.Allow)
	r.Deny = AppendMissing(r.Deny, o.Deny)
}

func (r AutoModeRules) Count() int { return len(r.Lines) + len(r.Allow) + len(r.Deny) }

func (r AutoModeRules) Empty() bool { return r.Count() == 0 }

func AppendMissing(have, add []string) []string {
	for _, s := range add {
		if !slices.Contains(have, s) {
			have = append(have, s)
		}
	}
	return have
}

func EncodeSettings(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
