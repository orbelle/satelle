package cli

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/bobmcallan/satelle/internal/gitfacts"
	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/kernel"
)

const checkOriginPinName = "origin-pin"

const pinRemedies = "register the checkout in a factory's .satelle/repos.toml (mapped in its repos.local.toml), bind the repository to a satelle.dev project, or a person runs satelle project pin-origin"

func checkOriginPin(_ context.Context, in *doctorInput) ([]doctorIssue, []string) {
	sources, gerr := pinSourcesFor(in.r)
	k := &kernel.Kernel{OriginPinFile: kernel.OriginPinPath(in.r.Runtime), PinSources: sources}
	top := filepath.Dir(filepath.Clean(in.r.DataDir))
	g := gitfacts.Repo{Dir: top, Env: in.r.gitEnv}
	var notes []string
	if gerr != nil {
		notes = append(notes, checkOriginPinName+": the machine's factory list could not be read: "+show(gerr.Error()))
	}
	cands, chosen, regErrs, err := k.OriginPins(g, top)
	for _, e := range regErrs {
		notes = append(notes, checkOriginPinName+": "+show(e.Error()))
	}
	for i, c := range cands {
		line := checkOriginPinName + ": "
		if c.Problem != "" {
			notes = append(notes, line+show(c.Problem))
			continue
		}
		line += show(c.Pin.Origin) + " from " + show(c.Pin.Source)
		if c.Factory != "" {
			line += " at " + show(c.Factory)
		}
		if i == chosen {
			line += " (governs)"
		}
		notes = append(notes, line)
	}
	var issues []doctorIssue
	var gbe *kernel.GoverningBaseError
	if err == nil {
		_, ok, perr := k.GoverningPin(g, top)
		switch {
		case perr != nil:
			err = perr
		case !ok:
			if len(cands) == 0 {
				notes = append(notes, checkOriginPinName+": none: no factory registry, satelle.dev binding or person's pin names this checkout's origin")
			}
			if gateRunsHere(in) {
				issues = append(issues, doctorIssue{Check: checkOriginPinName,
					Problem: "gated moves here are refused: no source names this repository's origin",
					Fix:     pinRemedies})
			}
		}
	}
	if err != nil {
		fix := pinRemedies
		if errors.As(err, &gbe) && gbe.Reason == kernel.GovernOriginChanged {
			fix = "point the checkout's origin at the pinned origin, or correct the pin's source"
		}
		issues = append(issues, doctorIssue{Check: checkOriginPinName, Problem: show(err.Error()), Fix: fix})
	}
	return issues, notes
}

func gateRunsHere(in *doctorInput) bool {
	items, err := readItems(in)
	if err != nil {
		return false
	}
	for _, ri := range items {
		for _, e := range ri.events {
			if e.Kind == item.KindGateRun {
				return true
			}
		}
	}
	return false
}
