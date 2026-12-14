---
name: satelle-judge-differs-from-performer-check
type: check
description: Fails a gate where no judge is of another model family (claude, gpt, gemini, grok) than the performer of the state the move leaves; a single judge must differ, a panel passes when one member differs, every member of a [review.select] slot tier must differ, a judge with a fallback differs only when its fallback differs too, and a session performer has no model in config and is not compared. Opt-in, deterministic, no agent; reads satelle status, satelle workflow show, agents.toml and the [review] tier panels and select slots of satelle.toml. A workflow whose file is in repos/X/workflows/ is compared against repos/X/agents.toml over the shared bindings, a part binding replacing a shared one of the same name whole. Each part's repos/X/satelle.toml [review.panels.*] and [review.select.*] tables are read with the same reader and judged as one more judge set of their gate: on every shared workflow against the shared bindings, and on X's own workflows against X's bindings in place of the shared panel of that gate.
---

# Judge differs from performer (reviewer independence)

A model shares its author's blind spots, and a smaller model of the same
family shares most of them. This check makes sure every judged gate has at
least one judge of another family than the agent that did the work it judges.

**Opt-in.** satelle does not wire it. A repo names this skill as the `skill`
of a gate with no `agent` and no `panel` (a check gate), on the transitions
it chooses, typically the one that judges a change to its workflows or agents.
It judges the configuration in the gate's working directory, so it sees the
presented change to workflows or agents. It reads nothing of the item.

**The rule.** For every transition of every workflow, for each from-state
whose performer is a dispatched agent, and for each gate of that transition
with judges (an `agent`, or a `panel`), at least one judge is of another
family than the performer. A single judge must differ. A panel passes when
one member differs. A judge whose binding names a `fallback` differs only
when that fallback is of another family than the performer too, so the slot
keeps its independence whichever binding answers; a finding lists such a
judge as `judge (family, fallback name (family))`. A check gate has no judge and is skipped. A `*` from
stands for every state that is neither terminal nor park, except a state
another transition to the same target names explicitly (that transition
wins).

**Family** is the vendor the binding's `model` names: claude, gpt, gemini,
grok. The table is `FAMILIES` at the top of the script, one `family pattern`
pair per line, matched in order against the lower-cased name. It is this
repo's configuration: edit it in the repo's copy. Two names for one model
fall in one family, so they are not taken as differing.

- A binding with no model takes its family from its command's basename
  (`claude`, `grok`, `codex`, `gemini`). A binding with a model takes its
  family from the model alone: a model that names no family is `unknown`,
  whatever its command.
- A name that matches no family is `unknown`. An unknown judge does not count
  as differing, and an unknown performer fails its gates. Both lines say to
  add the name to `FAMILIES`.

**A session performer** (`command = "session"`) has no model in config and
is not compared: its harness's model is the author, and whoever binds the
judges keeps them alt to it. The check prints one note per such state.

**Read.** `satelle status --json --session <session>` (`root`, the `.satelle` directory, and
`workflows`), `satelle workflow show <w> --json --session <session>` for each workflow, and
`agents.toml`, then `agents.local.toml` when present, read field by field
over it, so the check sees what would dispatch on this machine. The agents
reader takes only `[agents.NAME]` tables and in them only `command`,
`model` and `fallback` with a plain double-quoted value; any other form of those keys, and
any literal-quoted ('...') key or header naming agents, stops the check
(exit 2) naming the file and line. `satelle validate
--session <session>` stays the judge of the file's validity.
A workflow whose `file` (from `workflow show --json`) is in
`<root>/repos/X/workflows/` is compared against `repos/X/agents.toml` over
those shared bindings, read the same way, a part binding replacing a shared
one of the same name whole; a workflow whose file is in `<root>/workflows/`
reads the shared bindings alone, whatever its name, and a file anywhere else
stops the check (exit 2).
The `[review.panels.*]` and `[review.select.*]` tables of `satelle.toml` are read too, and those of
each part's `repos/X/satelle.toml` with the same reader (see Tier panels).
A part's `satelle.toml` that is a symbolic link or not a regular file stops
the check (exit 2); a directory under `repos/` whose name is not a valid
repository name is skipped with a note, as satelle loads no part from it.

**Tier panels.** A `[review.panels.GATE]` table in satelle.toml replaces
that gate's judges with the panel of the item's tier. Each tier's panel is
judged like the gate's own judges, as one more judge set of that gate, and a
finding names the tier. A gate that runs a check skill in a workflow
dispatches no judge there, so its tier panels are not judged in that workflow. The reader takes each tier as `tier = ["agent", ...]`
on one line of plain double-quoted names; any other form in a
`[review.panels.GATE]` table stops the check (exit 2) naming the file and line.

**Select slots.** A `[review.select.GATE]` table is read with the same
reader, one `tier = ["agent", ...]` line per tier, and judged wherever a tier
panel of that gate would be. A slot tier dispatches one judge, `slot[0]` by
default and any member `--prefer-judge` names, so any member may judge alone:
a slot tier passes only when **every** member is of another family than the
performer (and, for a member with a `fallback`, its fallback too). Its
finding names only the members that are not, under
`gate GATE (tier T, select)` or `gate GATE (part X, tier T, select)`. A
part's gate replaces the shared gate whole, whether either is a panel or a
slot.
A part's `[review.panels.GATE]` judges only that repository's stories, which
reach the gate on its own workflows and on the shared ones. So on every
shared workflow each part's tier panels of the gate are judged against the
shared bindings, the catalog a shared workflow dispatches from, besides the
shared panels; on X's own workflows X's tier panels of a gate it names are
judged against X's bindings in place of the shared ones, and the shared
panels of the gates it does not name stay. A part's panel is never judged on
another part's workflows. Its finding names the part:
`gate GATE (part X, tier T)`. This follows the kernel's merge rule (a part's
gate replaces the shared gate with all its tiers); a change to that rule
changes this check in the same delivery.

**Exit codes:** 0 every judged gate has a judge of another family; 1 a
finding, one line per gate and from-state; 2 the configuration could not be
read (or jq or awk is missing).

```check
#!/usr/bin/env bash
set -uo pipefail

FAMILIES='claude claude|opus|sonnet|haiku|fable|mythos
gpt gpt|codex|(^|[^a-z])o[0-9]
gemini gemini
grok grok'

for tool in jq awk satelle; do
  command -v "$tool" >/dev/null 2>&1 || { echo "$tool is not installed, so the bindings cannot be compared"; exit 2; }
done

if ! status=$(satelle status --json </dev/null 2>&1); then
  echo "the repo's status could not be read: $status"
  exit 2
fi
root=$(printf '%s' "$status" | jq -r '.root // empty' 2>/dev/null)
if [ -z "$root" ]; then
  echo "the repo's status names no root"
  exit 2
fi
workflows=$(printf '%s' "$status" | jq -r '(.workflows // [])[]' 2>/dev/null) || { echo "the repo's status has no workflows list"; exit 2; }

if ! rdir=$(cd "$root" 2>/dev/null && pwd -P); then
  echo "the repo's root $root could not be resolved"
  exit 2
fi
sdir=""
if [ -d "$root/workflows" ]; then
  sdir=$(cd "$root/workflows" 2>/dev/null && pwd -P) || { echo "$root/workflows could not be resolved"; exit 2; }
fi
if [ -L "$root/workflows" ]; then
  echo "$root/workflows is a symbolic link; a shared workflow cannot be told from a part's"
  exit 2
fi
if [ -n "$sdir" ] && { [ "$sdir" = "$rdir/repos" ] || [ "${sdir#"$rdir/repos/"}" != "$sdir" ]; }; then
  echo "$root/workflows resolves to $sdir, under $root/repos/; a shared workflow cannot be told from a part's"
  exit 2
fi
if [ -L "$root/repos" ]; then
  echo "$root/repos is a symbolic link; a shared workflow cannot be told from a part's"
  exit 2
fi
if [ -d "$root/repos" ]; then
  for d in "$root/repos"/*; do
    for l in "$d" "$d/workflows"; do
      if [ -L "$l" ]; then
        echo "$l is a symbolic link; a shared workflow cannot be told from a part's"
        exit 2
      fi
    done
  done
fi

wnames=()
wshows=()
parts=""
for w in $workflows; do
  if ! show=$(satelle workflow show "$w" --json </dev/null 2>&1); then
    echo "workflow $w: it could not be shown: $show"
    exit 2
  fi
  if ! printf '%s' "$show" | jq -e '(.states | type == "object") and (.transitions | type == "array") and (.file | type == "string")' >/dev/null 2>&1; then
    echo "workflow $w: unexpected shape from workflow show --json (want .states object, .transitions array and .file string)"
    exit 2
  fi
  file=$(printf '%s' "$show" | jq -r '.file')
  if ! fdir=$(cd "$(dirname -- "$file")" 2>/dev/null && pwd -P); then
    echo "workflow $w: the directory of its file $file could not be resolved"
    exit 2
  fi
  part=""
  x=${fdir#"$rdir/repos/"}
  if [ -n "$sdir" ] && [ "$fdir" = "$sdir" ]; then
    part=""
  elif [ "$x" != "$fdir" ] && [ "${x%/workflows}" != "$x" ] && [[ "${x%/workflows}" =~ ^[a-z0-9][a-z0-9._-]*$ ]]; then
    part=${x%/workflows}
  else
    echo "workflow $w: file $file is in neither $root/workflows/ nor $root/repos/<repo>/workflows/"
    exit 2
  fi
  show=$(printf '%s' "$show" | jq -c --arg p "$part" '.part = $p')
  if [ -n "$part" ]; then
    parts="$parts$part
"
  fi
  wnames+=("$w")
  wshows+=("$show")
done

if [ ! -f "$root/agents.toml" ]; then
  echo "$root/agents.toml does not exist"
  exit 2
fi
files=("$root/agents.toml")
srcs=("-")
if [ -f "$root/agents.local.toml" ]; then
  files+=("$root/agents.local.toml")
  srcs+=("@local")
fi
for part in $(printf '%s' "$parts" | sort -u); do
  f="$root/repos/$part/agents.toml"
  if [ -L "$f" ]; then
    echo "$f is a symbolic link; a part's agents.toml is read only as a regular file"
    exit 2
  fi
  if [ -e "$f" ] && [ ! -f "$f" ]; then
    echo "$f is not a regular file"
    exit 2
  fi
  if [ -f "$f" ]; then
    files+=("$f")
    srcs+=("$part")
  fi
done

rows=""
for ((i = 0; i < ${#files[@]}; i++)); do
  out=$(awk -v q="'" -v src="${srcs[$i]}" '
  function bad(why) { printf "%s:%d: %s; this check reads only [agents.NAME] tables with command, model and fallback as plain double-quoted strings\n", FILENAME, FNR, why; failed = 1; exit 2 }
  {
    line = $0
    sub(/^[ \t]+/, "", line)
    sub(/[ \t\r]+$/, "", line)
    if (line == "" || substr(line, 1, 1) == "#") next
    if (substr(line, 1, 1) == "[") {
      hdr = line
      sub(/[ \t]*#.*$/, "", hdr)
      if (hdr ~ /^\[[ \t]*agents[ \t]*\.[ \t]*[A-Za-z0-9_-]+[ \t]*\]$/) {
        name = hdr
        sub(/^\[[ \t]*agents[ \t]*\.[ \t]*/, "", name)
        sub(/[ \t]*\]$/, "", name)
        table = name
      } else if (hdr ~ /^\[[ \t]*agents[ \t]*\.[ \t]*"[^"\\]+"[ \t]*\]$/) {
        name = hdr
        sub(/^\[[ \t]*agents[ \t]*\.[ \t]*"/, "", name)
        sub(/"[ \t]*\]$/, "", name)
        table = name
      } else if (hdr ~ /^\[+[ \t]*"?agents/ || (index(hdr, q) > 0 && hdr ~ /agents/)) {
        bad("cannot read the table header " hdr)
      } else {
        table = ""
      }
      next
    }
    if (table == "" && line ~ /^"?agents"?[ \t]*[.=]/) bad("cannot read a dotted or inline agents key")
    if (table == "" && substr(line, 1, 1) == q && line ~ /agents/) bad("cannot read a literal-quoted agents key")
    if (table == "") next
    if (line ~ /^"?(command|model|fallback)"?[ \t]*\./) bad("cannot read a dotted key")
    if (substr(line, 1, 1) == q) bad("cannot read a literal-quoted key")
    if (line !~ /^"?(command|model|fallback)"?[ \t]*=/) next
    key = line
    sub(/[ \t]*=.*$/, "", key)
    gsub(/"/, "", key)
    val = line
    sub(/^[^=]*=[ \t]*/, "", val)
    if (val !~ /^"[^"\\]*"[ \t]*(#.*)?$/) bad("cannot read the " key " value " val)
    sub(/^"/, "", val)
    sub(/"[ \t]*(#.*)?$/, "", val)
    printf "%s\t%s\t%s\t%s\n", src, table, key, val
  }
' "${files[$i]}")
  if [ $? -ne 0 ]; then
    printf '%s\n' "$out" | grep -v "$(printf '\t')"
    exit 2
  fi
  [ -n "$out" ] && rows="$rows$out
"
done

cat=$(printf '%s' "$rows" | jq -Rn --arg fam "$FAMILIES" '
  ($fam | split("\n") | map(select(length > 0) | capture("^(?<f>[^ ]+) +(?<p>.+)$"))) as $table
  | def family($s): ($s | ascii_downcase) as $n
      | ([$table[] | . as $e | select($n | test($e.p)) | .f] | first) // "";
    def finish: with_entries(
      .value |= (
        (.command // "") as $c
        | (.model // "") as $m
        | ($c | split(" ") | map(select(length > 0)) | (.[0] // "") | split("/") | last | ascii_downcase | sub("\\.exe$"; "")) as $bin
        | {command: $c, model: $m, fallback: (.fallback // ""), session: ($bin == "session"),
           family: ((if $m != "" then family($m) else family($bin) end) | if . != "" then . else "unknown" end)}
      ));
  reduce (inputs | select(length > 0) | split("\t")) as $r ({shared: {}, local: {}, parts: {}};
    if $r[0] == "-" then .shared[$r[1]][$r[2]] = $r[3]
    elif $r[0] == "@local" then .local[$r[1]][$r[2]] = $r[3]
    else .parts[$r[0]][$r[1]][$r[2]] = $r[3] end)
  | .local as $l
  | .shared |= reduce ($l | to_entries[]) as $e (.; .[$e.key] = ((.[$e.key] // {}) + $e.value))
  | .parts |= map_values(with_entries(.value = (.value + ($l[.key] // {}))))
  | del(.local)
  | .shared |= finish
  | .parts |= map_values(finish)
') || { echo "could not build the bindings from ${files[*]}"; exit 2; }

read_panels() {
  awk -v q="'" -v src="$2" '
    function bad(why) { printf "%s:%d: %s; this check reads [review.panels.GATE] or [review.select.GATE] tables only as tier = [\"agent\", ...] on one line\n", FILENAME, FNR, why; exit 2 }
    {
      line = $0
      sub(/^[ \t]+/, "", line)
      sub(/[ \t\r]+$/, "", line)
      if (line == "" || substr(line, 1, 1) == "#") next
      if (substr(line, 1, 1) == "[") {
        hdr = line
        sub(/[ \t]*#.*$/, "", hdr)
        gate = ""
        kind = ""
        inreview = 0
        if (hdr ~ /^\[[ \t]*review[ \t]*\.[ \t]*(panels|select)[ \t]*\.[ \t]*[A-Za-z0-9_-]+[ \t]*\]$/) {
          gate = hdr
          sub(/^\[[ \t]*review[ \t]*\.[ \t]*/, "", gate)
          kind = gate
          sub(/[ \t]*\..*$/, "", kind)
          sub(/^(panels|select)[ \t]*\.[ \t]*/, "", gate)
          sub(/[ \t]*\]$/, "", gate)
        } else if (hdr ~ /^\[[ \t]*review[ \t]*\]$/) {
          inreview = 1
        } else if (hdr ~ /^\[+[ \t]*"?review/ || (index(hdr, q) > 0 && hdr ~ /review/)) {
          bad("cannot read the table header " hdr)
        }
        next
      }
      if (inreview) {
        if (line ~ /^"?(panels|select)"?[ \t]*[.=]/) bad("cannot read a dotted or inline panels or select key")
        if (substr(line, 1, 1) == q) bad("cannot read a literal-quoted key")
        next
      }
      if (gate == "") {
        if (line ~ /^"?review"?[ \t]*[.=]/) bad("cannot read a dotted or inline review key")
        if (substr(line, 1, 1) == q && line ~ /review/) bad("cannot read a literal-quoted review key")
        next
      }
      if (line !~ /^[A-Za-z0-9_-]+[ \t]*=[ \t]*\[[^]]*\][ \t]*(#.*)?$/) bad("cannot read the line " line)
      tier = line
      sub(/[ \t]*=.*$/, "", tier)
      list = line
      sub(/^[^[]*\[/, "", list)
      sub(/\][^]]*$/, "", list)
      n = split(list, parts, ",")
      for (i = 1; i <= n; i++) {
        a = parts[i]
        gsub(/^[ \t]+|[ \t]+$/, "", a)
        if (a == "") continue
        if (a !~ /^"[^"\\]*"$/) bad("cannot read the panel member " a)
        gsub(/"/, "", a)
        printf "%s\t%s\t%s\t%s\t%s\n", src, gate, tier, a, kind
      }
    }
  ' "$1"
}

review=""
pfiles=()
psrcs=()
if [ -f "$root/satelle.toml" ]; then
  pfiles+=("$root/satelle.toml")
  psrcs+=("-")
fi
if [ -d "$root/repos" ]; then
  for d in "$root/repos"/*; do
    f="$d/satelle.toml"
    [ -e "$f" ] || [ -L "$f" ] || continue
    x=${d##*/}
    if ! [[ "$x" =~ ^[a-z0-9][a-z0-9._-]*$ ]]; then
      echo "repos/$x: skipped: not a valid repository name, so satelle loads no part from it"
      continue
    fi
    if [ -L "$f" ]; then
      echo "$f is a symbolic link; a part's satelle.toml is read only as a regular file"
      exit 2
    fi
    if [ ! -f "$f" ]; then
      echo "$f is not a regular file"
      exit 2
    fi
    pfiles+=("$f")
    psrcs+=("$x")
  done
fi
for ((i = 0; i < ${#pfiles[@]}; i++)); do
  out=$(read_panels "${pfiles[$i]}" "${psrcs[$i]}")
  if [ $? -ne 0 ]; then
    printf '%s\n' "$out" | grep -v "$(printf '\t')"
    exit 2
  fi
  [ -n "$out" ] && review="$review$out
"
done
panels=$(printf '%s' "$review" | jq -Rn 'reduce (inputs | select(length > 0) | split("\t")) as $r ({shared: {}, parts: {}};
  (if $r[0] == "-" then ["shared", $r[1], $r[2]] else ["parts", $r[0], $r[1], $r[2]] end) as $at
  | setpath($at; {kind: $r[4], js: ((getpath($at).js // []) + [$r[3]])}))') || { echo "could not build the [review] tier panels and slots from ${pfiles[*]}"; exit 2; }

nl='
'
tab=$(printf '\t')
findings=0
notes=
nw=0
nt=0
ng=0
for ((i = 0; i < ${#wnames[@]}; i++)); do
  w=${wnames[$i]}
  show=${wshows[$i]}
  out=$(printf '%s' "$show" | jq -r --arg w "$w" --argjson cat "$cat" --argjson panels "$panels" '
    . as $wf
    | (if $wf.part != "" then reduce (($cat.parts[$wf.part] // {}) | to_entries[]) as $e ($cat.shared; .[$e.key] = $e.value) else $cat.shared end) as $agents
    | ($wf.states) as $S
    | ($wf.transitions) as $T
    | def judges($g): ($wf.gates[$g] // {}) as $gate
        | if (($gate.Panel // []) | length) > 0 then $gate.Panel
          elif ($gate.Agent // "") != "" then [$gate.Agent]
          else [] end;
      def explicit($to): [$T[] | select(.To == $to) | (.From // [])[] | select(. != "*")];
      def firstwild($to): ([$T | to_entries[] | select(.value.To == $to and ((.value.From // []) | index("*"))) | .key] | first);
      def tiers($p; $x): ($p // {}) | to_entries[] | {part: $x, tier: .key, kind: .value.kind, js: .value.js};
      def describe($b): if ($b.model // "") != "" then "model \($b.model)" else "no model, command \($b.command // "")" end;
      [ $T | to_entries[] | .key as $i | .value as $t
        | ($t.From // [])[] as $f
        | (if $f == "*" then
             (if firstwild($t.To) == $i then
                ($S | to_entries[] | select((.value.Terminal | not) and (.value.Park | not)) | .key)
                | select(. as $s | explicit($t.To) | index($s) | not)
              else empty end)
           else $f end) as $from
        | ($S[$from].Performer) as $p
        | select($p != null and ($p.Agent // "") != "" and ($p.Operator // "") == "")
        | ($agents[$p.Agent] // {command: "", model: "", session: false, family: "unknown"}) as $pb
        | [ ($t.Groups // [])[] | (.Gates // [])[] ] | unique[] as $g
        | ([{part: "", tier: "", kind: "", js: judges($g)}]
           + (if (judges($g) | length) > 0 then
                (if $wf.part == "" then
                   [tiers($panels.shared[$g]; "")]
                   + [$panels.parts | to_entries[] | .key as $x | select(.value[$g] != null) | tiers(.value[$g]; $x)]
                 elif $panels.parts[$wf.part][$g] != null then [tiers($panels.parts[$wf.part][$g]; $wf.part)]
                 else [tiers($panels.shared[$g]; "")] end)
              else [] end))[] as $set
        | select(($set.js | length) > 0)
        | $set.js as $js
        | (if $set.kind == "select" then ", select" else "" end) as $sk
        | (if $set.tier == "" then "gate \($g)" elif $set.part == "" then "gate \($g) (tier \($set.tier)\($sk))" else "gate \($g) (part \($set.part), tier \($set.tier)\($sk))" end) as $gl
        | if $pb.session then
            {kind: "note", text: "workflow \($w): state \($from): performer \($p.Agent) is the session: it has no model in config and is not compared"}
          elif $pb.family == "unknown" then
            {kind: "find", text: "workflow \($w): \($from) -> \($t.To): \($gl): performer \($p.Agent) (\(describe($pb))) names no known family; add it to FAMILIES"}
          else
            ([ $js[] | . as $j | ($agents[$j].fallback // "") as $fb
               | {j: $j, f: ($agents[$j].family // "unknown"), fb: $fb, ff: (if $fb == "" then "" else ($agents[$fb].family // "unknown") end)} ]) as $jfs
            | def differs($x): $x != "unknown" and $x != $pb.family;
              def independent: differs(.f) and (.fb == "" or differs(.ff));
              def named($l): ([ $l[] | "\(.j) (\(.f)\(if .fb != "" then ", fallback \(.fb) (\(.ff))" else "" end))" ] | join(", "))
                + (if any($l[]; .f == "unknown" or .ff == "unknown") then "; add an unknown name to FAMILIES" else "" end);
              if $set.kind == "select" then
                [ $jfs[] | select(independent | not) ] as $bad
                | if ($bad | length) == 0 then {kind: "pass"}
                  else {kind: "find", text: "workflow \($w): \($from) -> \($t.To): \($gl): slot member(s) not of another model family than performer \($p.Agent) (\($pb.family), \(describe($pb))): \(named($bad))"}
                  end
              elif any($jfs[]; independent) then {kind: "pass"}
              else {kind: "find", text: "workflow \($w): \($from) -> \($t.To): \($gl): no judge is of another model family than performer \($p.Agent) (\($pb.family), \(describe($pb))): \(named($jfs))"}
              end
          end
      ] as $rows
      | ($rows | map(select(.kind == "note") | .text) | unique[] | "NOTE\t" + .),
        ($rows[] | select(.kind == "find") | "FIND\t" + .text),
        "COUNT\t\($T | length)\t\([$rows[] | select(.kind != "note")] | length)"
  ') || { echo "workflow $w: could not walk its transitions"; exit 2; }
  nw=$((nw + 1))
  while IFS= read -r line; do
    case $line in
      NOTE*) notes="$notes${line#NOTE?}$nl" ;;
      FIND*) echo "${line#FIND?}"; findings=$((findings + 1)) ;;
      COUNT*)
        IFS="$tab" read -r _ t g <<< "$line"
        nt=$((nt + t))
        ng=$((ng + g))
        ;;
    esac
  done <<< "$out$nl"
done

if [ "$findings" -gt 0 ]; then
  echo "$findings gate(s) have no judge of another model family than their from-state performer"
  printf '%s' "$notes"
  exit 1
fi
echo "every judged gate has a judge of another model family than its from-state performer ($nw workflows, $nt transitions, $ng gates compared)"
printf '%s' "$notes"
exit 0
```