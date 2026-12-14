package cli

import (
	"context"
	"path/filepath"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/hostapp/herdr"
)

const checkHerdrName = "herdr"

func checkHerdr(_ context.Context, _ *doctorInput) ([]doctorIssue, []string) {
	gc, err := config.LoadGlobal()
	if err != nil {
		return nil, []string{checkHerdrName + ": " + err.Error()}
	}
	dir, _ := herdr.Home(gc.Herdr.Home)
	kept, recorded, err := herdr.Changed(dir, config.GlobalDir())
	if !recorded && err == nil {
		return nil, nil
	}
	record := filepath.Join(config.GlobalDir(), herdr.RecordName)
	var out []doctorIssue
	for _, k := range kept {
		out = append(out, doctorIssue{Kind: kindHerdrFileChanged, Check: checkHerdrName,
			Problem: k.Path + ": " + k.Reason + ": its sha256 differs from the one satelle herdr install recorded in " + record,
			Fix:     herdrForceFix})
	}
	if err != nil {
		return out, []string{checkHerdrName + ": " + err.Error()}
	}
	return out, nil
}
