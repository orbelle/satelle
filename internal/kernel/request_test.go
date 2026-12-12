package kernel

import (
	"path/filepath"
	"testing"
)

func TestUnplainRequestFieldsOnlyForOptionClasses(t *testing.T) {
	root := filepath.Join(t.TempDir(), ".satelle")
	if err := Init(root); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, RequestsDir, "decision.toml"), "title = \"Decision\"\nanswer = \"option\"\n")
	write(t, filepath.Join(root, RequestsDir, "approval.toml"), "title = \"Approval\"\n")
	k, err := Open(Options{Root: root, Runtime: outsideRuntime(t, root)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { k.Close() })
	body := `{"question":"Ship sto_8c5a7bd0?","options":[{"id":"a","label":"edit internal/kernel/request.go"}]}`
	if got := k.UnplainRequestFields("decision", body); len(got) != 2 {
		t.Errorf("an option class gave %+v, want question and option a label", got)
	}
	for _, class := range []string{"approval", "undeclared"} {
		if got := k.UnplainRequestFields(class, body); got != nil {
			t.Errorf("class %s gave %+v, want nil", class, got)
		}
	}
}
