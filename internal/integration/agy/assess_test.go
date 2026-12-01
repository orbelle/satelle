package agy

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/integration/common"
)

func TestAgyAssessAutoMode(t *testing.T) {
	in := common.AssessInput{
		Commands: []common.Sourced{
			{Value: "jq", Source: "a.md:3"},
			{Value: "curl", Source: "a.md:4"},
			{Value: "gh", Source: "run.sh:2"},
			{Value: "jq", Source: "b.md:9"},
			{Value: "jq", Source: "a.md:3"},
		},
		Paths: []common.Sourced{{Value: "/src/web/", Source: ".satelle/repos.local.toml [repos.web]"}},
		Existing: []common.SourcedBody{
			{Rel: ".satelle/agy-permissions.json", Body: []byte(`{"allow":["command(old)"],"deny":["command(curl)","read_url(*)"]}`)},
			{Rel: ".satelle/repos/web/agy-permissions.json", Body: []byte(`{"deny":["read_url(*)"]}`)},
		},
	}
	a, err := Hook{}.AssessAutoMode(in)
	if err != nil {
		t.Fatal(err)
	}
	var top map[string][]string
	if err := json.Unmarshal(a.Body, &top); err != nil {
		t.Fatalf("body is not JSON: %v\n%s", err, a.Body)
	}
	if len(top) != 2 {
		t.Fatalf("keys = %v, want exactly allow and deny", top)
	}
	wantAllow := []string{"command(gh)", "command(jq)", "read_file(/src/web/**)", "write_file(/src/web/**)"}
	if !slices.Equal(top["allow"], wantAllow) {
		t.Errorf("allow = %q, want %q", top["allow"], wantAllow)
	}
	if want := []string{"command(curl)", "read_url(*)"}; !slices.Equal(top["deny"], want) {
		t.Errorf("deny = %q, want %q", top["deny"], want)
	}
	if bytes.Contains(a.Body, []byte("unsandboxed(")) || bytes.Contains(a.Body, []byte("hooks")) {
		t.Errorf("body:\n%s", a.Body)
	}
	wantProv := []common.Provenance{
		{Rule: "command(curl)", Source: ".satelle/agy-permissions.json"},
		{Rule: "command(gh)", Source: "run.sh:2"},
		{Rule: "command(jq)", Source: "a.md:3"},
		{Rule: "command(jq)", Source: "b.md:9"},
		{Rule: "read_file(/src/web/**)", Source: ".satelle/repos.local.toml [repos.web]"},
		{Rule: "read_url(*)", Source: ".satelle/agy-permissions.json"},
		{Rule: "read_url(*)", Source: ".satelle/repos/web/agy-permissions.json"},
		{Rule: "write_file(/src/web/**)", Source: ".satelle/repos.local.toml [repos.web]"},
	}
	if !reflect.DeepEqual(a.Provenance, wantProv) {
		t.Errorf("provenance = %+v\nwant %+v", a.Provenance, wantProv)
	}
	again, err := Hook{}.AssessAutoMode(in)
	if err != nil || !bytes.Equal(again.Body, a.Body) || !reflect.DeepEqual(again.Provenance, a.Provenance) {
		t.Errorf("second assessment differs: %v\n%s", err, again.Body)
	}
	if _, err := (Hook{}).ParseAutoMode(a.Body); err != nil {
		t.Errorf("ParseAutoMode refuses the proposal: %v", err)
	}

	empty, err := Hook{}.AssessAutoMode(common.AssessInput{})
	if err != nil || !bytes.Contains(empty.Body, []byte(`"allow": []`)) || !bytes.Contains(empty.Body, []byte(`"deny": []`)) {
		t.Errorf("empty assessment = %v\n%s", err, empty.Body)
	}

	for body, want := range map[string]string{
		`{"deny":["unsandboxed(x)"]}`: "unsandboxed",
		`{"hooks":{}}`:                "hooks",
	} {
		_, err := Hook{}.AssessAutoMode(common.AssessInput{Existing: []common.SourcedBody{{Rel: ".satelle/repos/web/agy-permissions.json", Body: []byte(body)}}})
		if err == nil || !strings.Contains(err.Error(), ".satelle/repos/web/agy-permissions.json") || !strings.Contains(err.Error(), want) {
			t.Errorf("existing %s: err = %v", body, err)
		}
	}
	if _, err := (Hook{}).AssessAutoMode(common.AssessInput{Commands: []common.Sourced{{Value: "a\tb", Source: "x.sh:1"}}}); err == nil || !strings.Contains(err.Error(), "x.sh:1") {
		t.Errorf("invalid proposed rule: err = %v", err)
	}
}
