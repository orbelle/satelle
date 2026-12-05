package cli

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/hook"
	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/kernel"
	"github.com/bobmcallan/satelle/internal/reporeg"
	"github.com/bobmcallan/satelle/internal/workflow"
)

type sessionSource struct {
	Session      string
	Dir          string
	Settings     kernel.Settings
	Harness      map[string]kernel.HarnessSettings
	Seats        func(session string) []seatView
	Inject       []string
	InjectBodies map[string]string
	InjectNote   string
	Invalid      error
	NoDoctor     bool
}

const contextEnvMax = 128

func contextEnvLines(names []string, lookup func(string) (string, bool), withheld []string) string {
	var b strings.Builder
	var seen []string
	folded := func(list []string, n string) bool {
		return slices.ContainsFunc(list, func(s string) bool { return strings.EqualFold(s, n) })
	}
	for _, n := range names {
		if folded(seen, n) {
			continue
		}
		seen = append(seen, n)
		v, ok := lookup(n)
		if !ok || v == "" {
			continue
		}
		if folded(withheld, n) || config.ContextEnvProblem(n) != nil || len(v) > contextEnvMax || !contextEnvValueOK(v) || config.URLCredential(v) {
			v = "(withheld)"
		}
		fmt.Fprintf(&b, "env %s: %s\n", n, v)
	}
	return b.String()
}

func contextEnvValueOK(v string) bool {
	if v == "" {
		return false
	}
	for _, c := range []byte(v) {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case strings.IndexByte("._:/@-", c) >= 0:
		default:
			return false
		}
	}
	return true
}

func (k *sessionSource) injectFiles() []string {
	if k.Inject != nil {
		return k.Inject
	}
	return k.Settings.Hook.Inject
}

func (k *sessionSource) injectBody(r repo, f string) (string, error) {
	if body, ok := k.InjectBodies[f]; ok {
		return strings.TrimRight(body, "\n"), nil
	}
	return contextFile(r, f)
}

const injectNotePrefix = "satelle: [hook] inject: "

func noInjectNote(cause string) string {
	return injectNotePrefix + "no files are given: " + cause
}

func mixedSeatsNote(targets []string) string {
	t := slices.Clone(targets)
	slices.Sort(t)
	t = slices.Compact(t)
	return fmt.Sprintf("%sthis session's seats target several repositories (%s), so the shared files are given", injectNotePrefix, reporeg.Literals(t))
}

func partInjectNote(dataDir, x string) string {
	return fmt.Sprintf("%srepository %s's part names its own files in %s/%s/%s/%s; they are given in place of the shared [hook] inject files",
		injectNotePrefix, reporeg.Literal(x), filepath.Base(dataDir), kernel.PartsDir, reporeg.Literal(x), kernel.SettingsFile)
}

func seatedInject(k *kernel.Kernel, r repo, session string) (files []string, bodies map[string]string, note string) {
	if session == "" {
		return nil, nil, ""
	}
	seats, err := k.Cache.Seats(session, "")
	if err != nil {
		return []string{}, nil, noInjectNote("this session's seats cannot be read: " + reporeg.Literal(err.Error()))
	}
	var items []item.Item
	for _, s := range seats {
		it, ok, err := k.CachedItem(s.Item)
		if err != nil {
			return []string{}, nil, noInjectNote("this session's seats cannot be read: " + reporeg.Literal(err.Error()))
		}
		if ok {
			items = append(items, it)
		}
	}
	return seatedInjectOf(items, k.InjectFor, r)
}

func seatedInjectOf(items []item.Item, injectFor func(item.Item) ([]kernel.InjectFile, error), r repo) (files []string, bodies map[string]string, note string) {
	var targets []string
	var owner string
	var part []kernel.InjectFile
	for _, it := range items {
		f, err := injectFor(it)
		if err != nil {
			return []string{}, nil, noInjectNote(reporeg.Literal(err.Error()))
		}
		if f != nil {
			part, owner = f, it.Target()
		}
		targets = append(targets, it.Target())
	}
	if part == nil {
		return nil, nil, ""
	}
	if slices.ContainsFunc(targets, func(t string) bool { return t != owner }) {
		return nil, nil, mixedSeatsNote(targets)
	}
	files = make([]string, len(part))
	bodies = make(map[string]string, len(part))
	for i, f := range part {
		files[i] = f.Path
		if rel, err := filepath.Rel(r.Tree, f.Path); err == nil && filepath.IsLocal(rel) {
			files[i] = rel
		}
		bodies[files[i]] = string(f.Body)
	}
	return files, bodies, partInjectNote(r.DataDir, owner)
}

func sessionStartText(v targetView, src *sessionSource, harness string, inject bool) (text, notice string, idx *indexedContext) {
	text, notice, idx = renderSession(v.control, src, harness, inject)
	if v.mapped() {
		text = targetLine(v) + text
	}
	return text, notice, idx
}

type indexedContext struct {
	InlineBytes int
	Limit       int
	Entries     []indexEntry
}

type indexEntry struct {
	Path        string
	Description string
}

func injectIndex(r repo, k *sessionSource, files []string) []indexEntry {
	entries := make([]indexEntry, 0, len(files))
	for _, f := range files {
		e := indexEntry{Path: f}
		if body, err := k.injectBody(r, f); err != nil {
			e.Description = fmt.Sprintf("unreadable: %v", err)
		} else {
			e.Description = docDescription(f, body)
		}
		entries = append(entries, e)
	}
	return entries
}

func framingLines(r repo, k *sessionSource) string {
	var b strings.Builder
	for _, f := range k.injectFiles() {
		body, err := k.injectBody(r, f)
		if err != nil {
			continue
		}
		sk, err := workflow.ParseSkill(f, body)
		if err != nil || !sk.IsFraming() {
			continue
		}
		if d := strings.TrimSpace(sk.Meta[workflow.KeyDescription]); d != "" {
			b.WriteString(d)
			b.WriteString("\n")
		}
	}
	return b.String()
}

func docDescription(path, text string) string {
	sk, _ := workflow.ParseSkill(path, text)
	if d := strings.TrimSpace(sk.Meta[workflow.KeyDescription]); d != "" {
		return d
	}
	for _, line := range strings.Split(sk.Body, "\n") {
		if t := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "#")); t != "" {
			return t
		}
	}
	return ""
}

func emittedBytes(harness, text, notice string) int {
	return len(hook.Context(harness, hook.EventSessionStart, text, notice)) + 1
}

func overLimit(harness, text, notice string, limit, files int) bool {
	return limit > 0 && files > 0 && emittedBytes(harness, text, notice) > limit
}

func indexForm(preface string, entries []indexEntry, tree, harness string) string {
	var b strings.Builder
	b.WriteString(preface)
	fmt.Fprintf(&b, "\nRead each of these files in full before acting (paths are relative to %s); inlined they are over %s's configured session-start limit, so only their descriptions are printed here:\n", tree, harness)
	for _, e := range entries {
		if e.Description == "" {
			fmt.Fprintf(&b, "  %s\n", e.Path)
			continue
		}
		fmt.Fprintf(&b, "  %s — %s\n", e.Path, e.Description)
	}
	return b.String()
}
