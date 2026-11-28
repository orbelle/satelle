package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/bobmcallan/satelle/internal/agent"
	"github.com/bobmcallan/satelle/internal/judgequota"
)

func TestDoctorNamesQuotaSkip(t *testing.T) {
	runtime := t.TempDir()
	now := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	refusal := "agy: run ended with ERROR: Individual quota reached. Resets in 1h"
	book := judgequota.Book{Path: judgequota.Path(runtime), Now: func() time.Time { return now }}
	e, ok := book.Refused("agy", refusal)
	until := e.Until
	if !ok {
		t.Fatal("not recorded")
	}
	book.Refused("lone", refusal)
	book.Refused("gone", refusal)
	cat := agent.Catalog{
		"agy":          {Name: "agy", Command: "agy", Fallback: "claude-judge"},
		"claude-judge": {Name: "claude-judge", Command: "claude"},
		"lone":         {Name: "lone", Command: "agy"},
	}
	notes := quotaNotes(runtime, cat, now.Add(time.Minute))
	if len(notes) != 1 {
		t.Fatalf("notes %q", notes)
	}
	for _, want := range []string{"agents: agy is skipped for quota until ", "claude-judge", until.Format(time.RFC3339)} {
		if !strings.Contains(notes[0], want) {
			t.Fatalf("note %q lacks %q", notes[0], want)
		}
	}
	if notes := quotaNotes(runtime, cat, until); len(notes) != 0 {
		t.Fatalf("expired entry noted: %q", notes)
	}
}

func TestDoctorNamesCapacitySkip(t *testing.T) {
	runtime := t.TempDir()
	now := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	book := judgequota.Book{Path: judgequota.Path(runtime), Now: func() time.Time { return now }}
	e, ok := book.Refused("agy", "agy: run ended with ERROR: 503 Service Unavailable: No capacity available for model x")
	if !ok || e.Cause != judgequota.CauseCapacity {
		t.Fatalf("not recorded as capacity: %+v %v", e, ok)
	}
	cat := agent.Catalog{
		"agy":          {Name: "agy", Command: "agy", Fallback: "claude-judge"},
		"claude-judge": {Name: "claude-judge", Command: "claude"},
	}
	notes := quotaNotes(runtime, cat, now.Add(time.Minute))
	if len(notes) != 1 {
		t.Fatalf("notes %q", notes)
	}
	for _, want := range []string{"agents: agy is skipped for capacity until " + e.Until.Format(time.RFC3339), "fallback claude-judge"} {
		if !strings.Contains(notes[0], want) {
			t.Fatalf("note %q lacks %q", notes[0], want)
		}
	}
	if notes := quotaNotes(runtime, cat, e.Until); len(notes) != 0 {
		t.Fatalf("expired entry noted: %q", notes)
	}
}
