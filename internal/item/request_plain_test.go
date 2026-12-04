package item

import (
	"reflect"
	"strings"
	"testing"
)

func TestUnplainFieldsNamesEachTechnicalField(t *testing.T) {
	body := strings.ReplaceAll(`{"question":"Should ~Export~ include archived items?","summary":"It reads internal/kernel/request.go today.","details":"see sto_8c5a7bd0 and ~x~ in internal/x/y.go","options":[{"id":"a","label":"Ship sto_8c5a7bd0 first","cost":"a week"},{"id":"b","label":"Wait","cost":"blocks req_0123abcd"},"c"]}`, "~", "`")
	got := UnplainFields(body)
	want := []UnplainField{
		{Field: "question", Finds: []string{"a backtick"}},
		{Field: "summary", Finds: []string{"a path (internal/kernel/request.go)"}},
		{Field: "option a label", Finds: []string{"an id (sto_8c5a7bd0)"}},
		{Field: "option b cost", Finds: []string{"an id (req_0123abcd)"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("UnplainFields =\n%+v\nwant\n%+v", got, want)
	}
}

func TestUnplainFieldsReadsNoDetails(t *testing.T) {
	body := strings.ReplaceAll(`{"question":"Should archived items ship in the export?","summary":"Customers asked for it.","details":"~Export~ in internal/kernel/request.go, sto_8c5a7bd0","link":"https://x.example/a/b","options":[{"id":"yes","label":"Ship them","cost":"the file grows by a third"}],"recommended":"yes"}`, "~", "`")
	if got := UnplainFields(body); len(got) != 0 {
		t.Errorf("a body with technical text only in details gave %+v", got)
	}
}

func TestUnplainFieldsPathRule(t *testing.T) {
	for _, c := range []struct {
		text string
		path bool
	}{
		{"edit .satelle/requests now", true},
		{"see https://x.example/y", true},
		{"read /etc/hosts", true},
		{"see docs/", true},
		{"read cmd/main.go", true},
		{"and/or", false},
		{"open 24/7", false},
		{"costs $5/mo", false},
		{"as in run_81", false},
	} {
		got := UnplainFields(`{"question":"` + c.text + `","options":["a"]}`)
		if c.path != (len(got) == 1) {
			t.Errorf("%q: path %v, got %+v", c.text, c.path, got)
		}
	}
}

func TestUnplainFieldsSkipsOddBodies(t *testing.T) {
	for _, body := range []string{"not json", `["a/b/c"]`, `{"question":7,"options":["sto_8c5a7bd0"]}`} {
		if got := UnplainFields(body); got != nil {
			t.Errorf("body %q gave %+v, want nil", body, got)
		}
	}
	got := UnplainFields(`{"question":"q","summary":"s","options":["x/y/z"]}`)
	if got != nil {
		t.Errorf("a string-only option gave %+v", got)
	}
}
