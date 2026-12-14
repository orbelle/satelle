package workflow

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/mdfence"
)

const (
	TypeCheck     = "check"
	TypePrinciple = "principle"
)

const (
	KeyName        = "name"
	KeyType        = "type"
	KeyDescription = "description"
	KeyAfter       = "after"
	KeyFraming     = "framing"
	KeyCommands    = "commands"
)

var FrontmatterKeys = []string{KeyName, KeyType, KeyDescription, KeyAfter, KeyFraming, KeyCommands}

const (
	readmeFile  = "README.md"
	testdataDir = "testdata"
	SkillFile   = "SKILL.md"
)

type Skill struct {
	Name   string
	Path   string
	Dir    string
	Meta   map[string]string
	Lines  map[string]int
	Body   string
	Script string
}

func (s Skill) IsDir() bool { return s.Dir != "" }

func (s Skill) IsCheck() bool { return s.Meta[KeyType] == TypeCheck }

func (s Skill) IsFraming() bool {
	return s.Meta[KeyType] == TypePrinciple && s.Meta[KeyFraming] == "true"
}

func (s Skill) AfterAlways() bool { return s.IsCheck() && s.Meta[KeyAfter] == afterAlways }

const afterAlways = "always"

func ParseSkill(name, text string) (Skill, error) {
	s := Skill{Name: name, Meta: map[string]string{}, Lines: map[string]int{}, Body: text}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	start := frontmatterEnd(lines)
	if start < 0 {
		return s, fmt.Errorf("skill %s: unterminated frontmatter", name)
	}
	if start > 0 {
		for i, line := range lines[1 : start-1] {
			k, v, ok := strings.Cut(line, ":")
			if ok && !strings.HasPrefix(strings.TrimSpace(k), "#") {
				s.Meta[strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(v), `"'`)
				s.Lines[strings.TrimSpace(k)] = i + 2
			}
		}
		s.Body = strings.TrimLeft(strings.Join(lines[start:], "\n"), "\n")
	}
	s.Script = firstShellBlock(s.Body)
	if s.IsCheck() && strings.TrimSpace(s.Script) == "" {
		return s, fmt.Errorf("skill %s: a check needs a ```sh or ```check block", name)
	}
	return s, nil
}

func frontmatterEnd(lines []string) int {
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return 0
	}
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "---" {
			return i + 1
		}
	}
	return -1
}

func scriptBlock(lines []string) (int, []string, bool) {
	start := -1
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if start < 0 {
			if _, opens := scriptFence(trimmed); opens {
				start = i + 1
			}
			continue
		}
		if strings.HasPrefix(trimmed, "```") {
			return start, lines[start:i], true
		}
	}
	return 0, nil, false
}

func CheckScriptSpan(text string) (int, int, bool) {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	off := frontmatterEnd(lines)
	if off < 0 {
		return 0, 0, false
	}
	start, block, ok := scriptBlock(lines[off:])
	if !ok || len(block) == 0 {
		return 0, 0, false
	}
	return off + start + 1, off + start + len(block), true
}

func firstShellBlock(body string) string {
	lines := strings.Split(body, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimSuffix(l, "\r")
	}
	_, block, ok := scriptBlock(lines)
	if !ok {
		return ""
	}
	return strings.Join(block, "\n") + "\n"
}

type ShellArg struct {
	Text    string
	Command string
}

type ShellArgLine struct {
	Line int
	Args []ShellArg
}

func CheckScriptArgs(text string) []ShellArgLine {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	off := frontmatterEnd(lines)
	if off < 0 {
		return nil
	}
	start, block, ok := scriptBlock(lines[off:])
	if !ok {
		return nil
	}
	var out []ShellArgLine
	var sc heredocScanner
	for i, line := range block {
		if toks, body, ok := sc.tokens(line); ok {
			out = append(out, ShellArgLine{Line: off + start + i + 1, Args: argCommands(toks, body)})
		}
	}
	return out
}

func argCommands(toks []shellToken, body bool) []ShellArg {
	var out []ShellArg
	if body {
		for _, t := range toks {
			out = append(out, ShellArg{Text: t.Text})
		}
		return out
	}
	type scope struct {
		parens   int
		backtick bool
	}
	names, atCmd := commandHeads(toks)
	cur := map[scope]string{}
	for i, t := range toks {
		if t.Pattern {
			continue
		}
		key := scope{t.parens, t.backtick}
		switch {
		case names[i] != "":
			cur[key] = names[i]
			out = append(out, ShellArg{Text: t.Text})
		case atCmd[i]:
			cur[key] = ""
			out = append(out, ShellArg{Text: t.Text})
		case t.Redir:
			out = append(out, ShellArg{Text: t.Text})
		default:
			out = append(out, ShellArg{Text: t.Text, Command: cur[key]})
		}
	}
	return out
}

func scriptFence(trimmed string) (string, bool) {
	switch trimmed {
	case "```sh":
		return "sh", true
	case "```check":
		return "check", true
	}
	return "", false
}

func (s Skill) Problems() []error {
	var errs []error
	if v, ok := s.Meta[KeyAfter]; ok {
		switch {
		case v != afterAlways:
			errs = append(errs, fmt.Errorf("skill %s: frontmatter after is %q; the only value is %s", s.Name, v, afterAlways))
		case !s.IsCheck():
			errs = append(errs, fmt.Errorf("skill %s: frontmatter after: %s is for a check, but its type is %q", s.Name, afterAlways, s.Meta[KeyType]))
		}
	}
	if !s.IsCheck() {
		for _, line := range strings.Split(s.Body, "\n") {
			if fence, ok := scriptFence(strings.TrimSpace(line)); ok && fence == "check" {
				errs = append(errs, fmt.Errorf("skill %s: holds a ```check block but its frontmatter type is %q, not check; v1 runs a script only for type: check (set type: check, or make the block ```sh if it is an example)",
					s.Name, s.Meta[KeyType]))
				break
			}
		}
	}
	if s.IsDir() {
		errs = append(errs, s.dirPathProblems()...)
	}
	return errs
}

func (s Skill) dirPathProblems() []error {
	var errs []error
	seenMissing := map[string]bool{}
	seenForeign := map[string]bool{}
	addMissing := func(clean, ref string) {
		if seenMissing[clean] {
			return
		}
		seenMissing[clean] = true
		errs = append(errs, fmt.Errorf("skill %s: missing path %s (does not exist under skills/%s/)", s.Name, ref, s.Name))
	}
	addForeign := func(ref string) {
		if seenForeign[ref] {
			return
		}
		seenForeign[ref] = true
		errs = append(errs, fmt.Errorf("skill %s: path %s is not its own (a skill directory may only reference its own scripts/ and assets/)", s.Name, ref))
	}
	checkCandidate := func(raw string, inShell bool) {
		if raw == "" {
			return
		}
		norm := strings.TrimPrefix(raw, "$SATELLE_SKILL_DIR/")
		norm = strings.TrimPrefix(norm, "${SATELLE_SKILL_DIR}/")
		norm = strings.TrimPrefix(norm, "./")
		if rest, ok := strings.CutPrefix(norm, ".satelle/scripts/"); ok {
			if rest != "" && !hasPlaceholder(rest) {
				addForeign(raw)
			}
			return
		}
		if rest, ok := strings.CutPrefix(norm, "../"); ok {
			if rest != "" && !hasPlaceholder(rest) {
				addForeign(raw)
			}
			return
		}
		if rest, ok := cutSkillsPrefix(norm); ok {
			other, sub, hasSlash := strings.Cut(rest, "/")
			if !hasSlash || other == "" || sub == "" || hasPlaceholder(other) || hasPlaceholder(sub) {
				return
			}
			subClean := path.Clean(sub)
			if subClean == ".." || strings.HasPrefix(subClean, "../") {
				addForeign(raw)
				return
			}
			if other != s.Name {
				if inShell || subClean != SkillFile {
					addForeign(raw)
				}
			}
			return
		}
		var prefix, tail string
		switch {
		case strings.HasPrefix(norm, "scripts/"):
			prefix, tail = "scripts/", strings.TrimPrefix(norm, "scripts/")
		case strings.HasPrefix(norm, "assets/"):
			prefix, tail = "assets/", strings.TrimPrefix(norm, "assets/")
		default:
			return
		}
		if tail == "" || hasPlaceholder(tail) {
			return
		}
		clean := path.Clean(prefix + tail)
		if !strings.HasPrefix(clean, "scripts/") && !strings.HasPrefix(clean, "assets/") {
			addForeign(raw)
			return
		}
		if _, err := os.Stat(filepath.Join(s.Dir, filepath.FromSlash(clean))); err != nil {
			addMissing(clean, clean)
		}
	}
	checkToken := func(tok string, inShell bool) {
		checkCandidate(tok, inShell)
		if _, rhs, ok := strings.Cut(tok, "="); ok && rhs != "" {
			checkCandidate(rhs, inShell)
		}
	}

	var fenceCh byte
	fenceCount := 0
	inShell := false
	for _, line := range strings.Split(s.Body, "\n") {
		trimmed := strings.TrimSpace(line)
		if fenceCount > 0 {
			if mdfence.Close(trimmed, fenceCh, fenceCount) {
				fenceCh, fenceCount, inShell = 0, 0, false
				continue
			}
			if inShell {
				for _, tok := range shellTokens(line, true) {
					checkToken(tok, true)
				}
			}
			continue
		}
		if ch, n, lang, ok := mdfence.Open(trimmed); ok {
			fenceCh, fenceCount = ch, n
			inShell = shellFence(lang)
			continue
		}
		for _, span := range backtickSpans(line) {
			for _, tok := range shellTokens(span, false) {
				checkToken(tok, false)
			}
		}
	}
	return errs
}

func cutSkillsPrefix(s string) (string, bool) {
	if rest, ok := strings.CutPrefix(s, ".satelle/skills/"); ok {
		return rest, true
	}
	return strings.CutPrefix(s, "skills/")
}

func hasPlaceholder(s string) bool {
	return strings.ContainsAny(s, "<>$*?[{")
}

func backtickSpans(s string) []string {
	var out []string
	for i := 0; i < len(s); i++ {
		if s[i] != '`' {
			continue
		}
		n := 1
		for i+n < len(s) && s[i+n] == '`' {
			n++
		}
		fence := strings.Repeat("`", n)
		end := strings.Index(s[i+n:], fence)
		if end < 0 {
			break
		}
		out = append(out, s[i+n:i+n+end])
		i += n + end + n - 1
	}
	return out
}

func shellTokens(s string, stripComments bool) []string {
	return tokenTexts(shellTokenize(s, stripComments, &shellState{}), true)
}

type shellToken struct {
	Text       string
	Pattern    bool
	Cmd        bool
	Redir      bool
	Quoted     bool
	QuotedHead bool
	parens     int
	backtick   bool
}

type casePhase int

const (
	caseHead casePhase = iota
	casePattern
	caseBody
)

type caseFrame struct {
	parens   int
	phase    casePhase
	patStart int
	head     int
}

type shellState struct {
	parens   int
	backtick bool
	cases    []caseFrame
}

var shellCommandWords = map[string]bool{"do": true, "then": true, "else": true, "elif": true, "if": true, "while": true, "until": true, "{": true, "!": true}

func tokenTexts(toks []shellToken, all bool) []string {
	var out []string
	for _, t := range toks {
		if all || !t.Pattern {
			out = append(out, t.Text)
		}
	}
	return out
}

func shellTokenize(s string, stripComments bool, st *shellState) []shellToken {
	var out []shellToken
	var cur strings.Builder
	curQuoted := false
	quotedHead := false
	redir := false
	cmdPos := true
	stack := make([]byte, st.parens)
	for i := range stack {
		stack[i] = '('
	}
	for i := range st.cases {
		if st.cases[i].phase == casePattern {
			st.cases[i].patStart = 0
		}
	}
	depth := func() int {
		n := 0
		for _, b := range stack {
			if b == '(' {
				n++
			}
		}
		return n
	}
	frame := func() *caseFrame {
		if len(st.cases) == 0 {
			return nil
		}
		return &st.cases[len(st.cases)-1]
	}
	word := func(tok shellToken, quoted, atCmd bool) {
		cmdPos = false
		f := frame()
		atFrame := f != nil && f.parens == tok.parens
		if quoted {
			if atFrame && f.phase == caseHead {
				f.head++
			}
			return
		}
		switch {
		case atFrame && f.phase == caseHead:
			if tok.Text == "in" && f.head > 0 {
				f.phase, f.patStart = casePattern, len(out)
			} else {
				f.head++
			}
		case tok.Text == "esac" && atFrame && (atCmd || (f.phase == casePattern && len(out)-1 == f.patStart)):
			st.cases = st.cases[:len(st.cases)-1]
		case tok.Text == "case" && atCmd && !(atFrame && f.phase == casePattern):
			st.cases = append(st.cases, caseFrame{parens: tok.parens, phase: caseHead})
		default:
			cmdPos = atCmd && shellCommandWords[tok.Text]
		}
	}
	flush := func() {
		if cur.Len() == 0 {
			return
		}
		tok := shellToken{Text: cur.String(), Cmd: cmdPos, Redir: redir, Quoted: curQuoted, QuotedHead: quotedHead, parens: depth(), backtick: st.backtick}
		redir = false
		quoted, atCmd := curQuoted, cmdPos
		out = append(out, tok)
		cur.Reset()
		curQuoted = false
		quotedHead = false
		word(tok, quoted, atCmd)
	}
	closePattern := func() bool {
		f := frame()
		if f == nil || f.phase != casePattern || f.parens != depth() {
			return false
		}
		for j := f.patStart; j < len(out); j++ {
			t := &out[j]
			if t.parens == f.parens && !t.backtick && !strings.Contains(t.Text, "`") && !strings.Contains(t.Text, "$(") {
				t.Pattern = true
			}
		}
		f.phase = caseBody
		return true
	}
	endLine := func() {
		st.parens = depth()
		kept := st.cases[:0]
		for _, f := range st.cases {
			if f.parens <= st.parens {
				kept = append(kept, f)
			}
		}
		st.cases = kept
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		top := byte(0)
		if len(stack) > 0 {
			top = stack[len(stack)-1]
		}
		switch top {
		case '\'':
			if c == '\'' {
				stack = stack[:len(stack)-1]
			} else {
				cur.WriteByte(c)
			}
		case '"':
			switch {
			case c == '"':
				stack = stack[:len(stack)-1]
				curQuoted = true
			case c == '\\' && i+1 < len(s):
				i++
				cur.WriteByte(s[i])
				curQuoted = true
			case c == '$' && strings.HasPrefix(s[i+1:], "(("):
				flush()
				stack = append(stack, '(', '(')
				cmdPos, redir = false, false
				i += 2
			case c == '$' && i+1 < len(s) && s[i+1] == '(':
				flush()
				stack = append(stack, '(')
				cmdPos, redir = true, false
				i++
			default:
				cur.WriteByte(c)
				curQuoted = true
			}
		default:
			switch {
			case stripComments && c == '#' && cur.Len() == 0:
				endLine()
				return out
			case c == ';':
				flush()
				n := 0
				switch {
				case strings.HasPrefix(s[i+1:], ";&"):
					n = 2
				case strings.HasPrefix(s[i+1:], ";"), strings.HasPrefix(s[i+1:], "&"):
					n = 1
				}
				i += n
				if f := frame(); n > 0 && f != nil && f.parens == depth() && f.phase != caseHead {
					f.phase, f.patStart = casePattern, len(out)
				}
				cmdPos, redir = true, false
			case c == ' ' || c == '\t' || c == '\r' || c == '\n':
				flush()
			case c == '&' && strings.HasPrefix(s[i+1:], ">"):
				flush()
				redir = true
			case c == '|' || c == '&':
				flush()
				cmdPos, redir = true, false
			case c == '`':
				flush()
				st.backtick = !st.backtick
				cmdPos, redir = true, false
			case c == '(' && strings.HasPrefix(s[i+1:], "("):
				flush()
				stack = append(stack, '(', '(')
				cmdPos, redir = false, false
				i++
			case c == '(':
				flush()
				stack = append(stack, '(')
				cmdPos, redir = true, false
			case c == ')':
				flush()
				if closePattern() {
					cmdPos = true
				} else if top == '(' {
					stack = stack[:len(stack)-1]
				}
			case c == '\'' || c == '"':
				if !strings.ContainsRune(cur.String(), '=') {
					quotedHead = true
				}
				stack = append(stack, c)
				curQuoted = true
			case c == '\\' && i+1 < len(s):
				if !strings.ContainsRune(cur.String(), '=') {
					quotedHead = true
				}
				i++
				cur.WriteByte(s[i])
				curQuoted = true
			case c == '<':
				if cur.Len() > 0 && hasClosingAngle(s[i+1:]) {
					cur.WriteByte(c)
				} else {
					flush()
					i += redirectDup(s[i+1:])
					redir = true
				}
			case c == '>':
				if strings.ContainsRune(cur.String(), '<') {
					cur.WriteByte(c)
				} else {
					flush()
					i += redirectDup(s[i+1:])
					redir = true
				}
			default:
				cur.WriteByte(c)
			}
		}
	}
	flush()
	endLine()
	return out
}

func redirectDup(rest string) int {
	if strings.HasPrefix(rest, "&") {
		return 1
	}
	return 0
}

func hasClosingAngle(rest string) bool {
	for i := 0; i < len(rest); i++ {
		switch rest[i] {
		case '>':
			return i > 0
		case ' ', '\t', '\r', '\n', ';', '|', '&', '(', ')', '<', '\'', '"', '`':
			return false
		}
	}
	return false
}

func LoadSkills(dir string) (map[string]Skill, error) {
	return loadSkills(dir, skillLoad{read: os.ReadFile})
}

func LoadSkillsStrict(dir string, read func(string) ([]byte, error)) (map[string]Skill, error) {
	return loadSkills(dir, skillLoad{read: read, strict: true})
}

type skillLoad struct {
	read   func(string) ([]byte, error)
	strict bool
}

var strictSkillName = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

func loadSkills(dir string, o skillLoad) (map[string]Skill, error) {
	base := filepath.Base(dir)
	if o.strict {
		info, err := os.Lstat(dir)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return map[string]Skill{}, nil
		case err != nil:
			return nil, fmt.Errorf("%s: cannot be read", base)
		case !info.IsDir():
			return nil, fmt.Errorf("%s: not a directory", base)
		}
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		if o.strict {
			return nil, fmt.Errorf("%s: cannot be read", base)
		}
		if os.IsNotExist(err) {
			return map[string]Skill{}, nil
		}
		return nil, err
	}
	filePaths := map[string]string{}
	dirPaths := map[string]string{}
	nameSet := map[string]bool{}
	var errs []error
	for _, e := range ents {
		if o.strict {
			t := e.Type()
			if !t.IsRegular() && !t.IsDir() {
				errs = append(errs, fmt.Errorf("%s: %q is not a regular file or directory", base, e.Name()))
				continue
			}
		}
		if !e.IsDir() {
			if strings.HasSuffix(e.Name(), ".md") && e.Name() != readmeFile {
				name := strings.TrimSuffix(e.Name(), ".md")
				if o.strict && !strictSkillName.MatchString(name) {
					errs = append(errs, fmt.Errorf("%s: %q is not a valid skill name", base, e.Name()))
					continue
				}
				filePaths[name] = filepath.Join(dir, e.Name())
				nameSet[name] = true
			}
			continue
		}
		if e.Name() == testdataDir {
			continue
		}
		p := filepath.Join(dir, e.Name(), SkillFile)
		if !o.strict {
			if info, err := os.Stat(p); err == nil && info.Mode().IsRegular() {
				dirPaths[e.Name()] = p
				nameSet[e.Name()] = true
			}
			continue
		}
		info, err := os.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if !strictSkillName.MatchString(e.Name()) {
			errs = append(errs, fmt.Errorf("%s: %q is not a valid skill name", base, e.Name()))
			continue
		}
		if err == nil && !info.Mode().IsRegular() {
			errs = append(errs, fmt.Errorf("%s/%s: %s is not a regular file or directory", base, e.Name(), SkillFile))
			continue
		}
		if werr := strictSkillTree(filepath.Join(dir, e.Name()), base+"/"+e.Name()); werr != nil {
			errs = append(errs, werr)
			continue
		}
		dirPaths[e.Name()] = p
		nameSet[e.Name()] = true
	}
	names := make([]string, 0, len(nameSet))
	for name := range nameSet {
		names = append(names, name)
	}
	sort.Strings(names)
	out := map[string]Skill{}
	loadOne := func(name, p, skillDir string) {
		b, err := o.read(p)
		if err != nil {
			if o.strict {
				rel, _ := filepath.Rel(filepath.Dir(dir), p)
				err = fmt.Errorf("%s: %v", filepath.ToSlash(rel), err)
			}
			errs = append(errs, err)
			return
		}
		s, err := ParseSkill(name, string(b))
		if err != nil {
			if o.strict {
				err = fmt.Errorf("%s: %w", base, err)
			}
			errs = append(errs, err)
			return
		}
		s.Path = p
		s.Dir = skillDir
		out[name] = s
	}
	for _, name := range names {
		fp, hasFile := filePaths[name]
		dp, hasDir := dirPaths[name]
		if hasFile && hasDir {
			err := fmt.Errorf("skill %s: duplicate skill defined at both %s and %s",
				name, path.Join(base, name+".md"), path.Join(base, name, SkillFile))
			if o.strict {
				err = fmt.Errorf("%s: %w", base, err)
			}
			errs = append(errs, err)
			loadOne(name, fp, "")
			continue
		}
		if hasFile {
			loadOne(name, fp, "")
		} else {
			loadOne(name, dp, filepath.Join(dir, name))
		}
	}
	return out, errors.Join(errs...)
}

func strictSkillTree(dir, rel string) error {
	var bad []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == dir {
			return nil
		}
		r, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		if config.LocalOnlyPath(r) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if t := d.Type(); !t.IsRegular() && !t.IsDir() {
			bad = append(bad, fmt.Sprintf("%s: %q is not a regular file or directory", rel, filepath.ToSlash(r)))
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("%s: cannot be read", rel)
	}
	if len(bad) > 0 {
		return errors.New(strings.Join(bad, "; "))
	}
	return nil
}

type ShellLine struct {
	Line  int
	Words []string
}

func ShellWords(s string) []string {
	return tokenTexts(shellTokenize(s, true, &shellState{}), false)
}

func ShellBlockLines(text string) []ShellLine {
	var out []ShellLine
	var fenceCh byte
	fenceCount := 0
	inShell := false
	var sc heredocScanner
	for i, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if fenceCount > 0 {
			if mdfence.Close(trimmed, fenceCh, fenceCount) {
				fenceCh, fenceCount, inShell = 0, 0, false
				sc = heredocScanner{}
				continue
			}
			if inShell {
				if words, ok := sc.next(line); ok {
					out = append(out, ShellLine{Line: i + 1, Words: words})
				}
			}
			continue
		}
		if ch, n, lang, ok := mdfence.Open(trimmed); ok {
			fenceCh, fenceCount = ch, n
			inShell = shellFence(lang)
		}
	}
	return out
}

func ShellScriptLines(text string) []ShellLine {
	var out []ShellLine
	var sc heredocScanner
	for i, line := range strings.Split(text, "\n") {
		if words, ok := sc.next(line); ok {
			out = append(out, ShellLine{Line: i + 1, Words: words})
		}
	}
	return out
}

type heredoc struct {
	delim  string
	strip  bool
	quoted bool
}

type heredocScanner struct {
	pending []heredoc
	st      shellState
}

func (s *heredocScanner) next(line string) ([]string, bool) {
	toks, body, ok := s.tokens(line)
	if !ok {
		return nil, false
	}
	return tokenTexts(toks, body), true
}

func (s *heredocScanner) tokens(line string) (toks []shellToken, body, ok bool) {
	if len(s.pending) > 0 {
		h := s.pending[0]
		end := line
		if h.strip {
			end = strings.TrimLeft(end, "\t")
		}
		if end == h.delim {
			s.pending = s.pending[1:]
			return nil, true, false
		}
		if h.quoted {
			return nil, true, false
		}
		return shellTokenize(line, true, &shellState{}), true, true
	}
	s.pending = heredocsOpened(line)
	return shellTokenize(line, true, &s.st), false, true
}

func heredocsOpened(line string) []heredoc {
	var out []heredoc
	var quote byte
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			} else if c == '\\' && quote == '"' {
				i++
			}
			continue
		case c == '\'' || c == '"':
			quote = c
			continue
		case c == '\\':
			i++
			continue
		case c == '#' && (i == 0 || line[i-1] == ' ' || line[i-1] == '\t'):
			return out
		case c != '<' || i+1 >= len(line) || line[i+1] != '<':
			continue
		}
		j := i + 2
		if j < len(line) && line[j] == '<' {
			i = j
			continue
		}
		h := heredoc{}
		if j < len(line) && line[j] == '-' {
			h.strip = true
			j++
		}
		for j < len(line) && (line[j] == ' ' || line[j] == '\t') {
			j++
		}
		var delim strings.Builder
		var q byte
		for ; j < len(line); j++ {
			d := line[j]
			if q != 0 {
				if d == q {
					q = 0
				} else {
					delim.WriteByte(d)
				}
				continue
			}
			if d == '\'' || d == '"' {
				q, h.quoted = d, true
				continue
			}
			if d == '\\' && j+1 < len(line) {
				h.quoted = true
				j++
				delim.WriteByte(line[j])
				continue
			}
			if strings.IndexByte(" \t;|&<>()", d) >= 0 {
				break
			}
			delim.WriteByte(d)
		}
		if delim.Len() > 0 {
			h.delim = delim.String()
			out = append(out, h)
		}
		i = j - 1
	}
	return out
}

func shellFence(lang string) bool { return lang == "sh" || lang == "bash" || lang == "check" }

func commandFence(lang string) bool { return lang == "sh" || lang == "bash" || lang == "shell" }

type Command struct {
	Line int
	Name string
}

func ScriptCommands(text string) []Command { return commandsIn(text, false) }

func BlockCommands(text string) []Command { return commandsIn(text, true) }

func ScriptFunctions(text string) []string {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		if m := shellFuncDef.FindStringSubmatch(line); m != nil {
			out = append(out, m[1]+m[2])
		}
	}
	return out
}

var (
	commandNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*$`)
	assignmentWord     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\[[^]]*\])?\+?=`)
	shellFuncDef       = regexp.MustCompile(`^\s*(?:function\s+([A-Za-z_][A-Za-z0-9_.:-]*)|([A-Za-z_][A-Za-z0-9_.:-]*)\s*\(\s*\))`)
	shellReserved      = wordSet("if then else elif fi case esac for select while until do done in function time { } ! [[ ]]")
)

func wordSet(words string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.Fields(words) {
		out[w] = true
	}
	return out
}

func commandsIn(text string, fenced bool) []Command {
	var out []Command
	var sc heredocScanner
	var fenceCh byte
	fenceCount := 0
	inShell := false
	var cont strings.Builder
	contLine := 0
	defined := map[string]bool{}
	for i, line := range strings.Split(text, "\n") {
		if fenced {
			trimmed := strings.TrimSpace(line)
			if fenceCount == 0 {
				if ch, n, lang, ok := mdfence.Open(trimmed); ok {
					fenceCh, fenceCount, inShell = ch, n, commandFence(lang)
				}
				continue
			}
			if mdfence.Close(trimmed, fenceCh, fenceCount) {
				fenceCh, fenceCount, inShell = 0, 0, false
				sc, contLine = heredocScanner{}, 0
				cont.Reset()
				continue
			}
			if !inShell {
				continue
			}
		}
		lineNo := i + 1
		if len(sc.pending) == 0 {
			if cont.Len() == 0 {
				contLine = lineNo
			}
			switch logical := cont.String() + line; {
			case continuedLine(line):
				cont.WriteString(line[:len(line)-1])
				cont.WriteByte(' ')
				continue
			case openQuote(logical):
				cont.WriteString(line)
				cont.WriteByte('\n')
				continue
			default:
				line, lineNo = logical, contLine
				cont.Reset()
			}
		}
		toks, body, ok := sc.tokens(line)
		if !ok || body {
			continue
		}
		if m := shellFuncDef.FindStringSubmatch(line); m != nil {
			defined[m[1]+m[2]] = true
		}
		out = append(out, commandWords(toks, lineNo)...)
	}
	return slices.DeleteFunc(out, func(c Command) bool { return defined[c.Name] })
}

func openQuote(s string) bool {
	var q byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case q == '\'':
			if c == '\'' {
				q = 0
			}
		case q == '"':
			if c == '\\' {
				i++
			} else if c == '"' {
				q = 0
			}
		case c == '\\':
			i++
		case c == '\'' || c == '"':
			q = c
		case c == '#' && (i == 0 || s[i-1] == ' ' || s[i-1] == '\t'):
			return false
		}
	}
	return q != 0
}

func continuedLine(line string) bool {
	n := len(line) - len(strings.TrimRight(line, `\`))
	return n%2 == 1
}

func commandWords(toks []shellToken, line int) []Command {
	var out []Command
	names, _ := commandHeads(toks)
	for _, n := range names {
		if n != "" {
			out = append(out, Command{Line: line, Name: n})
		}
	}
	return out
}

func commandHeads(toks []shellToken) (names []string, atCmd []bool) {
	names = make([]string, len(toks))
	atCmd = make([]bool, len(toks))
	carry := -1
	for i, t := range toks {
		at := t.Cmd
		switch {
		case t.parens < carry:
			carry = -1
		case t.parens == carry && !t.Redir:
			at, carry = true, -1
		}
		if t.Redir || !at || t.Pattern {
			continue
		}
		atCmd[i] = true
		if (!t.Quoted && t.Text == "time") || (!t.QuotedHead && assignmentWord.MatchString(t.Text)) {
			if strings.Count(t.Text, "${") <= strings.Count(t.Text, "}") {
				carry = t.parens
			}
			continue
		}
		if (!t.Quoted && shellReserved[t.Text]) || !commandNamePattern.MatchString(t.Text) {
			continue
		}
		names[i] = t.Text
	}
	return names, atCmd
}
