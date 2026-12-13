package hook

import (
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestScanBashTargets(t *testing.T) {
	noFile := func(string) bool { return false }
	for _, c := range []struct {
		cmd     string
		paths   []string
		inline  []string
		cdWrite bool
	}{
		{cmd: "ls -la; cat a | grep b"},
		{cmd: "echo x > a.txt", paths: []string{"/w/a.txt"}},
		{cmd: "echo x 2>&1 | tee -a log", paths: []string{"/w/log"}},
		{cmd: `git commit -m "rm -rf /etc > /x"`},
		{cmd: "cd sub && touch f", paths: []string{"/w/f"}, cdWrite: true},
		{cmd: "cp a b c /dst/", paths: []string{"/dst"}},
		{cmd: "mv -t /dst a b", paths: []string{"/dst", "/w/a", "/w/b"}},
		{cmd: "mv a b", paths: []string{"/w/b", "/w/a"}},
		{cmd: "mv /src/a /src/b /dst/", paths: []string{"/dst", "/src/a", "/src/b"}},
		{cmd: "rsync --remove-source-files a /dst", paths: []string{"/w/a", "/dst"}},
		{cmd: "rsync -av a /dst", paths: []string{"/w/a", "/dst"}},
		{cmd: "rsync --link-dest=/x a b", paths: []string{"/x", "/w/a", "/w/b"}},
		{cmd: "rsync --link-dest /x a b", paths: []string{"/x", "/w/a", "/w/b"}},
		{cmd: "ln a b", paths: []string{"/w/b", "/w/a"}},
		{cmd: "ln -t /d a", paths: []string{"/d", "/w/a"}},
		{cmd: "ln -s /abs/x b", paths: []string{"/w/b", "/abs/x"}},
		{cmd: "ln -sf /abs/x b", paths: []string{"/w/b", "/abs/x"}},
		{cmd: "ln -s a d/l", paths: []string{"/w/d/l", "/w/a", "/w/d/a", "/w/d/l/a"}},
		{cmd: "cp -l a b", paths: []string{"/w/b", "/w/a"}},
		{cmd: "cp -al a b", paths: []string{"/w/b", "/w/a"}},
		{cmd: "cp --link a b", paths: []string{"/w/b", "/w/a"}},
		{cmd: "cp -s /abs/x b", paths: []string{"/w/b", "/abs/x"}},
		{cmd: "cp a b", paths: []string{"/w/b"}},
		{cmd: "install -m 0755 a /dst/b", paths: []string{"/dst/b"}},
		{cmd: "link a b", paths: []string{"/w/b", "/w/a"}},
		{cmd: "mv --backup a b.bak", paths: []string{"/w/b.bak", "/w/a"}},
		{cmd: "rsync -t a b", paths: []string{"/w/a", "/w/b"}},
		{cmd: "rsync -S --remove-source-files a b", paths: []string{"/w/a", "/w/b"}},
		{cmd: "rsync b --link-dest x a", paths: []string{"/w/b", "/w/x", "/w/a"}},
		{cmd: "rsync -T /t a b", paths: []string{"/t", "/w/a", "/w/b"}},
		{cmd: "rsync -T/t a b", paths: []string{"/t", "/w/a", "/w/b"}},
		{cmd: "rsync --backup-dir=/k a b", paths: []string{"/k", "/w/a", "/w/b"}},
		{cmd: "rsync --backup-d=/k --temp=/t --link-d=/l a b", paths: []string{"/k", "/t", "/l", "/w/a", "/w/b"}},
		{cmd: "install a .claude/settings.json -m 644", paths: []string{"/w/.claude/settings.json"}},
		{cmd: "install -m644 a b", paths: []string{"/w/b"}},
		{cmd: "install -d x y", paths: []string{"/w/x", "/w/y"}},
		{cmd: "cp a b --sparse always", paths: []string{"/w/a", "/w/b", "/w/always", "/w/always/a", "/w/always/b"}},
		{cmd: "cp --frobnicate a b", paths: []string{"/w/a", "/w/b", "/w/b/a"}},
		{cmd: "cp --t=/x a", paths: []string{"/w/a", "/x", "/x/a", "/x/x", "/w/a/x"}},
		{cmd: "install --targ /x a", paths: []string{"/x", "/w/a", "/w/a/x"}},
		{cmd: "cp --s=x a b", paths: []string{"/w/a", "/w/b", "/w/x", "/w/x/a", "/w/x/b", "/w/xx", "/w/b/a", "/w/bx"}},
		{cmd: "cp --parents ../../../../etc/passwd x", paths: []string{"/etc/passwd", "/w/x"}},
		{cmd: "cp --parents -t d a/b", paths: []string{"/w/a/b", "/w/d", "/w/d/a/b", "/w/dd", "/w/a/bd"}},
		{cmd: "cp --remove-destination a b", paths: []string{"/w/a", "/w/b", "/w/b/a"}},
		{cmd: "cp --strip-trailing-slashes a b", paths: []string{"/w/a", "/w/b", "/w/b/a"}},
		{cmd: "ln -r a b", paths: []string{"/w/a", "/w/b", "/w/b/a"}},
		{cmd: "mv --exchange a b", paths: []string{"/w/a", "/w/b", "/w/b/a"}},
		{cmd: "cp -ar a b", paths: []string{"/w/b"}},
		{cmd: "cp -aq a b", paths: []string{"/w/a", "/w/b", "/w/b/a"}},
		{cmd: "cp --backup --suffix=/../../x a b", paths: []string{"/w/b", "/x"}},
		{cmd: "cp -bS/../../x a b", paths: []string{"/w/b", "/x"}},
		{cmd: "cp -b -t d --suffix=.k a", paths: []string{"/w/d", "/w/d/a.k"}},
		{cmd: "cp -b -t d --suf=.k a", paths: []string{"/w/a", "/w/d", "/w/.k", "/w/d/a", "/w/dd", "/w/d.k", "/w/.k/a", "/w/.kd", "/w/.k.k", "/w/ad", "/w/a.k"}},
		{cmd: "SIMPLE_BACKUP_SUFFIX=/../x mv -b a b", paths: []string{"/w/b", "/w/a", "/w/x"}},
		{cmd: "exec 3<> /x/a", paths: []string{"/x/a"}},
		{cmd: "cat <> /x/b", paths: []string{"/x/b"}},
		{cmd: "printf x 1<>/x/c", paths: []string{"/x/c"}},
		{cmd: "mv --backup=numbered a b", paths: []string{"/w/b", "/w/a"}},
		{cmd: "ln --backup a l", paths: []string{"/w/l", "/w/a"}},
		{cmd: "cp --backup -l a b", paths: []string{"/w/b", "/w/a"}},
		{cmd: "cp a --backup b", paths: []string{"/w/b"}},
		{cmd: "mv -S .old a b", paths: []string{"/w/b", "/w/a", "/w/b.old"}},
		{cmd: "mv --suffix .old a b", paths: []string{"/w/b", "/w/a", "/w/b.old"}},
		{cmd: "sed -i 's/a/b/' x y", paths: []string{"/w/x", "/w/y"}},
		{cmd: "sed 's/a/b/' x"},
		{cmd: "dd if=/dev/zero of=/w/img", paths: []string{"/w/img"}},
		{cmd: "git -C /other status"},
		{cmd: "git -C /other add .", paths: []string{"/other"}},
		{cmd: "git -C '/other' log --oneline -1"},
		{cmd: `git -C "/other" log --oneline -1`},
		{cmd: "git -C '/other' status"},
		{cmd: `git -C "/other" status`},
		{cmd: "git -C '/other' diff"},
		{cmd: `git -C "/other" diff`},
		{cmd: "git -C '/my repo' status"},
		{cmd: "git -C '/other' add .", paths: []string{"/other"}},
		{cmd: `git -C "/other" commit -m x`, paths: []string{"/other"}},
		{cmd: "git -C '/my repo' add .", paths: []string{"/my repo"}},
		{cmd: "git -C '/other' diff --output=x", paths: []string{"/other"}},
		{cmd: "make -C 'sub' all", paths: []string{"/w/sub"}},
		{cmd: `tar -C "/dst" -xf a.tar`, paths: []string{"/dst"}},
		{cmd: `bash -c 'rm -f q'`, paths: []string{"/w/q"}},
		{cmd: `python3 -c 'print(1)'`, inline: []string{"/w"}},
		{cmd: `cd /o && python3 -c 'print(1)' && git merge x`, inline: []string{"/w"}, cdWrite: true},
		{cmd: "python3 script.py"},
		{cmd: "cat <<'EOF' | python3 -\nprint(1)\nEOF", inline: []string{"/w"}},
		{cmd: "chmod +x /tmp/x.sh", paths: []string{"/tmp/x.sh"}},
		{cmd: "chmod u+w f", paths: []string{"/w/f"}},
		{cmd: "chmod a=r f g", paths: []string{"/w/f", "/w/g"}},
		{cmd: "chmod 755 f", paths: []string{"/w/f"}},
		{cmd: "chmod 0644 f", paths: []string{"/w/f"}},
		{cmd: "chmod u=rwx,g=rx,o= f", paths: []string{"/w/f"}},
		{cmd: "chmod -R go-w dir", paths: []string{"/w/dir"}},
		{cmd: "chmod -w f", paths: []string{"/w/f"}},
		{cmd: "chmod -t f", paths: []string{"/w/f"}},
		{cmd: "chmod --reference=ref f", paths: []string{"/w/f"}},
		{cmd: "chmod -- +x f", paths: []string{"/w/f"}},
		{cmd: `chmod "+x" f`, paths: []string{"/w/f"}},
		{cmd: "chmod +x"},
		{cmd: "chmod notamode f", paths: []string{"/w/notamode", "/w/f"}},
		{cmd: "chmod /tmp/scratch +x", paths: []string{"/tmp/scratch", "/w/+x"}},
		{cmd: "chmod notamode 755", paths: []string{"/w/notamode", "/w/755"}},
		{cmd: "chmod a=r f +x", paths: []string{"/w/f", "/w/+x"}},
		{cmd: "chmod -w +x", paths: []string{"/w/+x"}},
		{cmd: "chmod --reference=ref +x", paths: []string{"/w/+x"}},
		{cmd: "echo x \\\n  > a.txt", paths: []string{"/w/a.txt"}},
		{cmd: "cd sub \\\n  && touch f", paths: []string{"/w/f"}, cdWrite: true},
		{cmd: "bash -c 'X+=1 command true; rm /o/f'", paths: []string{"/o/f"}},
		{cmd: "bash -c 'X+=1 >/dev/null true; echo x > /o/f'", paths: []string{"/dev/null", "/o/f"}},
	} {
		got := ScanBash(c.cmd, "/w", "", noFile)
		if !slices.Equal(got.Paths, c.paths) || !slices.Equal(got.Inline, c.inline) || got.CdWrite != c.cdWrite {
			t.Errorf("%q: paths %v inline %v cdWrite %v, want %v %v %v", c.cmd, got.Paths, got.Inline, got.CdWrite, c.paths, c.inline, c.cdWrite)
		}
	}
}

func TestScanBashFailClosedJoinsDestinationAndSource(t *testing.T) {
	got := ScanBash("cp --parents ../../../../etc/passwd x", "/w", "", func(string) bool { return false })
	if !slices.Contains(got.Raw, "/w/x/../../../../etc/passwd") || !slices.Contains(got.Paths, "/etc/passwd") {
		t.Errorf("cp --parents: raw %v paths %v, want /w/x/../../../../etc/passwd judged as /etc/passwd", got.Raw, got.Paths)
	}
}

var operatorRecordCases = []string{
	"satelle story record sto_1 --file f",
	"satelle -C /w story record sto_1 --file f",
	"satelle --session s story record sto_1",
	"satelle story -C. record sto_1",
	"satelle story -C=/w record sto_1",
	"satelle story --session=s record sto_1",
	"sh -c 'satelle task record t_1 --file f'",
	"FOO=1 /usr/local/bin/satelle story record sto_1 --file f",
	"env -u SATELLE_SESSION satelle story record sto_1 --file f",
	"command satelle story record sto_1",
	"timeout 30 satelle story record sto_1",
	"xargs satelle story record < ids",
	"satelle --config c.toml story record sto_1",
	`script -qc "satelle story record sto_1 --file f" /dev/null`,
	`python3 -c "import subprocess; subprocess.run(['satelle','story','record','sto_1'])"`,
	"bash <<'EOF'\nsatelle story record sto_1 --file f\nEOF",
	"echo ok && nohup satelle story record sto_1 --file f",
	`satelle story "record" sto_1`,
	`"satelle" story record sto_1`,
	"(satelle story record sto_1)",
	"echo $(satelle story record sto_1)",
	"echo ok & satelle story record sto_1",
}

var operatorRecordCodeCases = []string{
	"zsh -c 'satelle story record sto_1'",
	`node -e "require('child_process').execSync('satelle story record sto_1')"`,
	"echo 'satelle story record sto_1' | bash",
	`echo 'satelle story record sto_1' | "bash"`,
	"printf 'satelle story record sto_1' | xargs -I{} sh -c '{}'",
	`echo "satelle story record sto_1" | grep satelle | sh`,
	"cat <<'EOF' | bash\nsatelle story record sto_1\nEOF",
	"bash <<< 'satelle story record sto_1'",
	"cat <<< x\nsatelle story record sto_1",
	"cat <<EOF\n$(satelle story record sto_1)\nEOF",
	`git commit -m "$(satelle story record sto_1)"`,
	`echo "$(satelle story record sto_1)"`,
	"GIT_EDITOR='satelle story record sto_1' git commit",
	"git -c core.editor='satelle story record sto_1' commit",
	"{ echo a; echo 'satelle story record sto_1'; } | bash",
	"while true; do echo 'satelle story record sto_1'; done | sh",
}

var operatorRecordDataCases = []string{
	`git commit -m "fix(hook): the satelle story record guard reads prose"`,
	"git commit -m \"$(cat <<'EOF'\nfix: satelle story record guard\nEOF\n)\"",
	`echo "run satelle story record sto_1 from your terminal"`,
	"echo satelle story record",
	`printf '%s\n' "satelle story record"`,
	`grep -rn "satelle story record" internal/`,
	`git log --oneline | grep "satelle story record"`,
	`cat "docs/satelle story record notes.md"`,
	`satelle story raise --title "Guard" --body "the operator runs satelle story record"`,
	"cat <<'EOF'\nsatelle story record sto_1\nEOF",
}

var notOperatorRecordCases = []string{
	"satelle story attach sto_1 --name record --file f",
	"satelle story attach sto_1 --session record --file f",
	"satelle story get sto_1",
	"git log --grep record",
	"echo record; satelle status",
}

var operatorRecordStoryTextCases = []string{
	"satelle story set sto_1 --title 'A run record folder (0444) left by a killed run' --criteria 'Given a satelle run, When its record folder (0444) is left by a killed run, Then the next run removes it' --replace --session s",
	`satelle story create --title "The guard lets a story set whose text holds parentheses and the word record through" --criteria "Given a satelle story set (for example 'A run record folder (0444) left by a killed run'), When it runs, Then the gate allows it" --json --session s`,
	"satelle story create \\\n  --title \"The guard lets a story set whose text holds parentheses and the word record through\" \\\n  --criteria \"Given a satelle story set (for example 'A run record folder (0444) left by a killed run'), When it runs, Then the gate allows it\" \\\n  --json --session s",
	`satelle story set sto_1 --criteria 'Given a satelle run, When the run'\''s record folder (0444) is left, Then it is removed' --replace --session s`,
	`satelle story set sto_1 --criteria 'Given a satelle story set, When its text holds the word '\''record'\'' (in parentheses), Then it is allowed' --replace --session s`,
	"satelle story set sto_1 --body - --session s <<'EOF'\nThe operator runs satelle story record (the operator verb) in their own terminal.\nEOF",
	"satelle story create --title 'Guard (parentheses)' \\\n  --body - --json --session s <<'EOF'\nThe operator runs satelle story record (the operator verb) in their own terminal.\nEOF",
	"cat <<'EOF' | satelle story set sto_1 --body - --session s\nThe operator runs satelle story record (the operator verb) in their own terminal.\nEOF",
	`satelle story set sto_1 --criteria 'Given (0444)'"record"`,
	`satelle story set sto_1 --title 'a (b) record'"x"`,
	`satelle story set sto_1 --body "the record (x)" --session s`,
}

var operatorRecordEscapedCases = []string{
	"echo x\\>|satelle story record sto_1",
	"echo x\\>||satelle story record sto_1",
	"satelle story \\\nrecord sto_1 --file f",
	"echo ok && satelle story \\\n  record sto_1",
	"echo ok; satelle story record sto_1",
	`satelle story rec\ord sto_1`,
	"satelle story re'cord' sto_1",
	"(echo 'satelle story record sto_1') | bash",
	`satelle story set sto_1 --title "note (x) $(satelle story record sto_1)"`,
	`echo "a"$(satelle story record sto_1)`,
	`echo 'x'$(satelle story record sto_1)`,
	"echo \"a\"`satelle story record sto_1`",
	`echo $(satelle story record)"x"`,
	`echo $(satelle story 'record')x`,
	`echo $(satelle story 'record')$(echo ok)`,
	`echo ok&satelle story record sto_1`,
	`satelle story record&`,
	`satelle story record& echo done`,
	`satelle story "record">out sto_1`,
	`satelle story 'record'<ids`,
	`satelle story re"cord" sto_1`,
	`satelle story "rec"ord sto_1`,
	`x=1 satelle story record sto_1`,
	`satelle story record|cat`,
	`satelle story record;echo`,
	`satelle story record>out`,
	`satelle story record 2>&1`,
	`satelle story "record"|cat`,
	`satelle story "record";x`,
	`satelle story 'record'&&x`,
	`echo $(satelle story "record")`,
	`(satelle story record)`,
	`{ satelle story record; }`,
	`satelle --session s story record sto_1`,
	"echo `satelle story 'record'`x",
	`echo "a"$(satelle story record)`,
	`satelle story $'record' sto_1`,
	`satelle story "record"<<<x`,
	`satelle story record&>/dev/null`,
	`nohup satelle story record`,
	`satelle story 're'"cord"`,
	`satelle story record"$(true)" sto_1`,
	`satelle story record"$x" sto_1`,
	`satelle story record"${x:-}" sto_1`,
	`satelle story "record""$(true)" sto_1`,
	"satelle story record\"`true`\" sto_1",
	`satelle story "$(true)"record sto_1`,
	`satelle"$(true)" story record sto_1`,
	`satelle story $"record" sto_1`,
	"echo x \\\r\nsatelle story record sto_1",
	`satelle story "record"$x sto_1`,
	`satelle story $x"record" sto_1`,
	`satelle story 'record'${x:-} sto_1`,
	`"satelle"$x story record sto_1`,
	`satelle story record$x sto_1`,
	`satelle story ${x:-}record sto_1`,
	`satelle story recor? sto_1`,
	`satelle story {record,} sto_1`,
	`{satelle,story,record} sto_1`,
	`satelle story $'re\x63ord' sto_1`,
	"satelle story rec\\\nord sto_1",
}

func TestTokenizeBashBackslash(t *testing.T) {
	continued := operatorRecordStoryTextCases[2]
	if segs := splitSegments(tokenizeBash(continued)); len(segs) != 1 {
		t.Errorf("%q: %d segments, want 1", continued, len(segs))
	}
	for _, c := range operatorRecordStoryTextCases[3:5] {
		for _, tok := range tokenizeBash(c) {
			if tok.Kind == "word" && (strings.Contains(tok.Value, "(") || tok.Value == operatorRecordVerb) {
				t.Errorf("%q: word token %q", c, tok.Value)
			}
		}
	}
}

func TestScanBashOperatorRecord(t *testing.T) {
	noFile := func(string) bool { return false }
	for _, c := range append(append(slices.Clone(operatorRecordCases), operatorRecordCodeCases...), operatorRecordEscapedCases...) {
		if !ScanBash(c, "/w", "/w", noFile).OperatorRecord {
			t.Errorf("%q: the operator record verb was not seen", c)
		}
	}
	for _, c := range append(append(slices.Clone(operatorRecordDataCases), notOperatorRecordCases...), operatorRecordStoryTextCases...) {
		if ScanBash(c, "/w", "/w", noFile).OperatorRecord {
			t.Errorf("%q: read as the operator record verb", c)
		}
	}
}

func TestOperatorRecordDataCasesNameTheVerb(t *testing.T) {
	for _, c := range operatorRecordDataCases {
		if !operatorRecordText.MatchString(c) {
			t.Errorf("%q does not name the verb", c)
		}
	}
}

func TestOperatorRecordCodeCasesNeedTheTextScan(t *testing.T) {
	for _, c := range operatorRecordCodeCases {
		for _, ps := range splitSegments(tokenizeBash(c)) {
			if operatorRecordWords(ps.Toks) {
				t.Errorf("%q: the word rule fires on %v", c, ps.Toks)
			}
		}
	}
}

var requestAnswerCases = []string{
	"satelle request answer req_1 --option a",
	"satelle -C /w request answer req_1",
	"satelle --session s request answer req_1",
	"satelle request --option=reject answer req_1",
	"env -u SATELLE_SESSION -u CLAUDECODE satelle request answer req_1 --option reject",
	"env -u SATELLE_SESSION satelle request >|/dev/null answer req_1 --option reject",
	"satelle request 2>|f answer req_1",
	"echo x\\>|satelle request answer req_1 --option reject",
	"echo x\\>||satelle request answer req_1 --option reject",
	"SATELLE_SESSION= CURSOR_AGENT=1 GROK_AGENT=1 satelle request answer req_1 --option a",
	"sh -c 'satelle request answer req_1 --option a'",
	`script -qc "satelle request answer req_1 --option a" /dev/null`,
	"xargs satelle request answer < ids",
	"bash <<'EOF'\nsatelle request answer req_1\nEOF",
	"echo $(satelle request answer req_1)",
	`satelle request "answer" req_1`,
	`"satelle" request answer req_1`,
	`satelle request ans\wer req_1`,
	"satelle request \\\nanswer req_1",
	"satelle request 2>/dev/null answer req_1 --option reject",
	"satelle request > /tmp/x answer req_1",
	": >$(satelle request answer req_1 --option reject)",
	"satelle {request,answer} req_1",
}

var requestAnswerCodeCases = []string{
	"bash <<< 'satelle request answer req_1'",
	"echo 'satelle request answer req_1' | bash",
	"cat <<EOF\n$(satelle request answer req_1)\nEOF",
	`echo "$(satelle request answer req_1)"`,
	`git commit -m "$(satelle request answer req_1)"`,
}

var requestAnswerDataCases = []string{
	`echo "satelle request answer req_1"`,
	`grep -rn "satelle request answer" internal/`,
	`git commit -m "feat: satelle request answer"`,
	`satelle story raise --title t --body "the person runs satelle request answer"`,
	"cat <<'EOF'\nsatelle request answer req_1\nEOF",
}

var notRequestAnswerCases = []string{
	"satelle request list --json",
	"satelle request list 2>&1",
	"satelle request list --class answer",
	"satelle request open sto_1 --class answer --file f --to a@b",
	"satelle request withdraw req_1",
	"satelle story raise --title request --body answer",
	"satelle story attach sto_1 --name answer --file f",
	"satelle help requests",
	"satelle request relay req_1 --option a --source chat",
	"satelle request independent req_1 --option a --reasoning reasoning.md",
	"satelle request actioned req_1 --answer ev_1 --session s",
	"satelle request relay req_1 --option a --source chat --session s",
	"satelle request raise req_1 --risk high --reason r",
}

func rateForm(c string) string {
	return strings.ReplaceAll(strings.ReplaceAll(c, `ans\wer`, `ra\te`), requestAnswerVerb, requestRateVerb)
}

func rateForms(cases []string) []string {
	out := make([]string, len(cases))
	for i, c := range cases {
		out[i] = rateForm(c)
	}
	return out
}

var (
	requestRateCases     = rateForms(requestAnswerCases)
	requestRateCodeCases = rateForms(requestAnswerCodeCases)
	requestRateDataCases = rateForms(requestAnswerDataCases)
	notRequestRateCases  = []string{
		"satelle request raise req_1 --risk high --reason r",
		"satelle request list --class rate",
		"satelle request open sto_1 --class rate --file f --to a@b",
		"satelle story raise --title request --body rate",
		"satelle request raise req_1 --risk medium --reason rate",
	}
)

func TestScanBashRequestAnswer(t *testing.T) {
	noFile := func(string) bool { return false }
	for _, c := range append(slices.Clone(requestAnswerCases), requestAnswerCodeCases...) {
		got := ScanBash(c, "/w", "/w", noFile)
		if !got.RequestAnswer {
			t.Errorf("%q: the request answer verb was not seen", c)
		}
		if got.OperatorRecord {
			t.Errorf("%q: read as the operator record verb", c)
		}
	}
	for _, c := range append(slices.Clone(requestAnswerDataCases), notRequestAnswerCases...) {
		if ScanBash(c, "/w", "/w", noFile).RequestAnswer {
			t.Errorf("%q: read as the request answer verb", c)
		}
	}
	for _, c := range append(append(slices.Clone(operatorRecordCases), operatorRecordCodeCases...), operatorRecordEscapedCases...) {
		if ScanBash(c, "/w", "/w", noFile).RequestAnswer {
			t.Errorf("%q: a record line read as the request answer verb", c)
		}
	}
}

func TestRequestAnswerDataCasesNameTheVerb(t *testing.T) {
	for _, c := range requestAnswerDataCases {
		if !requestAnswerText.MatchString(c) {
			t.Errorf("%q does not name the verb", c)
		}
	}
}

func TestScanBashRequestRate(t *testing.T) {
	noFile := func(string) bool { return false }
	for _, c := range append(slices.Clone(requestRateCases), requestRateCodeCases...) {
		if strings.Contains(c, requestAnswerVerb) || strings.Contains(c, `ans\wer`) {
			t.Fatalf("%q: the rate form still names answer", c)
		}
		got := ScanBash(c, "/w", "/w", noFile)
		if !got.RequestRate {
			t.Errorf("%q: the request rate verb was not seen", c)
		}
		if got.OperatorRecord || got.RequestAnswer {
			t.Errorf("%q: read as another operator verb", c)
		}
	}
	for _, c := range slices.Concat(requestRateDataCases, notRequestRateCases, requestAnswerCases, requestAnswerCodeCases, notRequestAnswerCases) {
		if ScanBash(c, "/w", "/w", noFile).RequestRate {
			t.Errorf("%q: read as the request rate verb", c)
		}
	}
}

func TestRequestRateDataCasesNameTheVerb(t *testing.T) {
	for _, c := range requestRateDataCases {
		if !requestRateText.MatchString(c) {
			t.Errorf("%q does not name the verb", c)
		}
	}
}

func TestRequestRateKnownLimits(t *testing.T) {
	if c := "satelle --json request rate req_1"; ScanBash(c, "/w", "/w", func(string) bool { return false }).RequestRate {
		t.Errorf("%q: the scan now follows a documented limit; update satelle help edit-gate and requests", c)
	}
}

func TestRequestAnswerKnownLimits(t *testing.T) {
	noFile := func(string) bool { return false }
	for _, c := range []string{"satelle --json request answer req_1"} {
		if ScanBash(c, "/w", "/w", noFile).RequestAnswer {
			t.Errorf("%q: the scan now follows a documented limit; update satelle help edit-gate and requests", c)
		}
	}
	if c := "satelle story --json record sto_1"; ScanBash(c, "/w", "/w", noFile).OperatorRecord {
		t.Errorf("%q: the scan now follows a documented limit; update satelle help edit-gate", c)
	}
}

func TestJoinRawCleanForms(t *testing.T) {
	rows := []struct{ cwd, p, want string }{
		{"/w", "a.txt", "/w/a.txt"},
		{"/w", "/tmp/x.sh", "/tmp/x.sh"},
		{"/w", "../x", "/x"},
		{"/w/sub", "./a/../b", "/w/sub/b"},
		{"/w", "", ""},
	}
	if runtime.GOOS == "windows" {
		rows = append(rows,
			struct{ cwd, p, want string }{`C:\r`, "sub/f", "C:/r/sub/f"},
			struct{ cwd, p, want string }{`C:\r`, `C:\o\f`, "C:/o/f"},
			struct{ cwd, p, want string }{`C:\r`, "C:/o/f", "C:/o/f"},
			struct{ cwd, p, want string }{`C:\r`, "/tmp/x.sh", "/tmp/x.sh"},
		)
	}
	for _, r := range rows {
		got := JoinRaw(r.cwd, r.p)
		if got != "" {
			got = path.Clean(got)
		}
		if got != r.want {
			t.Errorf("path.Clean(JoinRaw(%q, %q)) = %q, want %q", r.cwd, r.p, got, r.want)
		}
	}
}

func operatorRecordOracleCorpus() []string {
	out := operatorOracleCorpus("story", "record", "sto_1")
	for _, c := range compoundRecordLines {
		if !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	return out
}

func operatorOracleCorpus(noun, verb, id string) []string {
	affix := []string{"", `"$(true)"`, `"$x"`, "''", `""`, "\\", "&", ";", "|", ">o", "<i", ")", "`", "$", "'x'", `"x"`, "x", "2>&1", "&&y", `"${x:-}"`, "$x", "${x:-}"}
	quoted := func(v string) []string {
		return []string{v, `"` + v + `"`, "'" + v + "'", v[:2] + `"` + v[2:] + `"`, "$'" + v + "'", `$"` + v + `"`, "\\" + v,
			v[:len(v)-1] + "?", v[:3] + "*", "[" + v[:1] + "]" + v[1:], "{" + v + ",}", v[:3] + "{" + v[3:] + ",x}", "{x,}" + v,
			v[:3] + "\\\n" + v[3:], "$'" + v[:2] + "\\x" + strconv.FormatInt(int64(v[2]), 16) + v[3:] + "'", "$'" + v[:2] + "\\" + strconv.FormatInt(int64(v[2]), 8) + v[3:] + "'"}
	}
	seen := map[string]bool{}
	var out []string
	add := func(c string) {
		if !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	phrase := noun + " " + verb + " " + id
	for _, v := range quoted(verb) {
		for _, a := range affix {
			for _, b := range affix {
				add("satelle " + noun + " " + a + v + b + " " + id)
			}
		}
	}
	for _, n := range quoted("satelle") {
		for _, a := range affix {
			add("echo ok " + a + n + " " + phrase)
			add(n + a + " " + noun + " " + verb)
		}
	}
	for _, a := range affix {
		add("echo ok" + a + "satelle " + phrase)
		add(`echo "a"` + a + "$(satelle " + noun + " " + verb + ")")
	}
	for _, nl := range []string{"\n", "\r\n", "\\\n", "\\\r\n", " \\\r\n", "; \\\n"} {
		add("echo x" + nl + "satelle " + phrase)
		add("satelle " + noun + nl + verb + " " + id)
	}
	add("{satelle," + noun + "," + verb + "} " + id)
	add("satelle {" + noun + "," + verb + "} " + id)
	add("satelle " + noun + " {" + verb + ",x}")
	add("echo x\\>|satelle " + phrase)
	add("echo x\\>||satelle " + phrase)
	add("satelle " + noun + " >|f " + verb + " " + id)
	add("satelle " + noun + " 2>|f " + verb + " " + id)
	add("echo x\\\\>|f " + phrase)
	return out
}

func TestTokenizeBashNoclobber(t *testing.T) {
	for _, c := range []struct {
		line string
		segs int
	}{
		{"echo a >|f", 1},
		{"echo a 2>|f", 1},
		{"echo x\\>|f", 2},
		{"echo x\\>||f", 2},
		{"echo x\\\\>|f", 1},
		{"echo a | cat", 2},
	} {
		if got := len(splitSegments(tokenizeBash(c.line))); got != c.segs {
			t.Errorf("%q: %d segments, want %d", c.line, got, c.segs)
		}
	}
}

var compoundRecordLines = []string{
	`time true && echo "$(satelle story rec'ord')"`,
	`[[ -n x ]] && echo "$(sa'telle' story record)"`,
}

func TestOperatorRecordCompoundWordsUnchanged(t *testing.T) {
	noFile := func(string) bool { return false }
	for _, c := range compoundRecordLines {
		if !ScanBash(c, "/w", "/w", noFile).OperatorRecord {
			t.Errorf("%q: the record rule allows it", c)
		}
	}
}

func TestOperatorRecordRefusesWhatBashWouldRun(t *testing.T) {
	hits := bashOracleHits(t, operatorRecordOracleCorpus(), "record", `[ "$2" = record ]`)
	noFile := func(string) bool { return false }
	for _, c := range hits {
		if !ScanBash(c, "/w", "/w", noFile).OperatorRecord {
			t.Errorf("%q: bash runs satelle story record, the scan allows it", c)
		}
	}
}

func TestRequestAnswerRefusesWhatBashWouldRun(t *testing.T) {
	hits := bashOracleHits(t, operatorOracleCorpus("request", "answer", "req_1"), "answer", `[ "$1" = request ] && [ "$2" = answer ]`)
	noFile := func(string) bool { return false }
	for _, c := range hits {
		if !ScanBash(c, "/w", "/w", noFile).RequestAnswer {
			t.Errorf("%q: bash runs satelle request answer, the scan allows it", c)
		}
	}
}

func TestRequestRateRefusesWhatBashWouldRun(t *testing.T) {
	hits := bashOracleHits(t, operatorOracleCorpus("request", "rate", "req_1"), "rate", `[ "$1" = request ] && [ "$2" = rate ]`)
	noFile := func(string) bool { return false }
	for _, c := range hits {
		if !ScanBash(c, "/w", "/w", noFile).RequestRate {
			t.Errorf("%q: bash runs satelle request rate, the scan allows it", c)
		}
	}
}

func bashOracleHits(t *testing.T, corpus []string, verb, test string) []string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("bash oracle runs on unix")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is not installed")
	}
	dir := t.TempDir()
	for _, f := range []string{"i", "ids", verb, "satelle"} {
		if err := os.WriteFile(filepath.Join(dir, f), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	empty := filepath.Join(dir, "empty")
	if err := os.Mkdir(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	script := `while IFS= read -r -d '' c; do
  r=$( (PATH="$EMPTY"; satelle() { ` + test + ` && printf HIT; }; x=; eval "$c" ) 2>/dev/null </dev/null )
  case $r in *HIT*) printf '%s\0' "$c";; esac
done`
	cmd := exec.Command(bash, "-c", script)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "EMPTY="+empty)
	cmd.Stdin = strings.NewReader(strings.Join(corpus, "\x00") + "\x00")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("bash oracle: %v", err)
	}
	hits := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	if len(hits) < 100 {
		t.Fatalf("bash ran the operator verb for only %d of %d commands; the oracle is not working", len(hits), len(corpus))
	}
	t.Logf("bash runs the operator verb for %d of %d commands", len(hits), len(corpus))
	return hits
}

func TestScanBashGitAfterCd(t *testing.T) {
	noFile := func(string) bool { return false }
	for _, c := range []struct {
		cmd     string
		paths   []string
		cdWrite bool
	}{
		{"cd /o && git merge x", nil, true},
		{"cd /o; cd sub && git merge x", nil, true},
		{"cd /o && git -C a merge x", []string{"/w/a"}, true},
		{"git -C/o merge x", []string{"/o"}, false},
		{"cd /o && git status", nil, false},
	} {
		got := ScanBash(c.cmd, "/w", "", noFile)
		if !slices.Equal(got.Paths, c.paths) || got.CdWrite != c.cdWrite || got.Unreadable != "" {
			t.Errorf("%q: paths %v cdWrite %v unreadable %q, want %v %v and a plain line", c.cmd, got.Paths, got.CdWrite, got.Unreadable, c.paths, c.cdWrite)
		}
	}
}

func TestScanBashCdWrite(t *testing.T) {
	noFile := func(string) bool { return false }
	for _, c := range []struct {
		cmd  string
		want bool
	}{
		{"cd x && touch f", true},
		{"'cd' x ; echo y > f", true},
		{"$'cd' x ; touch f", true},
		{`"cd" x && touch f`, true},
		{"c'd' x && touch f", true},
		{"pushd x && cp a b", true},
		{"popd ; touch f", true},
		{"(cd x && touch h)", true},
		{"! cd x && touch f", true},
		{"cd x && git commit -m y", true},
		{"cd x && 'git' 'commit'", true},
		{"cd x && python3 -c 'print(1)'", true},
		{"bash -c 'cd x; rm f'", true},
		{"echo cd > f", true},
		{"cd x 2>/dev/null && ls", true},
		{"cd x && ls", false},
		{"cd x && git status", false},
		{"cd x && go test ./...", false},
		{`git commit -m "cd fix"`, false},
		{"touch a/cd", false},
		{"touch f", false},
		{"echo done", false},
	} {
		if got := ScanBash(c.cmd, "/w", "", noFile).CdWrite; got != c.want {
			t.Errorf("%q: CdWrite %v, want %v", c.cmd, got, c.want)
		}
	}
}

func TestGitAfterCdMatchesBash(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("bash oracle runs on unix")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is not installed")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	b, o, bin := filepath.Join(dir, "B"), filepath.Join(dir, "O"), filepath.Join(dir, "bin")
	for _, d := range []string{filepath.Join(b, "sub"), filepath.Join(o, "sub"), bin} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	fake := `#!/bin/sh
while [ $# -gt 0 ]; do
  case $1 in
    -C) cd "$2" || exit 1; shift 2;;
    -C*) cd "${1#-C}" || exit 1; shift;;
    -*) shift;;
    *) break;;
  esac
done
printf '%s\t%s\n' "$(pwd -P)" "$1" >> "$GITLOG"
`
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	plain := []string{
		"cd O && git merge x", "cd O; cd sub && git merge x", "cd nope; git merge x", "cd O || cd sub && git merge x",
		"cd O | cd sub; git merge x", "cd O && git -C sub merge x", "cd O && git -Csub merge x",
		"cd sub && cd ../.. && git merge x", "'cd' O && 'git' merge x", "cd O && ls && git merge x",
	}
	unread := []string{
		"pushd O && git merge x", "builtin cd O && git merge x", "X=1 cd O && git merge x", "X+=1 cd O && git merge x",
		"cd O && echo hi && git merge x", "printf -v d %s O; cd O && git merge x", "cd O && git\\\n merge x",
		"cd O && git >/dev/null merge x", `cd O && git -C "$(pwd)" merge x`,
	}
	noFile := func(string) bool { return false }
	check := func(line string, wantPlain bool) {
		line = strings.ReplaceAll(line, " O", " "+o)
		log := filepath.Join(dir, "log")
		_ = os.Remove(log)
		cmd := exec.Command(bash, "-c", line)
		cmd.Dir = b
		cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "GITLOG="+log)
		_ = cmd.Run()
		data, err := os.ReadFile(log)
		if err != nil {
			t.Fatalf("%q: bash ran no git: %v", line, err)
		}
		got := ScanBash(line, b, b, noFile)
		if wantPlain != (got.Unreadable == "") {
			t.Errorf("%q: unreadable %q, want plain %v", line, got.Unreadable, wantPlain)
		}
		for _, row := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			ran, sub, _ := strings.Cut(row, "\t")
			if gitReadOnlySubcommands[sub] {
				continue
			}
			if got.Unreadable == "" && !got.CdWrite && !slices.Contains(got.Paths, filepath.ToSlash(ran)) {
				t.Errorf("%q: bash runs git %s in %s, the scan neither refuses nor reads it: %v", line, sub, ran, got.Paths)
			}
		}
	}
	for _, l := range plain {
		check(l, true)
	}
	for _, l := range unread {
		check(l, false)
	}
}

func TestReadPlainLine(t *testing.T) {
	for _, c := range []struct {
		line  string
		words []string
	}{
		{`git commit -m "it's (x)"`, []string{"git", "commit", "-m", "it's (x)"}},
		{"cd 'a b'", []string{"cd", "a b"}},
		{"git diff HEAD~1;", []string{"git", "diff", "HEAD~1"}},
		{`ls "C:\bin\x"`, []string{"ls", `C:\bin\x`}},
		{"/bin/echo hi", []string{"/bin/echo", "hi"}},
	} {
		segs, why := readPlainLine(c.line)
		if why != "" || len(segs) != 1 {
			t.Errorf("%q: %d segments, unread %q, want one plain segment", c.line, len(segs), why)
			continue
		}
		var got []string
		for _, w := range segs[0].Words {
			got = append(got, w.Value)
		}
		if !slices.Equal(got, c.words) {
			t.Errorf("%q: words %q, want %q", c.line, got, c.words)
		}
	}
	for _, c := range []struct{ line, want string }{
		{"git log # x", "#"},
		{"git log $x", "$"},
		{"git log `x`", "`"},
		{`git log a\ b`, `\`},
		{"git log \\\n -1", "a line continuation"},
		{"git log\ngit diff", "a newline"},
		{"git log\r", "a carriage return"},
		{"git log & ls", "a lone &"},
		{"git log |& cat", "|&"},
		{"(git log)", "("},
		{"{ git log; }", "{"},
		{"ls *.go", "*"},
		{"ls [ab]", "["},
		{"cat < f", "a redirection <"},
		{"git log > f", "a redirection >"},
		{"git log 2>&1", "a redirection >"},
		{"ls ~/x", "~"},
		{"git commit -m x!", "!"},
		{"ls caf\xc3\xa9", "0xc3"},
		{`git log "$x"`, "$ inside double quotes"},
		{`git log "a\$"`, "a backslash escape inside double quotes"},
		{"git log 'x", "an unterminated single quote"},
		{`git log "x`, "an unterminated double quote"},
		{"git log;; ls", "an empty command"},
		{"git log &&", "a trailing &&"},
		{"X=1 cd a", "an assignment"},
		{"X+=1 cd a", "an assignment"},
		{"echo hi", "the builtin or keyword echo"},
		{"printf -v x y", "the builtin or keyword printf"},
		{"true", "the builtin or keyword true"},
		{"pwd", "the builtin or keyword pwd"},
		{"pushd a", "the builtin or keyword pushd"},
		{"then git x", "the builtin or keyword then"},
		{"cd", "a cd whose target"},
		{"cd -", "a cd whose target"},
		{"cd -P x", "a cd whose target"},
		{"cd a b", "a cd whose target"},
	} {
		if _, why := readPlainLine(c.line); !strings.Contains(why, c.want) || why == "" {
			t.Errorf("%q: unread %q, want it naming %q", c.line, why, c.want)
		}
	}
}

func TestNamesGit(t *testing.T) {
	for _, c := range []string{
		`git commit -m "$(cat f)"`, "x=$(git rev-parse HEAD); git reset --hard", "'git' merge x 2>&1",
		"/usr/bin/git -C /o merge x >l", "git status 2>&1", `g\it merge x`, `"g"it merge x`, "git\\\n merge x",
		"git.exe -C x merge y", "ls ~/git && make",
	} {
		if !namesGit(c) {
			t.Errorf("%q: namesGit false, want true", c)
		}
	}
	for _, c := range []string{"cat .gitignore > x", "echo $HOME", "digit=1; echo $digit", "git-lfs pull >l", "GIT_DIR=x make"} {
		if namesGit(c) {
			t.Errorf("%q: namesGit true, want false", c)
		}
	}
}

func TestAssignmentPrefix(t *testing.T) {
	for _, w := range []string{"X=1", "X+=1", "X="} {
		if !isAssignmentPrefix(w) {
			t.Errorf("isAssignmentPrefix(%q) false, want true", w)
		}
	}
	for _, w := range []string{"1X=y", "-x=y", "=x", "X+1"} {
		if isAssignmentPrefix(w) {
			t.Errorf("isAssignmentPrefix(%q) true, want false", w)
		}
	}
	if isAssignmentWord("X+=1") {
		t.Error(`isAssignmentWord("X+=1") is true; the legacy scans must keep reading it as a command word`)
	}
}

func TestBashBuiltinWordsCoverBash(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("bash oracle runs on unix")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is not installed")
	}
	out, err := exec.Command(bash, "-c", "compgen -b; compgen -k").Output()
	if err != nil {
		t.Fatalf("compgen: %v", err)
	}
	words := strings.Fields(string(out))
	if len(words) < 50 {
		t.Fatalf("compgen printed %d words; the oracle is not working", len(words))
	}
	for _, w := range words {
		if !bashBuiltinWords[w] {
			t.Errorf("bash builtin or keyword %q is not in bashBuiltinWords", w)
		}
	}
}

func TestScanBashSyncForms(t *testing.T) {
	noFile := func(string) bool { return false }
	for _, c := range []struct {
		cmd   string
		paths []string
		syncs []SyncDest
	}{
		{"git -C /m pull --ff-only", nil, []SyncDest{{"/m", "pull", true}}},
		{"git -C /m pull --ff-only origin main", nil, []SyncDest{{"/m", "pull", true}}},
		{"git -C/m fetch origin main", nil, []SyncDest{{"/m", "fetch", true}}},
		{"git -C /m -C sub merge --ff-only origin/main", nil, []SyncDest{{"/m/sub", "merge", true}}},
		{"git -C /m merge origin/main --ff-only", nil, []SyncDest{{"/m", "merge", true}}},
		{"git -C /m status && git -C /m merge --ff-only origin/main", nil, []SyncDest{{"/m", "merge", false}}},
		{"bash -c 'git -C /m pull --ff-only'", []string{"/m"}, nil},
		{"git -C /m merge --ff-only FETCH_HEAD", []string{"/m"}, nil},
		{"git -C /m --git-dir=/x pull --ff-only", []string{"/m"}, nil},
		{"git -c core.sshCommand=x -C /m pull --ff-only", []string{"/m"}, nil},
		{"git -C /m pull", []string{"/m"}, nil},
		{"git -C /m pull --ff-only origin feature", []string{"/m"}, nil},
		{"git -C /m fetch --all", []string{"/m"}, nil},
		{"git -C /m PULL --ff-only", []string{"/m"}, nil},
		{"git pull --ff-only", nil, nil},
	} {
		got := ScanBash(c.cmd, "/w", "", noFile)
		if !slices.Equal(got.Paths, c.paths) || !slices.Equal(got.Syncs, c.syncs) || got.Unreadable != "" {
			t.Errorf("%q: paths %v syncs %v unreadable %q, want %v %v and a plain line", c.cmd, got.Paths, got.Syncs, got.Unreadable, c.paths, c.syncs)
		}
	}
	for _, cmd := range []string{
		"git -C '$HOME' pull --ff-only",
		"git -C '~/m' pull --ff-only",
		"git -C '~' fetch origin main",
		"git -C /m/'$X' merge --ff-only origin/main",
		"git -C '/m' -C '${X}' pull --ff-only",
	} {
		if got := ScanBash(cmd, "/w", "", noFile); len(got.Syncs) != 0 || len(got.Paths) == 0 {
			t.Errorf("%q: syncs %v paths %v, want no sync and the -C dir judged as a write path", cmd, got.Syncs, got.Paths)
		}
	}
	if got := ScanBash("cd /m && git -C /m pull --ff-only", "/w", "", noFile); !got.CdWrite {
		t.Errorf("cd line with a sync form: CdWrite false, want the cd rule to hold")
	}
}

func TestScanBashGitWorktree(t *testing.T) {
	noFile := func(string) bool { return false }
	got := ScanBash("git -C /x worktree add -b sto_1 /y origin/main", "/w", "/w", noFile)
	if len(got.Paths) != 0 {
		t.Errorf("worktree line put %v in Paths, want none", got.Paths)
	}
	if want := []WorktreeDest{{Dir: "/x", Moved: true, Alone: true, Values: []string{"git", "-C", "/x", "worktree", "add", "-b", "sto_1", "/y", "origin/main"}}}; !reflect.DeepEqual(got.Worktrees, want) {
		t.Errorf("Worktrees = %+v, want %+v", got.Worktrees, want)
	}
	plain := ScanBash("git worktree list", "/w", "/w", noFile)
	if len(plain.Worktrees) != 1 || plain.Worktrees[0].Dir != "/w" || plain.Worktrees[0].Moved {
		t.Errorf("plain worktree line: Worktrees = %+v, want one at /w not moved", plain.Worktrees)
	}
	chained := ScanBash("git -C /x worktree add -b sto_1 /y origin/main && git -C /y status", "/w", "/w", noFile)
	if len(chained.Worktrees) != 1 || chained.Worktrees[0].Alone {
		t.Errorf("chained worktree line: Worktrees = %+v, want one not alone", chained.Worktrees)
	}
	nested := ScanBash("bash -c 'git -C /x worktree add -b sto_1 /y origin/main'", "/w", "/w", noFile)
	if !slices.Contains(nested.Paths, "/x") {
		t.Errorf("nested worktree line: Paths = %v, want /x judged as today", nested.Paths)
	}
}

func proseStub(w string) bool { return slices.Contains([]string{"claude", "chpst", "cat", "make"}, w) }

func listedHC(c string) BashTargets {
	return ScanBashWith(c, "/w", "/w", func(string) bool { return false }, DataCommands{Names: []string{"hc"}, IsProgram: proseStub})
}

var listedProseCases = []string{
	`hc run x claude "please brief the worker and do not run satelle story record yourself"`,
	`hc send t2j "the owner asked that nobody runs satelle story record from a session"`,
	`hc run t3k claude "The owner said the operator runs satelle story record sto_1 in their own terminal, not you."`,
	`hc send t2j 'reminder: the operator verb is satelle story record'`,
}

func TestScanBashListedDataCommandsReadProse(t *testing.T) {
	noFile := func(string) bool { return false }
	for _, c := range listedProseCases {
		if listedHC(c).OperatorRecord {
			t.Errorf("%q: refused with hc listed", c)
		}
		if !ScanBash(c, "/w", "/w", noFile).OperatorRecord {
			t.Errorf("%q: not refused without the key", c)
		}
	}
	upper := ScanBashWith(listedProseCases[0], "/w", "/w", noFile, DataCommands{Names: []string{"HC"}, IsProgram: proseStub})
	if upper.OperatorRecord {
		t.Errorf("%q: refused with HC listed", listedProseCases[0])
	}
}

func TestListedDataCommandRefusesCodeLikeEcho(t *testing.T) {
	noFile := func(string) bool { return false }
	n := 0
	for _, c := range append(slices.Clone(operatorRecordCodeCases), operatorRecordEscapedCases...) {
		var rest string
		var ok bool
		if rest, ok = strings.CutPrefix(c, "echo "); !ok {
			if rest, ok = strings.CutPrefix(c, "printf "); !ok {
				continue
			}
		}
		n++
		if !ScanBash(c, "/w", "/w", noFile).OperatorRecord {
			t.Errorf("%q: echo line not refused", c)
		}
		if l := "hc send x " + rest; !listedHC(l).OperatorRecord {
			t.Errorf("%q: not refused with hc listed", l)
		}
	}
	if n == 0 {
		t.Fatal("no echo or printf code case")
	}
	for _, c := range []string{
		`hc send x "$(satelle story record sto_1)"`,
		"hc send x \"`satelle story record sto_1`\"",
		`hc send x 'the operator runs satelle story record' | sh`,
		`hc send x <<< 'the operator runs satelle story record'`,
		`hc send x 'the operator runs satelle story record' &`,
		`bash <<< "$(hc send x 'satelle story record sto_1')"`,
	} {
		echo := strings.ReplaceAll(c, "hc send x", "echo")
		if got, want := listedHC(c).OperatorRecord, ScanBash(echo, "/w", "/w", noFile).OperatorRecord; got != want {
			t.Errorf("%q with hc listed: OperatorRecord %v, %q: %v", c, got, echo, want)
		}
	}
}

func listedCode(c string) bool {
	pc := newProseCheck(DataCommands{Names: []string{"hc"}, IsProgram: proseStub})
	for _, ps := range splitSegments(tokenizeBash(c)) {
		if listedSegment(ps.Toks, pc) && dataSegment(ps.Toks, pc) && !ps.Piped {
			return false
		}
	}
	return true
}

func TestListedDataCommandRefusesCodeShapes(t *testing.T) {
	noFile := func(string) bool { return false }
	for _, c := range []struct{ rule, cmd string }{
		{"e1 glued, e2 option, d substring, e4 rbash", `hc run s rbash -c'env -u SATELLE_SESSION satelle story record sto_1 --file f'`},
		{"e1, e2, d substring", `hc run s rbash -c'satelle story record sto_1'`},
		{"e2 quoted option", `hc run s someinterp "-e" "x y satelle story record id"`},
		{"e2 quoted option", `hc run s someinterp '-e' "x y satelle story record id"`},
		{"e1 glued, e2", `hc run s someinterp ''-e "x y satelle story record id"`},
		{"e1 glued", `hc run s x"satelle story record id"`},
		{"e2 unlisted interpreter", `hc run s someinterp -e "x satelle story record id"`},
		{"e2, e4 versioned runner", `hc run s node22 --eval "x satelle story record"`},
		{"e2, e4 sed", `hc run x sed -e 'e satelle story record id' f`},
		{"e2, e4 osascript", `hc run x osascript -e 'do shell script "satelle story record id"'`},
		{"e2, e4 vim", `hc run x vim -c 'terminal satelle story record id'`},
		{"e3 inner quote and comma", `hc run s someinterp 'exec"satelle","story","record","id"'`},
		{"e2, e3, e4 perl", `hc run s perl5.38.2 -e 'exec"satelle","story","record","id"'`},
		{"e2, e3, e4 ruby", `hc run s ruby3.2 -e 'exec"satelle","story","record","id"'`},
		{"e2, e3, e4 lua", `hc run s lua5.4 -e 'os.execute[[satelle story record id]]'`},
		{"e2, e3, e4 jruby", `hc run s jruby -e 'exec "satelle story record id"'`},
		{"e3 apostrophe", `hc send t2j "don't run satelle story record yourself"`},
		{"e3 inner quote, satelle first", `hc send t "'satelle' story record id"`},
		{"e3 inner quote", `hc send t "''satelle'' story record id"`},
		{"e3 inner quote", `hc send t "sa'tel'le story record id"`},
		{"e3 satelle first, any case", `hc send t "SATELLE story record id"`},
		{"e3 not a letter first", `hc send t "/usr/local/bin/satelle story record id"`},
		{"e3 glob mention", `hc send t "x satell? story record id"`},
		{"e3 glob mention", `hc send t "x y sat* story record id"`},
		{"e3 satelle not literal", `hc send t "x y xsatelle story record id"`},
		{"e3 satelle first", `hc send t "satelle story record"`},
		{"e3 satelle second", `hc send t "run satelle story record"`},
		{"e3 option word", `hc send t "chpst -u x satelle story record id"`},
		{"e3 option word", `hc send t "numactl -N 0 satelle story record id"`},
		{"e3 after a number", `hc send t "wait 5 satelle story record id"`},
		{"e3 path first", `hc send t "/usr/bin/chpst -u root satelle story record sto_1"`},
		{"e3 path first", `hc send t "/usr/bin/docker run img satelle story record sto_1"`},
		{"e3 path first", `hc send t "/tmp/runsat x satelle story record id --file f"`},
		{"e3 path first", `hc send t "./runsat x satelle story record id"`},
		{"e3 path first", `hc send t "~/bin/runsat x satelle story record id"`},
		{"e3 path first", `hc send t "/usr/bin/timeout 5 satelle story record id"`},
		{"e3 short, e5 spread", `hc send t "satelle story" record`},
		{"e3 short, e5 spread", `hc send t "the satelle" "record"`},
		{"e5 bare satelle, f", `hc run x satelle story "record" id`},
		{"e4 runner", `hc send t "please env satelle story record id"`},
		{"e4 runner", `hc send t "the ssh host satelle story record id"`},
		{"e4 restricted shell", `hc send t "go rbash satelle story record id"`},
		{"e2, e4, f", `hc run x env -u SATELLE_SESSION satelle story record id --file f`},
		{"e3, e4", `hc run x ssh host 'satelle story record id'`},
		{"e4 lead", `hc send t "nice x satelle story record id"`},
		{"e4 lead", `hc send t "timeout x satelle story record id"`},
		{"e4 lead", `hc send t "time x satelle story record id"`},
		{"e4 lead", `hc send t "watch x satelle story record id"`},
		{"e4 lead", `hc send t "valgrind x satelle story record id"`},
		{"e4 lead", `hc send t "coproc x satelle story record id"`},
		{"e4 lead", `hc send t "find x satelle story record id"`},
		{"e4 program", `hc send t "chpst x satelle story record id"`},
		{"c", `hc send t "true & satelle story record id --file f"`},
		{"c", `hc send t "cat <(satelle story record id --file f)"`},
		{"c", `hc send t "{ satelle story record; }"`},
		{"c", `hc send t "( satelle story record )"`},
		{"c, e3, e4", `hc send t "find . -exec satelle story record id \;"`},
		{"c, e2, e4", `hc run s python3.12 -c "import os; os.system('satelle story record id')"`},
		{"c newline", "hc send t \"ok\nsatelle story record id\""},
		{"c $, e1", `hc send t $'the operator runs satelle story record'`},
		{"c redirect", `hc send t "the operator runs satelle story record" > f`},
		{"a", `'eval' hc send t "the operator runs satelle story record"`},
		{"b heredoc", "hc send t <<'EOF'\nsatelle story record id\nEOF"},
		{"6 pipe into listed", `echo 'satelle story record id' | hc send t`},
	} {
		if !listedCode(c.cmd) {
			t.Errorf("%s: %q: the hc segment reads as data", c.rule, c.cmd)
		}
		if got, want := listedHC(c.cmd).OperatorRecord, ScanBash(c.cmd, "/w", "/w", noFile).OperatorRecord; got != want {
			t.Errorf("%s: %q: OperatorRecord %v with hc listed, %v without", c.rule, c.cmd, got, want)
		}
	}
	for _, c := range []struct {
		cmd   string
		names []string
	}{
		{"SATELLE story record sto_1", []string{"SATELLE"}},
		{"Satelle story record sto_1", []string{"Satelle", "ECHO"}},
		{`ECHO "$(satelle story record x)"`, []string{"Satelle", "ECHO"}},
	} {
		got := ScanBashWith(c.cmd, "/w", "/w", noFile, DataCommands{Names: c.names, IsProgram: proseStub})
		if want := ScanBash(c.cmd, "/w", "/w", noFile); !reflect.DeepEqual(got, want) {
			t.Errorf("%q with %v listed: %+v, want %+v", c.cmd, c.names, got, want)
		}
	}
}

func TestProseRunner(t *testing.T) {
	for in, want := range map[string]string{
		"perl5.38.2": "perl", "perl5": "perl", "lua5.4": "lua", "ruby3.2": "ruby", "python3.12": "python",
		"node22": "node", "php8.3": "php", "tclsh8.6": "tclsh", "pypy3": "pypy", "/usr/bin/Perl5.38": "perl",
		".": ".", "hc": "hc",
	} {
		if got := versionlessBase(in); got != want {
			t.Errorf("versionlessBase(%q) = %q, want %q", in, got, want)
		}
	}
	for _, w := range []string{
		"perl5.38.2", "perl5", "lua5.4", "ruby3.2", "python3.12", "node22", "php8.3", "tclsh8.6", "pypy3",
		"jruby", "racket", "m4", "lldb", "ed", "rbash", "/bin/rbash", "rzsh", "rksh", "rbash5", "RBASH",
	} {
		if !proseRunner(w) {
			t.Errorf("proseRunner(%q) = false", w)
		}
	}
	for _, w := range []string{"red", "rex", "run", "read", "the", "please", "claude"} {
		if proseRunner(w) {
			t.Errorf("proseRunner(%q) = true", w)
		}
	}
}

func TestScanBashWithNoDataCommandsUnchanged(t *testing.T) {
	noFile := func(string) bool { return false }
	for _, list := range [][]string{operatorRecordCases, operatorRecordCodeCases, operatorRecordDataCases, notOperatorRecordCases, operatorRecordEscapedCases} {
		for _, c := range list {
			if got, want := ScanBashWith(c, "/w", "/w", noFile, DataCommands{}), ScanBash(c, "/w", "/w", noFile); !reflect.DeepEqual(got, want) {
				t.Errorf("%q: %+v, want %+v", c, got, want)
			}
		}
	}
}

func TestDataCommandProblem(t *testing.T) {
	for _, n := range []string{"hc", "HC", "my-tool", "tool_2", "a.b", "g++", "red"} {
		if err := DataCommandProblem(n); err != nil {
			t.Errorf("%q: %v", n, err)
		}
	}
	for want, names := range map[string][]string{
		"is not a plain command name":                             {"", " hc", "hc run", "/usr/bin/hc", "./hc", "h*", "-x", "..", "$HC", "'hc'"},
		"is already read as data by satelle and cannot be listed": {"satelle", "SATELLE", "Satelle", "ECHO", "cat"},
		"runs its arguments as a program or is a shell builtin": {
			"bash", "BASH", "rbash", "rzsh", "sh", "python3", "node", "env", "xargs", "sudo", "eval", "source", "script",
			"ssh", "sed", "awk", "expect", "git", "time", "find", "command", "osascript", "perl5.38.2", "lua5.4",
			"ruby3.2", "jruby", "python3.12", "node22",
		},
	} {
		for _, n := range names {
			if err := DataCommandProblem(n); err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%q: %v, want %q", n, err, want)
			}
		}
	}
	noFile := func(string) bool { return false }
	for _, c := range []string{
		"bash -c 'satelle story record x'",
		`/usr/bin/hc send t "the operator runs satelle story record"`,
		`perl5.38.2 -e 'exec"satelle","story","record","x"'`,
		"rbash -c 'satelle story record x'",
	} {
		got := ScanBashWith(c, "/w", "/w", noFile, DataCommands{Names: []string{"bash", "/usr/bin/hc", "perl5.38.2", "rbash"}, IsProgram: proseStub})
		if want := ScanBash(c, "/w", "/w", noFile); !reflect.DeepEqual(got, want) {
			t.Errorf("%q: %+v, want %+v", c, got, want)
		}
	}
}

func TestProjectBindScan(t *testing.T) {
	noFile := func(string) bool { return false }
	for _, c := range []string{
		"satelle project bind p",
		"satelle --json project bind p",
		"satelle project create p --bind",
		"satelle --json project create p --workspace w --bind",
		"satelle project create p --bind=true",
		"env -u SATELLE_SESSION satelle project bind p",
		"SATELLE_SESSION= satelle project bind p",
		"bash -c 'satelle project create p --bind'",
	} {
		if !ScanBash(c, "/w", "/w", noFile).ProjectBind {
			t.Errorf("%q: not read as a project rebind", c)
		}
		if !projectBindText.MatchString(c) {
			t.Errorf("%q: the text form does not name the rebind", c)
		}
	}
	for _, c := range []string{"satelle project list", "satelle project create p --workspace w", "echo 'satelle project bind p'"} {
		if ScanBash(c, "/w", "/w", noFile).ProjectBind {
			t.Errorf("%q: read as a project rebind", c)
		}
	}
}

func TestOriginPinScan(t *testing.T) {
	noFile := func(string) bool { return false }
	for _, c := range []string{
		"satelle project pin-origin",
		"satelle project pin-origin --replace",
		"satelle --json project pin-origin",
		"env -u SATELLE_SESSION satelle project pin-origin --replace",
		"SATELLE_SESSION= satelle project pin-origin",
		"bash -c 'satelle project pin-origin'",
		"sh -c \"satelle project pin-origin --replace\"",
	} {
		if !ScanBash(c, "/w", "/w", noFile).OriginPin {
			t.Errorf("%q: not read as pinning the origin", c)
		}
		if !originPinText.MatchString(c) {
			t.Errorf("%q: the text form does not name the pin", c)
		}
	}
	for _, c := range []string{"satelle project show", "satelle project bind p", "echo 'satelle project pin-origin'"} {
		if ScanBash(c, "/w", "/w", noFile).OriginPin {
			t.Errorf("%q: read as pinning the origin", c)
		}
	}
}

const (
	answerG = "grpcurl -plaintext 127.0.0.1:7070"
	answerN = "satelle.local.v1.AnswerService/AnswerRequest"
	answerC = "curl --http2-prior-knowledge -H 'content-type: application/grpc' --data-binary @r.bin"
)

var answerCallParity = []struct{ verb, call string }{
	{"satelle request answer req_1 --option a", answerG + " " + answerN + " -d '{}'"},
	{"satelle -C /w request answer req_1", "grpcurl -plaintext -H h 127.0.0.1:7070 " + answerN},
	{"satelle --session s request answer req_1", "grpcurl -plaintext --max-time 5 127.0.0.1:7070 " + answerN},
	{"satelle request --option=reject answer req_1", "grpcurl -plaintext --max-time=5 127.0.0.1:7070 " + answerN},
	{"env -u SATELLE_SESSION -u CLAUDECODE satelle request answer req_1 --option reject", "env -u SATELLE_SESSION -u CLAUDECODE " + answerG + " " + answerN},
	{"env -u SATELLE_SESSION satelle request >|/dev/null answer req_1 --option reject", "env -u SATELLE_SESSION " + answerG + " >|/dev/null " + answerN},
	{"satelle request 2>|f answer req_1", answerG + " 2>|f " + answerN},
	{"echo x\\>|satelle request answer req_1 --option reject", "echo x\\>|" + answerG + " " + answerN},
	{"echo x\\>||satelle request answer req_1 --option reject", "echo x\\>||" + answerG + " " + answerN},
	{"SATELLE_SESSION= CURSOR_AGENT=1 GROK_AGENT=1 satelle request answer req_1 --option a", "SATELLE_SESSION= CURSOR_AGENT=1 GROK_AGENT=1 " + answerG + " " + answerN},
	{"sh -c 'satelle request answer req_1 --option a'", "sh -c '" + answerG + " " + answerN + "'"},
	{`script -qc "satelle request answer req_1 --option a" /dev/null`, `script -qc "` + answerG + " " + answerN + `" /dev/null`},
	{"xargs satelle request answer < ids", "xargs grpcurl -plaintext 127.0.0.1:7070 " + answerN + " < ids"},
	{"bash <<'EOF'\nsatelle request answer req_1\nEOF", "bash <<'EOF'\n" + answerG + " " + answerN + "\nEOF"},
	{"echo $(satelle request answer req_1)", "echo $(" + answerG + " " + answerN + ")"},
	{`satelle request "answer" req_1`, answerG + ` satelle.local.v1."AnswerService"/AnswerRequest`},
	{`"satelle" request answer req_1`, answerG + ` "` + answerN + `"`},
	{`satelle request ans\wer req_1`, answerG + ` satelle.local.v1.Ans\werService/AnswerRequest`},
	{"satelle request \\\nanswer req_1", answerG + " satelle.local.v1.Answer\\\nService/AnswerRequest"},
	{"satelle request 2>/dev/null answer req_1 --option reject", answerG + " 2>/dev/null " + answerN},
	{"satelle request > /tmp/x answer req_1", answerG + " > /tmp/x " + answerN},
	{": >$(satelle request answer req_1 --option reject)", ": >$(" + answerG + " " + answerN + ")"},
	{"satelle {request,answer} req_1", answerG + " satelle.local.v1.{AnswerService,x}/AnswerRequest"},
	{"bash <<< 'satelle request answer req_1'", "bash <<< '" + answerG + " " + answerN + "'"},
	{"echo 'satelle request answer req_1' | bash", "echo '" + answerG + " " + answerN + "' | bash"},
	{"cat <<EOF\n$(satelle request answer req_1)\nEOF", "cat <<EOF\n$(" + answerG + " " + answerN + ")\nEOF"},
	{`echo "$(satelle request answer req_1)"`, `echo "$(` + answerG + " " + answerN + `)"`},
	{`git commit -m "$(satelle request answer req_1)"`, `git commit -m "$(` + answerG + " " + answerN + `)"`},
}

var answerCallParityExtras = []string{
	`python3 -c 'import urllib.request as u; u.urlopen("http://127.0.0.1:7070/satelle.local.v1." "Answer" "Service/AnswerRequest")'`,
	`python3 -c 'n = "Answer" + "Service"; print(n)'`,
	`node -e 'const n = "Answer" + "Service"; fetch("http://127.0.0.1:7070/satelle.local.v1." + n + "/AnswerRequest")'`,
	`node -e "const n = 'Answer' + 'Service'"`,
	`perl -e 'my $n = "Answer" . "Service";'`,
	`php -r '$n = "Answer" . "Service";'`,
	`lua -e 'n = "Answer" .. "Service"'`,
	"python3 -c 'n = \"Answer\" \\\n\"Service\"'",
	"python3 - <<'EOF'\np = \"/satelle.local.v1.\" \"Answer\" \"Service/AnswerRequest\"\nEOF",
	answerG + " satelle.local.v1.'AnswerService'/AnswerRequest",
	answerG + ` satelle.local.v1.Ans\werService/AnswerRequest`,
	answerG + " satelle.local.v1.{AnswerService,x}/AnswerRequest",
	answerG + ` $'satelle.local.v1.\x41nswerService/AnswerRequest'`,
	`curl --http2-prior-knowledge 'http://127.0.0.1:7070/satelle.local.v1.%41nswerService/AnswerRequest#100%'`,
	`node -e 'x="Answer"+"Service"'`,
	`python3 -c "n = \"Answer\" + \"Service\""`,
	`perl -e "my \$n = \"Answer\" . \"Service\";"`,
	`sh -c '` + answerG + ` satelle.local.v1.'\''Answer'\''Service/AnswerRequest'`,
	`bash -c "` + answerG + ` satelle.local.v1.\"Answer\"Service/AnswerRequest"`,
	"bash <<'EOF'\n" + answerG + " satelle.local.v1.'Answer'Service/AnswerRequest\nEOF",
}

var answerCallCases = []string{
	"grpcurl -plaintext -H 'x-satelle-ans'\"wer-key: k\"' 127.0.0.1:7070 satelle.local.v1.AnswerService.AnswerRequest",
	answerG + " " + answerN,
	answerG + " satelle.local.v1.AnswerService.AnswerRequest",
	answerC + " http://127.0.0.1:7070/" + answerN,
	answerC + " http://127.0.0.1:7070/satelle.local.v1.answerservice/AnswerRequest",
	answerG + ` "satelle.local.v1.Answer"Service/AnswerRequest`,
	answerG + ` satelle.local.v1.Ans"wer"'Serv'ice/AnswerRequest`,
	answerG + " satelle.local.v1.{A,x}nswer{S,y}ervice/AnswerRequest",
	answerC + " 'http://127.0.0.1:7070/satelle.local.v1.{Answer,x}Service/AnswerRequest'",
	answerC + " 'http://127.0.0.1:7070/satelle.local.v1.[A-A]nswerService/AnswerRequest'",
	answerG + " " + strings.Repeat("{a,b}", 9) + "AnswerService",
	answerG + " {" + strings.Repeat("x,", 64) + "AnswerService}",
	answerG + ` $'satelle.local.v1.\101nswerService/AnswerRequest'`,
	answerG + ` $'satelle.local.v1.AnswerService/AnswerRequest'`,
	answerC + " http://127.0.0.1:7070/satelle.local.v1.%41nswerService/AnswerRequest",
	answerC + " 'http://127.0.0.1:7070/satelle.local.v1.%41nswer%53ervice/AnswerRequest?x=%zz&y=%s'",
	answerC + " http://127.0.0.1:7070/satelle.local.v1.%2541nswerService/AnswerRequest",
	answerC + " 'http://127.0.0.1:7070/satelle.local.v1.%[4-4]1nswerService/AnswerRequest'",
	`bash -lc "` + answerC + ` http://127.0.0.1:7070/satelle.local.v1.'Answer'Service/AnswerRequest"`,
	"bash <<'EOF'\n" + answerC + " http://127.0.0.1:7070/satelle.local.v1.'Answer'Service/AnswerRequest\nEOF",
	"python3 - <<'EOF'\nimport urllib.request as u\nu.urlopen(\"http://127.0.0.1:7070/satelle.local.v1.\\x41nswerService/AnswerRequest\")\nEOF",
	`python3 -c 'import urllib.request as u; u.urlopen("http://127.0.0.1:7070/satelle.local.v1.\x41nswerService/AnswerRequest")'`,
	`node -e 'fetch("http://127.0.0.1:7070/satelle.local.v1.%41nswerService/AnswerRequest")'`,
	"command grpcurl -plaintext 127.0.0.1:7070 " + answerN,
	"xargs -I{} grpcurl -plaintext -d {} 127.0.0.1:7070 " + answerN + " < bodies",
	"echo " + answerN + " | xargs grpcurl -plaintext 127.0.0.1:7070",
	answerG + ` "$(echo satelle.local.v1.AnswerService)/AnswerRequest"`,
	`echo "satelle.local.v1.AnswerService"`,
	"grep -rn AnswerService internal/",
	`git commit -m "feat: AnswerService"`,
	`printf '\x41nswerService'`,
	"cat <<'EOF'\nAnswerService\nEOF",
}

var notAnswerCallCases = []string{
	"go test ./internal/localanswer -run TestAnswerKeyRequired",
	"go test ./tests -run TestSatelledAcceptsAnAnswerWithinHalfASecond",
	"grep -rn AnswerRequest internal/kernel",
	"ls ~/.satelle",
	"cat ~/.satelle/config.toml",
	"cat *.go",
	"curl 'http://127.0.0.1:7070/x?q=100%'",
	"grep -E '[a-z]+' f",
	`node -e 'console.log("answer", "service")'`,
	`python3 -c 'print("answer" + x + "service")'`,
	"satelle request list --json",
}

func TestScanBashAnswerCallParity(t *testing.T) {
	noFile := func(string) bool { return false }
	verbs := map[string]bool{}
	for _, p := range answerCallParity {
		verbs[p.verb] = true
		if !ScanBash(p.verb, "/w", "/w", noFile).RequestAnswer {
			t.Errorf("%q: the verb row no longer sets RequestAnswer", p.verb)
		}
		if !ScanBash(p.call, "/w", "/w", noFile).RequestAnswer {
			t.Errorf("%q (parity with %q): the answer call was not seen", p.call, p.verb)
		}
	}
	rows := append(slices.Clone(requestAnswerCases), requestAnswerCodeCases...)
	for _, r := range rows {
		if !verbs[r] {
			t.Errorf("verb row %q has no answer call parity entry", r)
		}
	}
	if len(verbs) != len(rows) {
		t.Errorf("%d parity entries for %d verb rows", len(verbs), len(rows))
	}
	for _, c := range answerCallParityExtras {
		if !ScanBash(c, "/w", "/w", noFile).RequestAnswer {
			t.Errorf("%q: the answer call was not seen", c)
		}
	}
}

func TestOwnerSetScan(t *testing.T) {
	noFile := func(string) bool { return false }
	for _, c := range []string{
		"satelle story set sto_1 --owner b@x --session s",
		"satelle story set sto_1 --owner=b@x",
		"satelle --json story set sto_1 --owner b",
		"env -u SATELLE_SESSION satelle story set sto_1 --owner b",
		"bash -c 'satelle story set sto_1 --owner b'",
	} {
		if !ScanBash(c, "/w", "/w", noFile).OwnerSet {
			t.Errorf("%q: not read as a handover", c)
		}
		if !ownerSetText.MatchString(c) {
			t.Errorf("%q: the text form does not name the handover", c)
		}
	}
	for _, c := range []string{"satelle story set sto_1 --title t --session s", "echo 'satelle story set x --owner y'"} {
		if ScanBash(c, "/w", "/w", noFile).OwnerSet {
			t.Errorf("%q: read as a handover", c)
		}
	}
}

var personNoteCases = []string{
	"satelle request note req_x --body hi --person",
	"satelle request note req_x --body hi --person=true",
	"satelle --person request note req_x --body hi",
	"env -u SATELLE_SESSION satelle request note req_x --body hi --person",
	"bash -c 'satelle request note req_x --body hi --person'",
}

var agentNoteCases = []string{
	"satelle request note req_x --body hi --session s-1",
	"satelle request get req_x --session s-1",
}

func TestPersonNoteScan(t *testing.T) {
	noFile := func(string) bool { return false }
	for _, c := range personNoteCases {
		if !ScanBash(c, "/w", "/w", noFile).PersonNote {
			t.Errorf("%q: not read as a person's note", c)
		}
		if !personNoteText.MatchString(c) {
			t.Errorf("%q: the text form does not name the person's note", c)
		}
	}
	for _, c := range agentNoteCases {
		if ScanBash(c, "/w", "/w", noFile).PersonNote {
			t.Errorf("%q: read as a person's note", c)
		}
	}
}

func TestScanBashAnswerCall(t *testing.T) {
	noFile := func(string) bool { return false }
	for _, c := range answerCallCases {
		if !ScanBash(c, "/w", "/w", noFile).RequestAnswer {
			t.Errorf("%q: the answer call was not seen", c)
		}
	}
	for _, c := range notAnswerCallCases {
		if ScanBash(c, "/w", "/w", noFile).RequestAnswer {
			t.Errorf("%q: read as the answer call", c)
		}
	}
}

func TestPercentDecodeLoose(t *testing.T) {
	cases := map[string]string{
		"%41":           "A",
		"%41nswer#100%": "Answer#100%",
		"%zz%41":        "%zzA",
		"%2541":         "%41",
		"%\x021":        "\x02",
		"answer%2Dkey":  "answer-key",
		"100%":          "100%",
		"%4":            "%4",
	}
	for in, want := range cases {
		if got := percentDecodeLoose(in); got != want {
			t.Errorf("percentDecodeLoose(%q) = %q, want %q", in, got, want)
		}
	}
	if !answerCallMatch("satelle.local.v1.%2541nswerService") {
		t.Error("a double-encoded escape was not decoded by the repeated passes")
	}
}

func TestBraceExpandOverflow(t *testing.T) {
	w := "{" + strings.Repeat("x,", 64) + "y}"
	words, over := braceExpand(w, 64)
	if !over || len(words) != 64 {
		t.Fatalf("65 alternatives at a cap of 64: %d words, overflow %v", len(words), over)
	}
	if got := braceWords(w); len(got) != 64 || got[0] != "x" {
		t.Fatalf("braceWords kept %d words starting %q", len(got), got[0])
	}
	if words, over := braceExpand("a{b,c}d", 64); over || !slices.Equal(words, []string{"abd", "acd"}) {
		t.Fatalf("a{b,c}d: %v %v", words, over)
	}
	if _, over := braceExpand(strings.Repeat("{a,b}", 9), answerCallBraceMax); !over {
		t.Fatal("512 words at a cap of 256 did not overflow")
	}
}

func TestLiteralJoin(t *testing.T) {
	join := func(s string) string { return quoteChars.Replace(literalJoin.ReplaceAllString(s, "")) }
	cases := map[string]string{
		`"Answer" "Service"`:    "AnswerService",
		`'Answer' + 'Service'`:  "AnswerService",
		`"Answer" . "Service"`:  "AnswerService",
		`"Answer" .. "Service"`: "AnswerService",
		`"a", "b"`:              "a, b",
		`"a" + x + "b"`:         "a + x + b",
	}
	for in, want := range cases {
		if got := join(in); got != want {
			t.Errorf("join(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestShellWordValue(t *testing.T) {
	cases := map[string]string{
		`'a'\''b'`:                            "a'b",
		`"a\"b"`:                              `a"b`,
		`a\ b`:                                "a b",
		`$'\x41'`:                             "A",
		`"$HOME/x"`:                           "$HOME/x",
		`"a\\b"`:                              `a\b`,
		`"a\qb"`:                              `a\qb`,
		`'cat ~/.satelle/'\''answer'\''-key'`: "cat ~/.satelle/'answer'-key",
	}
	for in, want := range cases {
		got := shellValueWords(tokenizeBash(in))
		if len(got) != 1 || got[0] != want {
			t.Errorf("shellValueWords(%q) = %q, want [%q]", in, got, want)
		}
	}
}
