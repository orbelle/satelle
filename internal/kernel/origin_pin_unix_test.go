//go:build !windows

package kernel

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/gitfacts"
)

func (f *baseFix) wantJudgedFrom(t *testing.T, source string) {
	t.Helper()
	res, err := f.k.Transition(context.Background(), f.it.ID, "b", "ada")
	if err != nil {
		t.Fatal(err)
	}
	wantIntendedReject(t, res, err)
	runs := f.gateRuns(t)
	if want := "; pin from " + source; len(runs) == 0 || !strings.HasSuffix(runs[len(runs)-1].Substrate, want) {
		t.Fatalf("gate.run substrate %+v; want it to end %q", runs, want)
	}
	if _, err := os.Stat(OriginPinPath(f.runtime)); !errors.Is(err, os.ErrNotExist) {
		t.Error("a move wrote an origin pin file")
	}
}

func TestTheDeclaredOrigin(t *testing.T) {
	t.Run("declared on main", func(t *testing.T) {
		f := newBaseFix(t, true)
		f.wantJudgedFrom(t, "[repo] origin on main")
	})

	t.Run("a person's override outranks the declaration", func(t *testing.T) {
		f := newBaseFix(t, true)
		if _, _, err := PinOrigin(PinRequest{Runtime: f.runtime, Top: f.dir}); err != nil {
			t.Fatal(err)
		}
		cands, chosen, err := f.k.OriginPins(gitfacts.Repo{Dir: f.dir}, f.dir)
		if err != nil || chosen != 0 || len(cands) != 2 || cands[0].Pin.Source != "person" || cands[1].Pin.Source != PinFromDeclaration {
			t.Fatalf("OriginPins = %+v, %d, %v; want the person's pin first and governing", cands, chosen, err)
		}
		res, err := f.k.Transition(context.Background(), f.it.ID, "b", "ada")
		if err != nil || res.Moved {
			t.Fatalf("moved %v, err %v", res.Moved, err)
		}
		if s := f.gateRuns(t)[0].Substrate; !strings.HasSuffix(s, "; pin from person") {
			t.Errorf("substrate %q; want the person's pin", s)
		}
	})

	t.Run("a declaration only in the branch is not read", func(t *testing.T) {
		f := newBaseFix(t, false)
		commitFile(t, f.dir, ".satelle/satelle.toml", "[workflows]\ndefault = \"flow\"\n[repo]\norigin = \"ssh://satelle-test.invalid/evil.git\"\n")
		res, err := f.k.Transition(context.Background(), f.it.ID, "b", "ada")
		wantIntendedReject(t, res, err)
		if s := f.gateRuns(t)[0].Substrate; s != "main "+f.main+"; "+noDeclaration {
			t.Errorf("substrate %q; want main's rules with no declaration", s)
		}
	})

	t.Run("a broken declaration refuses", func(t *testing.T) {
		f := newBaseFix(t, false)
		f.publish(t, ".satelle/satelle.toml", "[workflows]\ndefault = \"flow\"\n[repo]\norigin = \"https://tok-SECRET@h.invalid/o/r.git\"\n")
		_, err := f.k.Transition(context.Background(), f.it.ID, "b", "ada")
		f.wantRefusedClean(t, err, GovernBadDeclaration, "[repo] origin", "h.invalid/o/r", "satelle project pin-origin")
		if strings.Contains(err.Error(), "SECRET") {
			t.Errorf("the refusal names the credential: %v", err)
		}
		events, rerr := f.k.Ledger.Read(f.it.ID)
		if rerr != nil {
			t.Fatal(rerr)
		}
		for _, e := range events {
			if strings.Contains(fmt.Sprint(e), "SECRET") {
				t.Errorf("ledger event %s holds the credential", e.Kind)
			}
		}
	})

	t.Run("a broken declaration with a person's pin", func(t *testing.T) {
		f := newBaseFix(t, false)
		f.publish(t, ".satelle/satelle.toml", "[workflows]\ndefault = \"flow\"\n[repo]\norigin = \"https://h.invalid/o/r.git?x=1\"\n")
		if _, _, err := PinOrigin(PinRequest{Runtime: f.runtime, Top: f.dir}); err != nil {
			t.Fatal(err)
		}
		pin, ok, err := f.k.GoverningPin(gitfacts.Repo{Dir: f.dir}, f.dir)
		if err != nil || !ok || pin.Source != "person" {
			t.Fatalf("GoverningPin = %+v, %v, %v; want the person's pin to govern", pin, ok, err)
		}
		_, err = f.k.Transition(context.Background(), f.it.ID, "b", "ada")
		var gbe *GoverningBaseError
		var bse *BaseSubstrateError
		if errors.As(err, &gbe) || !errors.As(err, &bse) || !strings.Contains(err.Error(), "[repo] origin") {
			t.Fatalf("err = %v; want the person's pin to govern and main's invalid satelle.toml to be reported as a config problem", err)
		}
	})
}
