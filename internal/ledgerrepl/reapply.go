package ledgerrepl

import (
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/ledger"
	"github.com/bobmcallan/satelle/internal/shq"
)

type Reapplied struct {
	OK      bool
	Why     string
	Command string
}

var verbWord = regexp.MustCompile(`^[a-z]+$`)

func ReapplyArgs(kind, id string, e ledger.Event, blobPath string) ([]string, string) {
	switch e.Kind {
	case item.KindAttachmentAdd:
		return attachArgs(kind, id, e, blobPath)
	case item.KindUpdated:
		return setArgs(kind, id, e)
	}
	return nil, fmt.Sprintf("%q has no re-apply command", e.Kind)
}

func attachArgs(kind, id string, e ledger.Event, blobPath string) ([]string, string) {
	var a item.Attachment
	if err := e.Decode(&a); err != nil {
		return nil, err.Error()
	}
	if strings.TrimSpace(a.Name) == "" {
		return nil, fmt.Sprintf("its name %q is blank, and attach would name it after the file", a.Name)
	}
	if a.MediaType == "" {
		return nil, "it records no media type, and attach would record application/octet-stream"
	}
	return []string{kind, "attach", id, "--name=" + a.Name, "--file=" + blobPath, "--type=" + a.MediaType}, ""
}

func setArgs(kind, id string, e ledger.Event) ([]string, string) {
	var f item.Fields
	if err := e.Decode(&f); err != nil {
		return nil, err.Error()
	}
	rest := f
	rest.Title, rest.Body, rest.Category, rest.Parent = nil, nil, nil, nil
	rest.Criteria, rest.Tags, rest.Assignees, rest.Assignee = nil, nil, nil, nil
	if rest != (item.Fields{}) {
		return nil, "sets a field set does not write"
	}
	if f == (item.Fields{}) {
		return nil, "sets no field"
	}
	if f.Body != nil && *f.Body == "-" {
		return nil, "sets body to -, which set reads as stdin"
	}
	if f.Criteria != nil && len(*f.Criteria) == 0 {
		return nil, "clears criteria, which set cannot write"
	}
	if f.Tags != nil && !cleanList(*f.Tags) {
		return nil, "sets tags to entries set would trim, drop or merge"
	}
	assignees := f.Assignees
	if assignees != nil && !cleanList(*assignees) {
		return nil, "sets assignees to entries set would trim, drop or merge"
	}
	if assignees == nil && f.Assignee != nil {
		if strings.TrimSpace(*f.Assignee) != *f.Assignee {
			return nil, "sets assignee to entries set would trim, drop or merge"
		}
		one := []string{*f.Assignee}
		assignees = &one
	}
	argv := []string{kind, "set", id}
	for _, s := range []struct {
		flag string
		v    *string
	}{{"title", f.Title}, {"body", f.Body}, {"category", f.Category}, {"parent", f.Parent}} {
		if s.v != nil {
			argv = append(argv, "--"+s.flag+"="+*s.v)
		}
	}
	if f.Criteria != nil || f.Tags != nil || assignees != nil {
		argv = append(argv, "--replace")
	}
	for _, l := range []struct {
		flag string
		v    *[]string
	}{{"criteria", f.Criteria}, {"tag", f.Tags}, {"assignee", assignees}} {
		if l.v == nil {
			continue
		}
		if len(*l.v) == 0 {
			argv = append(argv, "--"+l.flag+"=")
		}
		for _, v := range *l.v {
			argv = append(argv, "--"+l.flag+"="+v)
		}
	}
	return argv, ""
}

func cleanList(l []string) bool {
	for i, v := range l {
		if v == "" || strings.TrimSpace(v) != v || slices.Contains(l[:i], v) {
			return false
		}
	}
	return true
}

func Command(argv []string) string {
	var b strings.Builder
	b.WriteString("satelle")
	for _, tok := range argv {
		b.WriteByte(' ')
		flag, value, ok := strings.Cut(tok, "=")
		if ok && strings.HasPrefix(flag, "--") {
			b.WriteString(flag + "=" + shq.Quote(value))
			continue
		}
		b.WriteString(tok)
	}
	return b.String()
}

func (r *Replicator) reapply(fetched []ledger.Event, fork int, id string, kept []ledger.Event) []Reapplied {
	out := make([]Reapplied, len(kept))
	it, err := item.Fold(fetched)
	why := ""
	switch {
	case err != nil:
		why = "the store's chain does not fold as an item"
	case !verbWord.MatchString(it.Kind):
		why = fmt.Sprintf("the item's kind %q names no satelle verb", it.Kind)
	case item.IDShape.FindString(id) != id:
		why = fmt.Sprintf("the item id %q is not an item id", id)
	}
	if why != "" {
		for i := range out {
			out[i].Why = why
		}
		return out
	}
	for i, e := range kept {
		out[i] = r.reapplyOne(fetched[fork:], it.Kind, id, e)
	}
	return out
}

func (r *Replicator) reapplyOne(tail []ledger.Event, kind, id string, e ledger.Event) Reapplied {
	ok, err := item.Reappliable(tail, e)
	if err != nil {
		return Reapplied{Why: err.Error()}
	}
	if !ok.OK {
		return Reapplied{Why: ok.Why}
	}
	blob := ""
	if e.Kind == item.KindAttachmentAdd {
		var a item.Attachment
		if err := e.Decode(&a); err != nil {
			return Reapplied{Why: err.Error()}
		}
		if _, err := r.Ledger.GetBlob(a.SHA256); err != nil {
			return Reapplied{Why: fmt.Sprintf("its body %s is not in this runtime's blobs", shaName(a.SHA256))}
		}
		blob = r.Ledger.BlobPath(a.SHA256)
	}
	argv, why := ReapplyArgs(kind, id, e, blob)
	if why != "" {
		return Reapplied{Why: why}
	}
	return Reapplied{OK: true, Command: Command(argv)}
}

func shaName(sha string) string {
	if b, err := hex.DecodeString(sha); err == nil && len(b) == 32 && hex.EncodeToString(b) == sha {
		return sha[:12]
	}
	return fmt.Sprintf("%q", sha)
}

func oneLine(s string) string {
	if !utf8.ValidString(s) || strings.ContainsFunc(s, func(r rune) bool {
		return unicode.IsControl(r) || r == '\u2028' || r == '\u2029'
	}) {
		return strconv.Quote(s)
	}
	return s
}
