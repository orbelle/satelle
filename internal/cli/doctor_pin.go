package cli

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/bobmcallan/satelle/internal/gitfacts"
	"github.com/bobmcallan/satelle/internal/kernel"
	"github.com/bobmcallan/satelle/internal/reporeg"
)

const checkOriginPinName = "origin-pin"

const deliveryPinNote = checkOriginPinName + ": delivery items (a registered target) read the factory's rules committed on main and consult no origin pin"

func checkOriginPin(_ context.Context, in *doctorInput) ([]doctorIssue, []string) {
	k := &kernel.Kernel{OriginPinFile: kernel.OriginPinPath(in.r.Runtime)}
	top := filepath.Dir(filepath.Clean(in.r.DataDir))
	g := gitfacts.Repo{Dir: top, Env: in.r.gitEnv}
	var notes []string
	cands, chosen, err := k.OriginPins(g, top)
	declared := false
	for i, c := range cands {
		line := checkOriginPinName + ": "
		if c.Pin.Source == kernel.PinFromDeclaration {
			declared = true
		}
		if c.Problem != "" {
			notes = append(notes, line+show(c.Problem))
			continue
		}
		line += show(c.Pin.Origin) + " from " + show(c.Pin.Source)
		if i == chosen {
			line += " (governs)"
		}
		notes = append(notes, line)
	}
	if err == nil && !declared {
		shown := "<your origin URL>"
		if live, lerr := g.RemoteURL("origin"); lerr == nil {
			shown = reporeg.DisplayOrigin(live)
		}
		notes = append(notes, checkOriginPinName+": none declared: this factory's own gated moves read the .satelle committed on main; fix: add [repo] origin = \""+show(shown)+"\" to .satelle/satelle.toml and land it on main")
	}
	if err == nil && !declared && in.cfg != nil && in.cfg.Settings.Repo.Origin != "" {
		notes = append(notes, checkOriginPinName+": [repo] origin is set in this work tree but not on main; it governs once it lands on main")
	}
	notes = append(notes, deliveryPinNote)
	var issues []doctorIssue
	if err == nil {
		_, _, err = k.GoverningPin(g, top)
	}
	if err != nil {
		fix := "fix the checkout's git repository so its main branch can be read"
		var gbe *kernel.GoverningBaseError
		if errors.As(err, &gbe) {
			switch gbe.Reason {
			case kernel.GovernOriginChanged:
				fix = "point the checkout's origin at the governing origin (git remote set-url origin …), or a person overrides with satelle project pin-origin"
			case kernel.GovernBadDeclaration:
				fix = "fix [repo] origin in .satelle/satelle.toml on main"
			case kernel.GovernPinInTree:
				fix = "open satelle with its runtime outside the repository"
			}
		}
		issues = append(issues, doctorIssue{Check: checkOriginPinName, Problem: show(err.Error()), Fix: fix})
	}
	return issues, notes
}
