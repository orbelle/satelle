package pi

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/integration/common"
)

func flagValues(argv []string, flag string) []string {
	var out []string
	for i, a := range argv {
		if a == flag && i+1 < len(argv) {
			out = append(out, argv[i+1])
		}
	}
	return out
}

func TestArgvCodemode(t *testing.T) {
	argv := func(t *testing.T, tools []string, deny ...string) []string {
		t.Helper()
		a, err := Dispatch{}.Argv(common.Request{Binding: common.Binding{Command: "pi", Tools: tools}, Deny: deny})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	read := []string{"Read", "Grep", "Glob"}

	t.Run("a read-only grant with Codemode", func(t *testing.T) {
		a := argv(t, append(slices.Clone(read), "Codemode"))
		if got := flagValues(a, "--tools"); !slices.Equal(got, []string{"read,grep,find,ls,codemode"}) {
			t.Errorf("--tools %v", got)
		}
		if got := flagValues(a, "--extension"); !slices.Equal(got, []string{codemodeExtension}) {
			t.Errorf("--extension %v, want exactly one %s", got, codemodeExtension)
		}
		if !slices.Contains(a, "--no-extensions") {
			t.Errorf("cold flags dropped: %v", a)
		}
	})
	t.Run("no Codemode, no codemode", func(t *testing.T) {
		a := argv(t, read)
		if got := flagValues(a, "--tools"); !slices.Equal(got, []string{"read,grep,find,ls"}) {
			t.Errorf("--tools %v", got)
		}
		if slices.Contains(a, codemodeExtension) {
			t.Errorf("argv loads codemode: %v", a)
		}
	})
	t.Run("a plain deny of Codemode removes it", func(t *testing.T) {
		a := argv(t, append(slices.Clone(read), "Codemode"), "Codemode")
		if got := flagValues(a, "--tools"); !slices.Equal(got, []string{"read,grep,find,ls"}) {
			t.Errorf("--tools %v", got)
		}
		if slices.Contains(a, codemodeExtension) {
			t.Errorf("argv loads codemode: %v", a)
		}
	})
	t.Run("a shell performer with Codemode keeps the guard first", func(t *testing.T) {
		a := argv(t, []string{"Read", "Grep", "Glob", "Edit", "Write", "Bash", "Codemode"}, performerDenies...)
		if got := flagValues(a, "--tools"); !slices.Equal(got, []string{"read,grep,find,ls,edit,write,bash,codemode"}) {
			t.Errorf("--tools %v", got)
		}
		if got := flagValues(a, "--extension"); !slices.Equal(got, []string{guardPlaceholder, codemodeExtension}) {
			t.Errorf("--extension %v, want the guard then %s", got, codemodeExtension)
		}
	})
}

func TestProviderAuthMatchesAuthEnv(t *testing.T) {
	var names []string
	for _, v := range piProviderAuth {
		names = append(names, v)
	}
	slices.Sort(names)
	want := slices.Clone(Dispatch{}.Confinement().AuthEnv)
	slices.Sort(want)
	if !slices.Equal(names, want) {
		t.Fatalf("provider sign-in names %v, AuthEnv %v", names, want)
	}
}

func TestCodemodeRunScopesTheEnvironment(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	req := common.Request{Binding: common.Binding{Command: "pi", Model: "openai/gpt-x", Tools: []string{"Read", "Codemode"}}, DropEnv: []string{"KEEP_DROPPED"}}
	out, env, cleanup, err := codemodeRun(req)
	if err != nil {
		t.Fatal(err)
	}
	if len(env) != 1 || !strings.HasPrefix(env[0], "TMPDIR="+tmp+"/"+codemodeTempDir) {
		t.Fatalf("env %v, want a per-run TMPDIR under %s", env, tmp)
	}
	want := []string{"KEEP_DROPPED", "TMPDIR", "ANTHROPIC_API_KEY", "GEMINI_API_KEY", "OPENROUTER_API_KEY"}
	if !slices.Equal(out.DropEnv, want) {
		t.Fatalf("DropEnv %v, want %v", out.DropEnv, want)
	}
	if !slices.Equal(req.DropEnv, []string{"KEEP_DROPPED"}) {
		t.Fatalf("the caller's DropEnv changed: %v", req.DropEnv)
	}
	cleanup()
	if _, err := os.Stat(strings.TrimPrefix(env[0], "TMPDIR=")); !os.IsNotExist(err) {
		t.Fatalf("%s left behind: %v", env[0], err)
	}
	bare, env, cleanup, err := codemodeRun(common.Request{Binding: common.Binding{Command: "pi", Tools: []string{"Read"}}})
	cleanup()
	if err != nil || env != nil || bare.DropEnv != nil {
		t.Fatalf("a grant without Codemode: %v %v %v", env, bare.DropEnv, err)
	}
}
