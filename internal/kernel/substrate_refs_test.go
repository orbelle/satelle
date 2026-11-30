package kernel

import "testing"

func TestFreshInitHasNoUnreferencedSubstrate(t *testing.T) {
	root := skillWarningsRoot(t)
	cfg, err := LoadConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	sizes, err := cfg.SubstrateSizes()
	if err != nil {
		t.Fatal(err)
	}
	if len(sizes) == 0 {
		t.Fatal("a fresh init lists no substrate")
	}
	if got := cfg.UnreferencedSubstrate(sizes); got == nil || len(got) != 0 {
		t.Fatalf("a fresh init lists unreferenced %+v", got)
	}
}
