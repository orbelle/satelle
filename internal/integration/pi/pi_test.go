package pi

import (
	"os"
	"path/filepath"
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
	for _, k := range []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "XAI_API_KEY", "HF_TOKEN", "AWS_SECRET_ACCESS_KEY", "GOOGLE_APPLICATION_CREDENTIALS", "PLAIN_EXTRA"} {
		t.Setenv(k, "value-of-"+k)
	}
	has := func(env []string, name string) bool {
		return slices.ContainsFunc(env, func(kv string) bool { return strings.HasPrefix(kv, name+"=") })
	}
	req := common.Request{Binding: common.Binding{Command: "pi", Model: "openai/gpt-x", Tools: []string{"Read", "Codemode"}}, Env: []string{"PI_OFFLINE=1"}, DropEnv: []string{"PATH"}}
	env, cleanup, err := codemodeRun(req)
	if err != nil {
		t.Fatal(err)
	}
	var dir string
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "TMPDIR="); ok {
			if dir != "" {
				t.Fatalf("two TMPDIR entries: %v", env)
			}
			dir = v
		}
	}
	if filepath.Dir(dir) != tmp || !strings.HasPrefix(filepath.Base(dir), codemodeTempDir) {
		t.Fatalf("TMPDIR %q, want a per-run dir under %s", dir, tmp)
	}
	if !has(env, "OPENAI_API_KEY") || !has(env, "HOME") || !has(env, "PI_OFFLINE") {
		t.Errorf("the run lost what it needs: %v", env)
	}
	for _, name := range []string{"ANTHROPIC_API_KEY", "XAI_API_KEY", "HF_TOKEN", "AWS_SECRET_ACCESS_KEY", "GOOGLE_APPLICATION_CREDENTIALS", "PLAIN_EXTRA", "PATH"} {
		if has(env, name) {
			t.Errorf("a codemode run outside a target keeps %s", name)
		}
	}
	if !slices.Equal(req.DropEnv, []string{"PATH"}) {
		t.Fatalf("the caller's DropEnv changed: %v", req.DropEnv)
	}
	cleanup()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("%s left behind: %v", dir, err)
	}
	target := req
	target.Binding.Model = "subq/savant"
	target.Target = &common.Target{Environ: []string{"HOME=/h", "TMPDIR=/t", "ANTHROPIC_API_KEY=a", "OPENAI_API_KEY=o", "LANG=C"}}
	env, cleanup, err = codemodeRun(target)
	cleanup()
	if err != nil || has(env, "ANTHROPIC_API_KEY") || has(env, "OPENAI_API_KEY") || !has(env, "LANG") || slices.Contains(env, "TMPDIR=/t") {
		t.Fatalf("a target codemode run for a provider with no sign-in variable: %v %v", env, err)
	}
	bare := common.Request{Binding: common.Binding{Command: "pi", Tools: []string{"Read"}}}
	env, cleanup, err = codemodeRun(bare)
	cleanup()
	if err != nil || !slices.Equal(env, common.Environ(bare)) {
		t.Fatalf("a grant without Codemode changed its environment: %v", err)
	}
}
