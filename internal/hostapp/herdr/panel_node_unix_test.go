//go:build unix

package herdr

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const panelKit = `export class View {}
export function el() {
  const node = { id: null, kids: [] };
  const add = (c) => node.kids.push(c && c.__node ? c.__node : c);
  const p = new Proxy(function () {}, {
    get(_, k) {
      if (k === "__node") return node;
      if (k === "then") return undefined;
      if (k === "id") return (v) => { node.id = v; return p; };
      if (k === "bg") return () => { node.bg = true; return p; };
      if (k === "text_color") return (v) => { node.color = v; return p; };
      if (k === "border_l") return (v) => { node.borderL = v; return p; };
      if (k === "border_color") return (v) => { node.borderColor = v; return p; };
      if (k === "child") return (c) => { add(c); return p; };
      if (k === "children") return (cs) => { for (const c of cs ?? []) add(c); return p; };
      if (k === "when") return (c, f) => (c ? f(p) : p);
      if (k === "on_click") return (f) => { node.click = f; return p; };
      return () => p;
    },
  });
  return p;
}
export const div = () => el();
`

const panelBase = `import { el } from "./gpui-kit.mjs";
export const v_flex = () => el();
export const h_flex = () => el();
export const InputState = {
  new: () => {
    let value = "";
    const on = {};
    return {
      on(ev, fn) { on[ev] = fn; },
      value: () => value,
      set_value(v) { value = v; },
      __type(v, cx) { value = v; on.change?.({}, cx); },
    };
  },
};
export const Input = { new: () => el() };
export const Scrollbar = { vertical: () => el() };
export const TextView = { markdown: (_id, md) => el().child(md) };
`

const panelHerdr = `import { execFile } from "node:child_process";
export const spaces = () => globalThis.__spaces ?? [];
export const panes = () => [];
export const focused = () => null;
const watch = process.env.PANEL_WATCH || undefined;
export const props = () => ({ folder: process.env.PANEL_FOLDER, story: process.env.PANEL_STORY || undefined, watch: watch && watch.startsWith("[") ? JSON.parse(watch) : watch,
  board: process.env.PANEL_BOARD === "1", toolbar: process.env.PANEL_TOOLBAR === "1" });
export const checking = () => false;
export const shared = (k) => (globalThis.__shared ??= {})[k];
export const setShared = (k, v) => { (globalThis.__shared ??= {})[k] = v; };
export const theme = () => new Proxy({}, { get: (_, k) => k });
export const run = (cmd, args) => { (globalThis.__runs ??= []).push({ cmd, id: args?.id }); };
export const watchFolder = (dir) => { (globalThis.__watched ??= []).push(dir); return Promise.reject(new Error("stub: no folder watch")); };
export function exec(cmd, args, opts) {
  return new Promise((resolve) => {
    execFile(cmd, args, { cwd: opts?.cwd }, (err, stdout, stderr) => {
      if (err && err.code === "ENOENT") return resolve({ code: 127, stdout: "", stderr: cmd + ": not found" });
      resolve({ code: err ? (typeof err.code === "number" ? err.code : 1) : 0, stdout, stderr });
    });
  });
}
`

const panelStorage = `export const local = {};
export const scopedStorage = (scope) => ({
  getItem: (k) => (local[scope] ??= {})[k] ?? null,
  setItem: (k, v) => { (local[scope] ??= {})[k] = String(v); },
});
`

const panelDriver = `import Satelle from "./main.mjs";
import { local } from "./storage.mjs";
import fs from "node:fs";
const storeFile = process.env.STORE_FILE;
const store = storeFile && fs.existsSync(storeFile) ? JSON.parse(fs.readFileSync(storeFile, "utf8")) : JSON.parse(process.env.STORE_SEED || "{}");
globalThis.__shared = store;
const put = (k, v) => { store[k] = v; };
const pending = new Set(), intervals = [], timers = [];
const cx = {
  spawn(fn) { const p = Promise.resolve().then(() => fn(cx)); pending.add(p); p.finally(() => pending.delete(p)).catch(() => {}); return p; },
  notify() {}, stop_propagation() {}, write_to_clipboard(v) { (globalThis.__clip ??= []).push(v); },
  timer: { every(ms, fn) { intervals.push(ms); timers.push({ ms, fn }); }, after() {} },
  focus_handle: () => ({ focus() {} }),
};
const settle = async () => { while (pending.size) await Promise.allSettled([...pending]); };
const text = (n) => typeof n === "string" ? n : n && n.kids ? n.kids.map(text).join("") : "";
const find = (n, pred, out = []) => { if (n && n.kids) { if (pred(n)) out.push(n); for (const k of n.kids) find(k, pred, out); } return out; };
const counted = (root, prefix) => find(root, (n) => typeof n.id === "string" && n.id.startsWith(prefix)).map((n) => ({ id: n.id, text: text(n),
  counts: n.kids.filter((k) => k && k.kids && /^\(\d+\)$/.test(text(k))).map((k) => ({ text: text(k), color: k.color })) }));
const tick = async (ms) => { for (const t of timers) if (t.ms === ms) t.fn(cx); await settle(); };
const click = async (view, id) => {
  const hit = find(view.render(cx).__node, (n) => n.id === id);
  if (hit.length !== 1 || !hit[0].click) throw new Error("no " + id + " to click");
  hit[0].click({}, cx);
  await settle();
};
const snap = (view, label) => {
  const root = view.render(cx).__node;
  const footer = find(root, (n) => n.id === "satelle-footer");
  return {
    view: label ?? "",
    root: root.id,
    mode: view.mode,
    phases: find(root, (n) => typeof n.id === "string" && n.id.startsWith("phase-") && !n.id.startsWith("phase-count-")).map((n) => ({ id: n.id, selected: Boolean(n.bg),
      count: find(n, (k) => k.id === "phase-count-" + n.id.slice("phase-".length)).map(text).join(""),
      countColor: find(n, (k) => k.id === "phase-count-" + n.id.slice("phase-".length)).map((k) => k.color).join("") })),
    footer: footer.length === 1 ? text(footer[0]) : null,
    footers: footer.length,
    stories: find(root, (n) => typeof n.id === "string" && n.id.startsWith("story-")).map((n) => ({ id: n.id, text: text(n) })),
    nested: Object.fromEntries(find(root, (n) => typeof n.id === "string" && n.id.startsWith("children-"))
      .map((n) => [n.id, find(n, (k) => typeof k.id === "string" && k.id.startsWith("story-")).map((k) => k.id).join(",")])),
    rails: Object.fromEntries(find(root, (n) => typeof n.id === "string" && n.id.startsWith("children-"))
      .map((n) => [n.id, { borderL: n.borderL ?? null, borderColor: n.borderColor ?? null }])),
    kids: find(root, (n) => typeof n.id === "string" && n.id.startsWith("kid-")).map((n) => ({ id: n.id, text: text(n) })),
    list: find(root, (n) => n.id === "satelle-list").map(text).join(""),
    columns: find(root, (n) => typeof n.id === "string" && n.id.startsWith("column-")).map((n) => ({ id: n.id, text: text(n),
      cards: find(n, (k) => typeof k.id === "string" && k.id.startsWith("card-")).map((k) => ({ id: k.id, text: text(k) })) })),
    cards: find(root, (n) => typeof n.id === "string" && n.id.startsWith("card-")).length,
    chip: find(root, (n) => typeof n.id === "string" && n.id.startsWith("mode-") && n.bg).map((n) => n.id).join(","),
    filter: view.input.value(),
    filterBoxes: find(root, (n) => n.id === "satelle-filter").length,
    switches: find(root, (n) => typeof n.id === "string" && n.id.startsWith("mode-")).length,
    clear: find(root, (n) => n.id === "satelle-filter-clear").map(text),
    detail: find(root, (n) => n.id === "satelle-detail").map(text)[0] ?? null,
    details: find(root, (n) => n.id === "satelle-detail").length,
    state: find(root, (n) => n.id === "detail-state").map(text).join(""),
    lists: find(root, (n) => n.id === "satelle-list").length,
    attachments: find(root, (n) => typeof n.id === "string" && n.id.startsWith("attachment-")).map((n) => n.id),
    events: find(root, (n) => typeof n.id === "string" && n.id.startsWith("event-")).map((n) => ({ id: n.id, text: text(n) })),
    clipboard: [...(globalThis.__clip ?? [])],
    copyLabels: find(root, (n) => typeof n.id === "string" && n.id.startsWith("copy-")).map((n) => ({ id: n.id, text: text(n) })),
    steps: counted(root, "step-"),
    gates: counted(root, "gate-"),
    store: { ...store },
    local: JSON.parse(JSON.stringify(local)),
  };
};
const rendered = async (...views) => {
  for (const v of views) v.render(cx);
  await settle();
};
const enter = async (view, id, ...more) => {
  globalThis.__spaces = ["s1", "s2", "s3"].map((s) => ({ id: s, active: s === id, tabs: [] }));
  await rendered(view, ...more);
};
const scenarios = {
  async spaces(view) {
    view.input.__type("epic:remotes", cx);
    out.snaps.push(snap(view));
    await enter(view, "s2");
    out.snaps.push(snap(view));
    view.setMode("all", cx);
    await settle();
    await enter(view, "s1");
    out.snaps.push(snap(view));
    await enter(view, "s2");
    out.snaps.push(snap(view));
    await enter(view, "s1");
    out.snaps.push(snap(view));
    await enter(view, "s3");
    out.snaps.push(snap(view));
  },
  async clear(view) {
    view.setMode("all", cx);
    await settle();
    out.snaps.push(snap(view));
    view.input.__type("epic:remotes", cx);
    out.snaps.push(snap(view));
    await click(view, "satelle-filter-clear");
    out.snaps.push(snap(view));
  },
  async "all-mode"(view) {
    view.setMode("all", cx);
    await settle();
    out.snaps.push(snap(view));
  },
  async "restart-set"(view) {
    view.setMode("all", cx);
    view.input.__type("epic:remotes", cx);
    out.snaps.push(snap(view));
  },
  async toolbar(view) {
    put("mode:s1", "all");
    await rendered(view);
    out.snaps.push(snap(view));
    for (const words of ["epic:remotes", "sto_b", "build story", "in_progress"]) {
      put("filter:s1", words);
      await rendered(view);
      out.snaps.push(snap(view));
    }
  },
  async "list-controls"(view) {
    for (const words of ["sto_ep", "build", "plan", "epic:remotes"]) {
      view.input.__type(words, cx);
      out.snaps.push(snap(view));
    }
    view.input.__type("", cx);
    await click(view, "mode-all");
    out.snaps.push(snap(view));
  },
  async "pick-build"(view) {
    await click(view, "phase-build");
    out.snaps.push(snap(view));
  },
  async "open-back"(view) {
    view.input.__type("sto_", cx);
    view.setMode("all", cx);
    await settle();
    out.snaps.push(snap(view));
    await click(view, "story-sto_b");
    out.snaps.push(snap(view));
    await click(view, "detail-back");
    out.snaps.push(snap(view));
  },
  async copy(view) {
    await click(view, "copy-sto_b");
    out.snaps.push(snap(view));
    await click(view, "story-sto_b");
    out.snaps.push(snap(view));
  },
  async "detail-refresh"(view) {
    await click(view, "story-sto_b");
    out.snaps.push(snap(view));
    fs.writeFileSync(process.env.FAKE_STORY, process.env.NEXT_STORY);
    fs.writeFileSync(process.env.FAKE_LEDGER, process.env.NEXT_LEDGER);
    await tick(20000);
    out.snaps.push(snap(view));
  },
  async follow(view) {
    put("phase:s1", "design");
    out.snaps.push(snap(view));
    put("mode:s1", "all");
    await rendered(view);
    out.snaps.push(snap(view));
  },
  async pair(_view, { toolbar, board }) {
    const both = async () => { await rendered(toolbar, board); out.snaps.push(snap(toolbar, "toolbar"), snap(board, "board")); };
    board.input.__type("epic:remotes", cx);
    await both();
    board.input.__type("", cx);
    await click(board, "mode-all");
    await both();
    await click(board, "mode-active");
    await both();
    await click(toolbar, "phase-build");
    out.snaps.push(snap(board, "board"), snap(toolbar, "toolbar"));
    await click(toolbar, "phase-build");
    out.snaps.push(snap(board, "board"), snap(toolbar, "toolbar"));
    await click(toolbar, "phase-build");
    board.input.__type("sto_b", cx);
    await enter(toolbar, "s2", board);
    out.snaps.push(snap(toolbar, "toolbar"), snap(board, "board"));
    await click(board, "mode-all");
    await rendered(toolbar);
    await enter(toolbar, "s1", board);
    out.snaps.push(snap(toolbar, "toolbar"), snap(board, "board"));
  },
};
const out = { snaps: [], intervals, threw: false, sameView: false };
try {
  if (process.env.SCENARIO) globalThis.__spaces = [{ id: "s1", active: true, tabs: [] }, { id: "s2", active: false, tabs: [] }];
  const views = {};
  for (const copy of (process.env.COPIES || "").split(",").filter(Boolean)) {
    const { default: Copy } = await import("./main-" + copy + ".mjs");
    views[copy] = new Copy();
    views[copy].init({}, cx);
  }
  const view = new Satelle();
  view.init({}, cx);
  await settle();
  out.runs = globalThis.__runs ?? [];
  if (process.env.PANEL_WATCH) throw "watcher";
  out.snaps.push(snap(view));
  if (process.env.NEXT_VERSION) {
    fs.writeFileSync(process.env.FAKE_VERSION_FILE, process.env.NEXT_VERSION + "\n");
    const before = view;
    view.refresh(cx);
    await settle();
    out.snaps.push(snap(view));
    out.sameView = before === view;
  }
  await scenarios[process.env.SCENARIO]?.(view, views);
  if (storeFile) fs.writeFileSync(storeFile, JSON.stringify(store));
} catch (e) {
  if (e !== "watcher") { out.threw = true; out.error = String(e && e.stack || e); }
}
out.watched = globalThis.__watched ?? [];
console.log(JSON.stringify(out));
`

const fakeSatelle = `#!/bin/sh
PATH=/usr/bin:/bin
if [ -n "$FAKE_LOG" ]; then echo "$*" >> "$FAKE_LOG"; fi
case "$1" in
version)
  if [ "${FAKE_VERSION_CODE:-0}" != 0 ]; then echo "satelle: version broke" >&2; exit "$FAKE_VERSION_CODE"; fi
  cat "$FAKE_VERSION_FILE"; exit 0 ;;
story)
  if [ "$2" = route ]; then cat "$FAKE_ROUTE"; exit 0; fi
  if [ "$2" = get ]; then cat "$FAKE_STORY"; exit 0; fi
  if [ "$2" = board ]; then cat "$FAKE_BOARD"; exit 0; fi
  for a in "$@"; do if [ "$a" = --parent ]; then cat "$FAKE_CHILDREN"; exit 0; fi; done
  cat "$FAKE_STORIES"; exit 0 ;;
ledger) cat "$FAKE_LEDGER"; exit 0 ;;
runtime)
  if [ "$2" = path ]; then echo "$FAKE_RUNTIME"; exit "${FAKE_RUNTIME_CODE:-0}"; fi
  exit 1 ;;
*) exit 1 ;;
esac
`

type panelSnap struct {
	View    string       `json:"view"`
	Root    string       `json:"root"`
	Mode    string       `json:"mode"`
	Phases  []panelPhase `json:"phases"`
	Footer  *string      `json:"footer"`
	Footers int          `json:"footers"`
	Stories []struct {
		ID   string `json:"id"`
		Text string `json:"text"`
	} `json:"stories"`
	Kids []struct {
		ID   string `json:"id"`
		Text string `json:"text"`
	} `json:"kids"`
	Columns     []panelColumn                `json:"columns"`
	Cards       int                          `json:"cards"`
	Nested      map[string]string            `json:"nested"`
	Rails       map[string]panelRail         `json:"rails"`
	List        string                       `json:"list"`
	Chip        string                       `json:"chip"`
	Filter      string                       `json:"filter"`
	FilterBoxes int                          `json:"filterBoxes"`
	Switches    int                          `json:"switches"`
	Clear       []string                     `json:"clear"`
	Store       map[string]string            `json:"store"`
	Local       map[string]map[string]string `json:"local"`
	Steps       []panelStep                  `json:"steps"`
	Gates       []panelStep                  `json:"gates"`
	Detail      *string                      `json:"detail"`
	Details     int                          `json:"details"`
	State       string                       `json:"state"`
	Lists       int                          `json:"lists"`
	Attachments []string                     `json:"attachments"`
	Events      []panelText                  `json:"events"`
	Clipboard   []string                     `json:"clipboard"`
	CopyLabels  []panelText                  `json:"copyLabels"`
}

type panelText struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

type panelPhase struct {
	ID         string `json:"id"`
	Count      string `json:"count"`
	CountColor string `json:"countColor"`
	Selected   bool   `json:"selected"`
}

type panelColumn struct {
	ID    string `json:"id"`
	Text  string `json:"text"`
	Cards []struct {
		ID   string `json:"id"`
		Text string `json:"text"`
	} `json:"cards"`
}

type panelRail struct {
	BorderL     *int    `json:"borderL"`
	BorderColor *string `json:"borderColor"`
}

type panelStep struct {
	ID     string `json:"id"`
	Text   string `json:"text"`
	Counts []struct {
		Text  string `json:"text"`
		Color string `json:"color"`
	} `json:"counts"`
}

type panelRun struct {
	Snaps     []panelSnap `json:"snaps"`
	Intervals []int       `json:"intervals"`
	Threw     bool        `json:"threw"`
	Error     string      `json:"error"`
	SameView  bool        `json:"sameView"`
	Runs      []panelCall `json:"runs"`
	Watched   []string    `json:"watched"`
	Calls     []string    `json:"-"`
}

type panelCall struct {
	Cmd string `json:"cmd"`
	ID  string `json:"id"`
}

type panelCase struct {
	version     string
	versionCode string
	stories     string
	next        string
	noSatelle   bool
	scenario    string
	storeFile   string
	seed        string
	story       string
	route       string
	ledger      string
	children    string
	checking    string
	watch       string
	runtime     string
	runtimeCode string
	board       string
	toolbar     bool
	storyJSON   string
	nextStory   string
	nextLedger  string
	shared      string
	copies      []string
}

const panelChecking = "export const checking = () => false;\n"

const panelShared = "export const shared = (k) => (globalThis.__shared ??= {})[k];\n" +
	"export const setShared = (k, v) => { (globalThis.__shared ??= {})[k] = v; };\n"

const panelHerdrImport = `import * as herdr from "herdr";` + "\n"

func herdrStub(t *testing.T, c panelCase) string {
	t.Helper()
	for _, line := range []string{panelChecking, panelShared} {
		if !strings.Contains(panelHerdr, line) {
			t.Fatalf("the herdr stub no longer has the lines %q", line)
		}
	}
	stub := panelHerdr
	switch c.checking {
	case "":
	case "absent":
		stub = strings.Replace(stub, panelChecking, "", 1)
	case "true":
		stub = strings.Replace(stub, panelChecking, "export const checking = () => true;\n", 1)
	default:
		t.Fatalf("unknown checking %q", c.checking)
	}
	switch c.shared {
	case "":
	case "absent":
		stub = strings.Replace(stub, panelShared, "", 1)
	default:
		t.Fatalf("unknown shared %q", c.shared)
	}
	return stub
}

func herdrCopy(copy string) string {
	return `export * from "./herdr.mjs";` + "\n" +
		`export const props = () => ({ folder: process.env.PANEL_FOLDER, ` + copy + `: true });` + "\n"
}

func runPanel(t *testing.T, c panelCase) panelRun {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	dir := t.TempDir()
	bin, empty, folder := filepath.Join(dir, "bin"), filepath.Join(dir, "empty"), filepath.Join(dir, "repo")
	for _, d := range []string{bin, empty, folder} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	main := string(Files()[0].Body)
	if !strings.Contains(main, panelHerdrImport) {
		t.Fatalf("embedded main.js no longer has the line %q; the per-props localStorage cannot be scoped", panelHerdrImport)
	}
	main = strings.Replace(main, panelHerdrImport, panelHerdrImport+`import { scopedStorage } from "./storage.mjs";`+"\nconst localStorage = scopedStorage(JSON.stringify(herdr.props()));\n", 1)
	for _, mod := range []string{"gpui-kit", "gpui-base", "herdr"} {
		from := `from "` + mod + `"`
		if !strings.Contains(main, from) {
			t.Fatalf("embedded main.js no longer imports %s; the stubs do not cover it", from)
		}
		main = strings.Replace(main, from, `from "./`+mod+`.mjs"`, 1)
	}
	versionFile, storiesFile := filepath.Join(dir, "version.txt"), filepath.Join(dir, "stories.json")
	routeFile, ledgerFile, childrenFile := filepath.Join(dir, "route.json"), filepath.Join(dir, "ledger.json"), filepath.Join(dir, "children.json")
	boardFile, logFile, storyFile := filepath.Join(dir, "board.json"), filepath.Join(dir, "calls.log"), filepath.Join(dir, "story.json")
	orDefault := func(v, d string) string {
		if v == "" {
			return d
		}
		return v
	}
	files := map[string]string{
		filepath.Join(dir, "main.mjs"):      main,
		filepath.Join(dir, "gpui-kit.mjs"):  panelKit,
		filepath.Join(dir, "gpui-base.mjs"): panelBase,
		filepath.Join(dir, "herdr.mjs"):     herdrStub(t, c),
		filepath.Join(dir, "driver.mjs"):    panelDriver,
		filepath.Join(dir, "storage.mjs"):   panelStorage,
		filepath.Join(bin, "satelle"):       fakeSatelle,
		versionFile:                         c.version + "\n",
		storiesFile:                         orDefault(c.stories, "[]"),
		routeFile:                           orDefault(c.route, "{}"),
		ledgerFile:                          orDefault(c.ledger, "[]"),
		childrenFile:                        orDefault(c.children, "[]"),
		boardFile:                           orDefault(c.board, `{"columns":[]}`),
		storyFile:                           orDefault(c.storyJSON, "{}"),
	}
	for _, copy := range c.copies {
		files[filepath.Join(dir, "main-"+copy+".mjs")] = strings.Replace(main, `from "./herdr.mjs"`, `from "./herdr-`+copy+`.mjs"`, 1)
		files[filepath.Join(dir, "herdr-"+copy+".mjs")] = herdrCopy(copy)
	}
	for name, body := range files {
		if err := os.WriteFile(name, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	path := bin
	if c.noSatelle {
		path = empty
	}
	code := c.versionCode
	if code == "" {
		code = "0"
	}
	cmd := exec.Command(node, "driver.mjs")
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + path, "HOME=" + dir, "PANEL_FOLDER=" + folder,
		"FAKE_VERSION_FILE=" + versionFile, "FAKE_VERSION_CODE=" + code, "FAKE_STORIES=" + storiesFile, "NEXT_VERSION=" + c.next,
		"SCENARIO=" + c.scenario, "STORE_FILE=" + c.storeFile, "STORE_SEED=" + c.seed,
		"PANEL_STORY=" + c.story, "FAKE_ROUTE=" + routeFile, "FAKE_LEDGER=" + ledgerFile, "FAKE_CHILDREN=" + childrenFile,
		"PANEL_WATCH=" + c.watch, "FAKE_RUNTIME=" + c.runtime, "FAKE_RUNTIME_CODE=" + orDefault(c.runtimeCode, "0"),
		"FAKE_BOARD=" + boardFile, "FAKE_LOG=" + logFile, "FAKE_STORY=" + storyFile, "NEXT_STORY=" + c.nextStory, "NEXT_LEDGER=" + c.nextLedger,
		"COPIES=" + strings.Join(c.copies, ",")}
	if c.board != "" && !c.toolbar {
		cmd.Env = append(cmd.Env, "PANEL_BOARD=1")
	}
	if c.toolbar {
		cmd.Env = append(cmd.Env, "PANEL_TOOLBAR=1")
	}
	stdout, err := cmd.Output()
	if err != nil {
		var stderr []byte
		if ee, ok := err.(*exec.ExitError); ok {
			stderr = ee.Stderr
		}
		t.Fatalf("driver: %v\n%s", err, stderr)
	}
	var r panelRun
	if err := json.Unmarshal(stdout, &r); err != nil {
		t.Fatalf("driver output %q: %v", stdout, err)
	}
	if r.Threw {
		t.Fatalf("the panel threw: %s", r.Error)
	}
	if b, err := os.ReadFile(logFile); err == nil {
		r.Calls = strings.Split(strings.TrimSpace(string(b)), "\n")
	}
	return r
}

func footerOf(t *testing.T, s panelSnap) string {
	t.Helper()
	if s.Footers != 1 || s.Footer == nil {
		t.Fatalf("panel rendered %d satelle-footer elements, want 1", s.Footers)
	}
	return *s.Footer
}

func TestPanelFooterShowsSatelleVersion(t *testing.T) {
	const v = "satelle 9.8.7 (commit abc, built now)"
	r := runPanel(t, panelCase{version: v})
	if got := footerOf(t, r.Snaps[0]); got != v {
		t.Errorf("footer = %q, want %q", got, v)
	}
}

func TestPanelFooterFollowsSatelleUpdate(t *testing.T) {
	const before, after = "satelle 1.0.0 (commit a, built then)", "satelle 1.0.1 (commit b, built now)"
	r := runPanel(t, panelCase{version: before, next: after})
	if len(r.Snaps) != 2 {
		t.Fatalf("driver rendered %d times, want 2", len(r.Snaps))
	}
	if got := footerOf(t, r.Snaps[0]); got != before {
		t.Errorf("footer before update = %q, want %q", got, before)
	}
	if got := footerOf(t, r.Snaps[1]); got != after {
		t.Errorf("footer after refresh = %q, want %q", got, after)
	}
	if !r.SameView {
		t.Error("the second render was not on the same panel instance")
	}
	timed := false
	for _, ms := range r.Intervals {
		timed = timed || ms == 20000
	}
	if !timed {
		t.Errorf("no 20s refresh timer registered; intervals = %v", r.Intervals)
	}
}

func TestPanelFooterUnknownVersionKeepsStories(t *testing.T) {
	const unknown = "satelle version unknown"
	t.Run("version fails", func(t *testing.T) {
		r := runPanel(t, panelCase{versionCode: "1",
			stories: `[{"id":"sto_x","title":"Story X","status":"plan","updated_at":"2026-01-01T00:00:00Z"}]`})
		s := r.Snaps[0]
		if got := footerOf(t, s); got != unknown {
			t.Errorf("footer = %q, want %q", got, unknown)
		}
		if len(s.Stories) != 1 || s.Stories[0].ID != "story-sto_x" || !strings.Contains(s.Stories[0].Text, "Story X") {
			t.Errorf("stories = %+v, want one story-sto_x titled Story X", s.Stories)
		}
	})
	t.Run("satelle not on PATH", func(t *testing.T) {
		r := runPanel(t, panelCase{noSatelle: true})
		s := r.Snaps[0]
		if got := footerOf(t, s); got != unknown {
			t.Errorf("footer = %q, want %q", got, unknown)
		}
		if len(s.Stories) != 0 || !strings.Contains(s.List, "not found") {
			t.Errorf("list = %q (stories %+v), want the exec error shown and no stories", s.List, s.Stories)
		}
	})
}

const spaceStories = `[{"id":"sto_n","title":"Story N","status":"queued","start":true,"updated_at":"2026-01-03T00:00:00Z"},` +
	`{"id":"sto_a","title":"Story A","status":"plan","tags":["epic:remotes"],"updated_at":"2026-01-02T00:00:00Z"},` +
	`{"id":"sto_b","title":"Story B","status":"plan","updated_at":"2026-01-01T00:00:00Z"}]`

func storyIDs(s panelSnap) string {
	ids := make([]string, 0, len(s.Stories))
	for _, st := range s.Stories {
		ids = append(ids, strings.TrimPrefix(st.ID, "story-"))
	}
	return strings.Join(ids, ",")
}

func TestPanelLoadsWithoutCheckingExport(t *testing.T) {
	const v = "satelle 9.8.7 (commit abc, built now)"
	for _, checking := range []string{"absent", ""} {
		t.Run("checking="+checking, func(t *testing.T) {
			r := runPanel(t, panelCase{version: v, stories: spaceStories, checking: checking})
			if r.Threw {
				t.Fatalf("the panel threw: %s", r.Error)
			}
			if got := storyIDs(r.Snaps[0]); got != "sto_a,sto_b" {
				t.Errorf("stories = %q, want %q", got, "sto_a,sto_b")
			}
			if got := footerOf(t, r.Snaps[0]); got != v {
				t.Errorf("footer = %q, want %q", got, v)
			}
		})
	}
	t.Run("shared=absent", func(t *testing.T) {
		r := runPanel(t, panelCase{version: v, scenario: "restart-set", stories: spaceStories, shared: "absent"})
		s := r.Snaps[len(r.Snaps)-1]
		wantSpace(t, "filtered without shared", s, "mode-all", "epic:remotes", "sto_a")
		if len(s.Store) != 0 {
			t.Errorf("store = %v, want nothing written to a shared store herdr does not offer", s.Store)
		}
		noLocalState(t, "without shared", s)
	})
}

func noLocalState(t *testing.T, label string, s panelSnap) {
	t.Helper()
	for scope, kept := range s.Local {
		for k := range kept {
			for _, kind := range []string{"phase:", "filter:", "mode:"} {
				if strings.HasPrefix(k, kind) {
					t.Errorf("%s: localStorage scope %s holds %s=%q, want the state only in herdr's shared store", label, scope, k, kept[k])
				}
			}
		}
	}
}

func TestPanelCheckingShowsSample(t *testing.T) {
	r := runPanel(t, panelCase{checking: "true"})
	s := r.Snaps[0]
	if got := storyIDs(s); got != "sto_sample" {
		t.Fatalf("stories = %q, want %q", got, "sto_sample")
	}
	if !strings.Contains(s.Stories[0].Text, "A sample story") {
		t.Errorf("story text = %q, want it to contain %q", s.Stories[0].Text, "A sample story")
	}
	if got := footerOf(t, s); got != "satelle 0.0.0 (sample)" {
		t.Errorf("footer = %q, want %q", got, "satelle 0.0.0 (sample)")
	}
	r = runPanel(t, panelCase{checking: "true", board: boardColumns, toolbar: true})
	if ids, counts, _ := phaseCounts(r.Snaps[0]); ids != "phase-sample" || counts != "1" {
		t.Errorf("checking toolbar: phases %s counts %s, want the sample phase holding the sample story", ids, counts)
	}
}

func wantSpace(t *testing.T, label string, s panelSnap, chip, filter, stories string) {
	t.Helper()
	if s.Chip != chip {
		t.Errorf("%s: selected chip = %q, want %q", label, s.Chip, chip)
	}
	if s.Filter != filter {
		t.Errorf("%s: filter box = %q, want %q", label, s.Filter, filter)
	}
	if got := storyIDs(s); got != stories {
		t.Errorf("%s: stories = %q, want %q", label, got, stories)
	}
}

func runSpaces(t *testing.T, seed string) panelRun {
	t.Helper()
	r := runPanel(t, panelCase{scenario: "spaces", stories: spaceStories, seed: seed})
	if len(r.Snaps) != 7 {
		t.Fatalf("driver rendered %d times, want 7", len(r.Snaps))
	}
	return r
}

func TestPanelChipFollowsSpace(t *testing.T) {
	r := runSpaces(t, "")
	wantSpace(t, "s2 set all", r.Snaps[4], "mode-all", "", "sto_n,sto_a,sto_b")
	wantSpace(t, "back to s1", r.Snaps[5], "mode-active", "epic:remotes", "sto_a")
	store := r.Snaps[6].Store
	if store["mode:s2"] != "all" || store["mode:s1"] == "all" {
		t.Errorf("store = %v, want mode:s2=all and s1 left active", store)
	}
	if _, ok := store["mode"]; ok {
		t.Errorf("store = %v, has a global mode key", store)
	}
}

func TestPanelFilterFollowsSpace(t *testing.T) {
	r := runSpaces(t, "")
	wantSpace(t, "s1 before typing", r.Snaps[0], "mode-active", "", "sto_a,sto_b")
	wantSpace(t, "s1 typed epic:remotes", r.Snaps[1], "mode-active", "epic:remotes", "sto_a")
	wantSpace(t, "switch to s2", r.Snaps[2], "mode-active", "", "sto_a,sto_b")
	wantSpace(t, "back to s1", r.Snaps[3], "mode-active", "epic:remotes", "sto_a")
	store := r.Snaps[6].Store
	if store["filter:s1"] != "epic:remotes" || store["filter:s2"] != "" {
		t.Errorf("store = %v, want filter:s1=epic:remotes and no filter text for s2", store)
	}
}

func TestPanelUntouchedSpaceDefaults(t *testing.T) {
	t.Run("never chosen", func(t *testing.T) {
		r := runSpaces(t, "")
		wantSpace(t, "fresh s3", r.Snaps[6], "mode-active", "", "sto_a,sto_b")
	})
	t.Run("legacy global mode ignored", func(t *testing.T) {
		r := runSpaces(t, `{"mode":"backlog"}`)
		wantSpace(t, "fresh s1", r.Snaps[0], "mode-active", "", "sto_a,sto_b")
		wantSpace(t, "fresh s3", r.Snaps[6], "mode-active", "", "sto_a,sto_b")
	})
}

func TestPanelSpaceStateSurvivesRestart(t *testing.T) {
	file := filepath.Join(t.TempDir(), "store.json")
	runPanel(t, panelCase{scenario: "restart-set", storeFile: file, stories: spaceStories})
	r := runPanel(t, panelCase{scenario: "restart-read", storeFile: file, stories: spaceStories})
	wantSpace(t, "s1 after restart", r.Snaps[0], "mode-all", "epic:remotes", "sto_a")
	if r.Snaps[0].Store["mode:s1"] != "all" || r.Snaps[0].Store["filter:s1"] != "epic:remotes" {
		t.Errorf("persisted store = %v", r.Snaps[0].Store)
	}
	for _, legacy := range []string{"backlog", "done"} {
		r = runPanel(t, panelCase{scenario: "restart-read", seed: `{"mode:s1":"` + legacy + `"}`, stories: spaceStories})
		wantSpace(t, "stored mode "+legacy, r.Snaps[0], "mode-active", "", "sto_a,sto_b")
	}
}

const backlogStories = `[{"id":"sto_c","title":"Story C","status":"backlog","start":true,"tags":["epic:remotes"],"updated_at":"2026-01-03T00:00:00Z"},` +
	`{"id":"sto_d","title":"Story D","status":"backlog","start":true,"updated_at":"2026-01-02T00:00:00Z"},` +
	`{"id":"sto_e","title":"Story E","status":"plan","tags":["epic:remotes"],"updated_at":"2026-01-01T00:00:00Z"}]`

func runClear(t *testing.T) panelRun {
	t.Helper()
	r := runPanel(t, panelCase{scenario: "clear", stories: backlogStories})
	if len(r.Snaps) != 4 {
		t.Fatalf("driver rendered %d times, want 4", len(r.Snaps))
	}
	return r
}

func TestPanelClearAllShowsWithFilterText(t *testing.T) {
	r := runClear(t)
	if got := r.Snaps[1].Clear; len(got) != 0 {
		t.Errorf("empty filter: clear buttons = %q, want none", got)
	}
	if got := r.Snaps[2].Clear; len(got) != 1 || got[0] != "clear all" {
		t.Errorf("filter with text: clear buttons = %q, want [\"clear all\"]", got)
	}
	if got := r.Snaps[3].Clear; len(got) != 0 {
		t.Errorf("after clear all: clear buttons = %q, want none", got)
	}
}

func TestPanelClearAllEmptiesFilterKeepsChip(t *testing.T) {
	r := runClear(t)
	wantSpace(t, "active hides the start state", r.Snaps[0], "mode-active", "", "sto_e")
	wantSpace(t, "typed epic:remotes on all", r.Snaps[2], "mode-all", "epic:remotes", "sto_c,sto_e")
	wantSpace(t, "after clear all", r.Snaps[3], "mode-all", "", "sto_c,sto_d,sto_e")
	store := r.Snaps[3].Store
	if store["filter:s1"] != "" || store["mode:s1"] != "all" {
		t.Errorf("store = %v, want filter:s1 empty and mode:s1=all", store)
	}
}

const treeStories = `[{"id":"sto_c1","title":"Child One","status":"implement","repo":"satelle-web","parent":"sto_p","updated_at":"2026-01-06T00:00:00Z"},` +
	`{"id":"sto_s","title":"Standalone","status":"plan","repo":"satelle-web","updated_at":"2026-01-05T00:00:00Z"},` +
	`{"id":"sto_p","title":"Parent","status":"plan","repo":"self","updated_at":"2026-01-03T00:00:00Z"},` +
	`{"id":"sto_c2","title":"Child Two","status":"backlog","start":true,"parent":"sto_p","updated_at":"2026-01-02T00:00:00Z"},` +
	`{"id":"sto_o","title":"Orphan","status":"implement","repo":"satelle-web","parent":"sto_gone","updated_at":"2026-01-01T00:00:00Z"}]`

func TestPanelListsChildrenUnderParentWithRepo(t *testing.T) {
	r := runPanel(t, panelCase{scenario: "all-mode", stories: treeStories})
	if len(r.Snaps) != 2 {
		t.Fatalf("driver rendered %d times, want 2", len(r.Snaps))
	}
	want := map[string][2]string{
		"sto_c1": {"satelle-web", "implement"}, "sto_s": {"satelle-web", "plan"}, "sto_p": {"self", "plan"},
		"sto_c2": {"self", "backlog"}, "sto_o": {"satelle-web", "implement"},
	}
	for _, c := range []struct {
		label, order, kids string
		snap               panelSnap
	}{
		{"all", "sto_s,sto_p,sto_c1,sto_c2,sto_o", "story-sto_c1,story-sto_c2", r.Snaps[1]},
		{"active", "sto_s,sto_p,sto_c1,sto_o", "story-sto_c1", r.Snaps[0]},
	} {
		if got := storyIDs(c.snap); got != c.order {
			t.Errorf("%s: stories = %q, want %q", c.label, got, c.order)
		}
		if len(c.snap.Nested) != 1 || c.snap.Nested["children-sto_p"] != c.kids {
			t.Errorf("%s: nested = %v, want only children-sto_p holding %q", c.label, c.snap.Nested, c.kids)
		}
		for _, st := range c.snap.Stories {
			id := strings.TrimPrefix(st.ID, "story-")
			w := want[id]
			if !strings.Contains(st.Text, "repo:"+w[0]) || !strings.Contains(st.Text, w[1]) {
				t.Errorf("%s: %s row = %q, want repo:%s and state %s", c.label, id, st.Text, w[0], w[1])
			}
			if orphan := id == "sto_o"; orphan != strings.Contains(st.Text, "parent:sto_gone") || !orphan && strings.Contains(st.Text, "parent:") {
				t.Errorf("%s: %s row = %q, want a parent:sto_gone chip on the orphan only", c.label, id, st.Text)
			}
		}
	}
}

const railStories = `[{"id":"sto_e","title":"Epic","status":"plan","kind":"epic","updated_at":"2026-01-04T00:00:00Z"},` +
	`{"id":"sto_c","title":"Child","status":"implement","parent":"sto_e","updated_at":"2026-01-03T00:00:00Z"},` +
	`{"id":"sto_g","title":"Grandchild","status":"plan","parent":"sto_c","updated_at":"2026-01-02T00:00:00Z"},` +
	`{"id":"sto_l","title":"Leaf","status":"plan","updated_at":"2026-01-01T00:00:00Z"}]`

func TestPanelChildrenDrawThemeRail(t *testing.T) {
	r := runPanel(t, panelCase{scenario: "all-mode", stories: railStories})
	s := r.Snaps[len(r.Snaps)-1]
	nested := map[string]string{"children-sto_e": "story-sto_c,story-sto_g", "children-sto_c": "story-sto_g"}
	if len(s.Nested) != len(nested) {
		t.Fatalf("nested = %v, want %v", s.Nested, nested)
	}
	for id, kids := range nested {
		if s.Nested[id] != kids {
			t.Errorf("nested[%s] = %q, want %q", id, s.Nested[id], kids)
		}
		rail, ok := s.Rails[id]
		if !ok || rail.BorderL == nil || *rail.BorderL != 1 || rail.BorderColor == nil || *rail.BorderColor != "border" {
			t.Errorf("%s rail = %+v, want border_l(1) in the theme's border colour", id, rail)
		}
	}
	for _, id := range []string{"children-sto_g", "children-sto_l"} {
		if _, ok := s.Rails[id]; ok {
			t.Errorf("%s draws a rail, want none for a story with no children", id)
		}
	}
}

const kidParent = `[{"id":"sto_p","title":"Epic P","status":"plan","updated_at":"2026-01-01T00:00:00Z"}]`

const kidChildren = `[{"id":"sto_k1","title":"Kid one","status":"implement","repo":"satelle-web","parent":"sto_p","updated_at":"2026-01-03T00:00:00Z"},` +
	`{"id":"sto_k2","title":"Kid two","status":"backlog","parent":"sto_p","updated_at":"2026-01-02T00:00:00Z"},` +
	`{"id":"sto_k3","title":"Kid three","status":"done","repo":"satelle-web","parent":"sto_p","updated_at":"2026-01-01T00:00:00Z"}]`

func TestPanelSelectedStoryShowsChildrenView(t *testing.T) {
	r := runPanel(t, panelCase{stories: kidParent, story: "sto_p", children: kidChildren})
	s := r.Snaps[len(r.Snaps)-1]
	want := []struct{ id, title, repo, status string }{
		{"sto_k1", "Kid one", "satelle-web", "implement"},
		{"sto_k2", "Kid two", "self", "backlog"},
		{"sto_k3", "Kid three", "satelle-web", "done"},
	}
	if len(s.Kids) != len(want) {
		t.Fatalf("children view rows = %+v, want %d", s.Kids, len(want))
	}
	for i, w := range want {
		k := s.Kids[i]
		if k.ID != "kid-sto_p-"+w.id {
			t.Errorf("row %d id = %q, want kid-sto_p-%s", i, k.ID, w.id)
		}
		for _, part := range []string{w.title, "repo:" + w.repo, w.status} {
			if !strings.Contains(k.Text, part) {
				t.Errorf("row %s = %q, want %q", w.id, k.Text, part)
			}
		}
	}
	if s.Detail == nil || !strings.Contains(*s.Detail, "Children (3)") {
		t.Errorf("detail = %v, want a Children (3) section", s.Detail)
	}

	r = runPanel(t, panelCase{stories: kidParent, story: "sto_p"})
	s = r.Snaps[len(r.Snaps)-1]
	if len(s.Kids) != 0 || s.Details != 1 || strings.Contains(*s.Detail, "Children (") {
		t.Errorf("childless story: kids = %+v, detail = %v, want the detail with no children view", s.Kids, s.Detail)
	}
}

const rejectStories = `[{"id":"sto_r","title":"Story R","status":"implement","updated_at":"2026-01-01T00:00:00Z"}]`

const rejectRoute = `{"status":"implement","states":[{"name":"backlog","start":true},{"name":"plan"},{"name":"implement","current":true},{"name":"done","terminal":true}],` +
	`"transitions":[{"from":["backlog"],"to":"plan"},{"from":["plan"],"to":"implement"},{"from":["implement"],"to":"done"}]}`

func gateRun(transition, gate, attempt, result string) string {
	return `{"kind":"gate.run","payload":{"transition":"` + transition + `","gate":"` + gate + `","attempt":"` + attempt + `","result":"` + result + `"}}`
}

func rejectLedger() string {
	events := []string{
		`{"kind":"item.created","payload":{"status":"backlog"}}`,
		`{"kind":"item.transitioned","payload":{"from":"backlog","to":"plan"}}`,
		gateRun("plan->implement", "g1", "a1", "reject"), gateRun("plan->implement", "g2", "a1", "accept"),
		gateRun("plan->implement", "g1", "a2", "accept"), gateRun("plan->implement", "g2", "a2", "reject"),
		gateRun("plan->implement", "g1", "a3", "error"), gateRun("plan->implement", "g2", "a3", "accept"),
		gateRun("plan->implement", "g1", "a4", "accept"), gateRun("plan->implement", "g2", "a4", "accept"),
		`{"kind":"item.transitioned","payload":{"from":"plan","to":"implement"}}`,
		gateRun("implement->done", "g1", "b1", "error"),
	}
	return "[" + strings.Join(events, ",") + "]"
}

func TestPanelStepChipShowsRejectedRounds(t *testing.T) {
	r := runPanel(t, panelCase{stories: rejectStories, story: "sto_r", route: rejectRoute, ledger: rejectLedger()})
	steps := map[string]panelStep{}
	for _, s := range r.Snaps[0].Steps {
		steps[strings.TrimPrefix(s.ID, "step-sto_r-")] = s
	}
	if len(steps) != 4 {
		t.Fatalf("step chips = %+v, want backlog, plan, implement and done", r.Snaps[0].Steps)
	}
	plan := steps["plan"]
	if len(plan.Counts) != 1 || plan.Counts[0].Text != "(2)" || plan.Counts[0].Color != "ansi1" {
		t.Errorf("plan chip counts = %+v, want one (2) in ansi1", plan.Counts)
	}
	if plan.Text != "✓ plan(2)" {
		t.Errorf("plan chip text = %q, want %q", plan.Text, "✓ plan(2)")
	}
	for _, name := range []string{"backlog", "implement", "done"} {
		s := steps[name]
		if len(s.Counts) != 0 || strings.Contains(s.Text, "(") {
			t.Errorf("%s chip = %+v, want no rejected-round count", name, s)
		}
	}
}

const gateStories = `[{"id":"sto_g","title":"Story G","status":"plan","updated_at":"2026-01-01T00:00:00Z"}]`

const gateRoute = `{"status":"plan","states":[{"name":"backlog","start":true},{"name":"plan","current":true},{"name":"done","terminal":true}],` +
	`"transitions":[{"from":["backlog"],"to":"plan"},{"from":["plan"],"to":"done","gates":[{"gate":"a","result":"accept"},{"gate":"b","result":"accept"},{"gate":"c","result":"accept"}]}]}`

func gateLedger() string {
	events := []string{
		`{"kind":"item.created","payload":{"status":"backlog"}}`,
		`{"kind":"item.transitioned","payload":{"from":"backlog","to":"plan"}}`,
		gateRun("plan->done", "a", "r1", "accept"), gateRun("plan->done", "b", "r1", "reject"), gateRun("plan->done", "c", "r1", "error"),
		gateRun("plan->done", "a", "r2", "accept"), gateRun("plan->done", "b", "r2", "reject"), gateRun("plan->done", "c", "r2", "accept"),
		gateRun("plan->done", "a", "r3", "accept"), gateRun("plan->done", "b", "r3", "accept"),
	}
	return "[" + strings.Join(events, ",") + "]"
}

func TestPanelGateRowShowsRejectedRuns(t *testing.T) {
	r := runPanel(t, panelCase{stories: gateStories, story: "sto_g", route: gateRoute, ledger: gateLedger()})
	gates := map[string]panelStep{}
	for _, g := range r.Snaps[0].Gates {
		gates[strings.TrimPrefix(g.ID, "gate-sto_g:plan>done:")] = g
	}
	if len(gates) != 3 {
		t.Fatalf("gate rows = %+v, want a, b and c on plan->done", r.Snaps[0].Gates)
	}
	b := gates["b"]
	if len(b.Counts) != 1 || b.Counts[0].Text != "(2)" || b.Counts[0].Color != "ansi1" {
		t.Errorf("gate b counts = %+v, want one (2) in ansi1", b.Counts)
	}
	if !strings.HasPrefix(b.Text, "✓b(2)") {
		t.Errorf("gate b text = %q, want the count beside the name (prefix %q)", b.Text, "✓b(2)")
	}
	for _, name := range []string{"a", "c"} {
		g := gates[name]
		if len(g.Counts) != 0 || strings.Contains(g.Text, "(") {
			t.Errorf("gate %s row = %+v, want no rejected-run count", name, g)
		}
	}
}

const controlStories = `[{"id":"sto_ctl","title":"Control story","status":"plan","updated_at":"2026-01-01T00:00:00Z"}]`

func TestPanelWatcherShowsForMappedTarget(t *testing.T) {
	const runtime = "/home/u/.satelle/ctl-key"
	shows := func(r panelRun) int {
		n := 0
		for _, c := range r.Runs {
			if c.Cmd == "layout.show" {
				n++
			}
		}
		return n
	}
	t.Run("runtime path succeeds", func(t *testing.T) {
		r := runPanel(t, panelCase{watch: "w1", runtime: runtime})
		if len(r.Runs) != 1 || r.Runs[0] != (panelCall{Cmd: "layout.show", ID: "w1"}) {
			t.Errorf("watcher runs = %+v, want one layout.show for w1", r.Runs)
		}
	})
	t.Run("one watcher shows both board blocks", func(t *testing.T) {
		r := runPanel(t, panelCase{watch: `["w1","w2"]`, runtime: runtime})
		want := []panelCall{{Cmd: "layout.show", ID: "w1"}, {Cmd: "layout.show", ID: "w2"}}
		if !slices.Equal(r.Runs, want) {
			t.Errorf("watcher runs = %+v, want %+v", r.Runs, want)
		}
	})
	t.Run("runtime path fails", func(t *testing.T) {
		r := runPanel(t, panelCase{watch: "w1", runtimeCode: "1"})
		if n := shows(r); n != 0 {
			t.Errorf("watcher runs = %+v, want no layout.show in an ungoverned folder", r.Runs)
		}
	})
	t.Run("panel lists the control stories", func(t *testing.T) {
		r := runPanel(t, panelCase{runtime: runtime, stories: controlStories})
		if got := storyIDs(r.Snaps[0]); got != "sto_ctl" {
			t.Errorf("stories = %q, want the control's sto_ctl", got)
		}
		if len(r.Watched) == 0 || r.Watched[0] != runtime+"/ledger" {
			t.Errorf("watched = %q, want the control's ledger %s/ledger", r.Watched, runtime)
		}
	})
}

const boardColumns = `{"columns":[` +
	`{"name":"design","stories":[` +
	`{"id":"sto_d1","title":"Design one","status":"plan","repo":"self","tags":["epic:remotes"],"updated_at":"2026-01-05T00:00:00Z"},` +
	`{"id":"sto_d2","title":"Design two","status":"queued","start":true,"updated_at":"2026-01-04T00:00:00Z"}]},` +
	`{"name":"build","stories":[{"id":"sto_b","title":"Build story","status":"in_progress","repo":"web","updated_at":"2026-01-03T00:00:00Z"}]},` +
	`{"name":"ship","stories":[{"id":"sto_s","title":"Shipped story","status":"gone","terminal":true,"updated_at":"2026-01-02T00:00:00Z"}]},` +
	`{"name":"other","stories":[{"id":"sto_o","title":"Other story","status":"stuck","park":true,"updated_at":"2026-01-01T00:00:00Z"}]}]}`

func phaseCounts(s panelSnap) (ids, counts, selected string) {
	var i, c, sel []string
	for _, p := range s.Phases {
		i, c = append(i, p.ID), append(c, p.Count)
		if p.Selected {
			sel = append(sel, p.ID)
		}
	}
	return strings.Join(i, ","), strings.Join(c, ","), strings.Join(sel, ",")
}

func boardCalls(r panelRun) (open, all int) {
	for _, c := range r.Calls {
		switch c {
		case "story board --json --open":
			open++
		case "story board --json":
			all++
		}
	}
	return open, all
}

func phaseColors(s panelSnap) string {
	var c []string
	for _, p := range s.Phases {
		c = append(c, p.CountColor)
	}
	return strings.Join(c, ",")
}

func TestPanelToolbarFollowsListWithHighlightedCounts(t *testing.T) {
	r := runPanel(t, panelCase{scenario: "toolbar", board: boardColumns, toolbar: true})
	if len(r.Snaps) != 6 {
		t.Fatalf("driver rendered %d times, want 6", len(r.Snaps))
	}
	ids, counts, sel := phaseCounts(r.Snaps[0])
	if ids != "phase-design,phase-build,phase-ship,phase-other" {
		t.Fatalf("phase chips = %s, want design, build, ship, other in board order", ids)
	}
	if counts != "1,1,0,1" || sel != "" || phaseColors(r.Snaps[0]) != "accent,accent,muted,accent" {
		t.Errorf("active: counts %s (%s), selected %q; want 1,1,0,1 (accent,accent,muted,accent), none", counts, phaseColors(r.Snaps[0]), sel)
	}
	if _, counts, _ = phaseCounts(r.Snaps[1]); counts != "2,1,1,1" || phaseColors(r.Snaps[1]) != "accent,accent,accent,accent" {
		t.Errorf("after the list's switch to all: counts %s (%s), want 2,1,1,1 all accent", counts, phaseColors(r.Snaps[1]))
	}
	if open, all := boardCalls(r); open == 0 || all == 0 {
		t.Errorf("calls = %v, want story board --json --open for active and story board --json for all", r.Calls)
	}
	for i, c := range []struct{ filter, counts, colors string }{
		{"epic:remotes", "1,0,0,0", "accent,muted,muted,muted"},
		{"sto_b", "0,1,0,0", "muted,accent,muted,muted"},
		{"build story", "0,1,0,0", "muted,accent,muted,muted"},
		{"in_progress", "0,1,0,0", "muted,accent,muted,muted"},
	} {
		s := r.Snaps[2+i]
		if _, counts, _ := phaseCounts(s); counts != c.counts || phaseColors(s) != c.colors || s.Filter != c.filter {
			t.Errorf("list filter %q: counts %s (%s, box %q), want %s (%s)", c.filter, counts, phaseColors(s), s.Filter, c.counts, c.colors)
		}
	}
	for i, s := range r.Snaps {
		if s.FilterBoxes != 0 || s.Switches != 0 {
			t.Errorf("snap %d: the toolbar drew %d filter boxes and %d switch pills, want neither", i, s.FilterBoxes, s.Switches)
		}
	}
}

const listControlColumns = `{"columns":[` +
	`{"name":"design","stories":[` +
	`{"id":"sto_d1","title":"Design one","status":"plan","repo":"self","tags":["epic:remotes"],"updated_at":"2026-01-05T00:00:00Z"},` +
	`{"id":"sto_d2","title":"Design two","status":"queued","start":true,"updated_at":"2026-01-04T00:00:00Z"}]},` +
	`{"name":"build","stories":[{"id":"sto_b","title":"Build story","status":"in_progress","repo":"web","updated_at":"2026-01-03T00:00:00Z"},` +
	`{"id":"sto_k","title":"Child story","status":"review","parent":"sto_ep","tags":["epic:remotes"],"updated_at":"2026-01-06T00:00:00Z"}]},` +
	`{"name":"ship","stories":[{"id":"sto_s","title":"Shipped story","status":"gone","terminal":true,"updated_at":"2026-01-02T00:00:00Z"}]},` +
	`{"name":"other","stories":[{"id":"sto_o","title":"Other story","status":"stuck","park":true,"updated_at":"2026-01-01T00:00:00Z"}]}]}`

func TestPanelBoardListHoldsFilterAndSwitch(t *testing.T) {
	r := runPanel(t, panelCase{scenario: "list-controls", board: listControlColumns, version: "satelle 1.0.0"})
	if len(r.Snaps) != 6 {
		t.Fatalf("driver rendered %d times, want 6", len(r.Snaps))
	}
	s := r.Snaps[0]
	if s.Root != "satelle" || s.FilterBoxes != 1 || s.Switches != 2 || s.Chip != "mode-active" {
		t.Errorf("board list: root %q, %d filter boxes, %d switch pills, chip %q; want satelle, 1, 2, mode-active", s.Root, s.FilterBoxes, s.Switches, s.Chip)
	}
	if got := storyIDs(s); got != "sto_k,sto_d1,sto_b,sto_o" {
		t.Errorf("active = %q, want the start and terminal stories hidden", got)
	}
	for i, c := range []struct{ filter, stories string }{
		{"sto_ep", "sto_k"}, {"build", "sto_b"}, {"plan", "sto_d1"}, {"epic:remotes", "sto_k,sto_d1"},
	} {
		if got := storyIDs(r.Snaps[1+i]); got != c.stories || r.Snaps[1+i].Filter != c.filter {
			t.Errorf("filter %q: stories %q (box %q), want %s", c.filter, got, r.Snaps[1+i].Filter, c.stories)
		}
	}
	all := r.Snaps[5]
	if got := storyIDs(all); got != "sto_k,sto_d1,sto_d2,sto_b,sto_s,sto_o" || all.Chip != "mode-all" || all.Store["mode:s1"] != "all" {
		t.Errorf("all: stories %q, chip %q, store %v; want every story, mode-all, mode:s1=all", got, all.Chip, all.Store)
	}
	if open, every := boardCalls(r); open == 0 || every == 0 {
		t.Errorf("calls = %v, want story board --json --open for active and story board --json for all", r.Calls)
	}
}

func TestPanelToolbarRoleDrawsNoStoryRows(t *testing.T) {
	r := runPanel(t, panelCase{version: "satelle 1.0.0", board: boardColumns, toolbar: true})
	s := r.Snaps[0]
	if s.Root != "satelle-toolbar" {
		t.Errorf("root = %q, want satelle-toolbar", s.Root)
	}
	if s.FilterBoxes != 0 || s.Switches != 0 {
		t.Errorf("toolbar drew %d filter boxes and %d switch pills, want neither", s.FilterBoxes, s.Switches)
	}
	if len(s.Stories) != 0 || s.List != "" || s.Footers != 0 || len(s.Columns) != 0 || s.Cards != 0 {
		t.Errorf("toolbar drew stories %+v, list %q, %d footers, %d columns, %d cards", s.Stories, s.List, s.Footers, len(s.Columns), s.Cards)
	}
	for _, c := range r.Calls {
		if strings.HasPrefix(c, "story list") || strings.HasPrefix(c, "version") {
			t.Errorf("toolbar ran %q", c)
		}
	}
}

func TestPanelPhaseSelectionDrivesTheList(t *testing.T) {
	file := filepath.Join(t.TempDir(), "store.json")
	bar := func(scenario string) panelSnap {
		r := runPanel(t, panelCase{scenario: scenario, storeFile: file, board: boardColumns, toolbar: true})
		return r.Snaps[len(r.Snaps)-1]
	}
	list := func() panelSnap {
		r := runPanel(t, panelCase{scenario: "still", storeFile: file, board: boardColumns, version: "satelle 1.0.0"})
		return r.Snaps[0]
	}
	s := bar("pick-build")
	if _, _, sel := phaseCounts(s); sel != "phase-build" || s.Store["phase:s1"] != "build" {
		t.Fatalf("after picking build: selected %q, store %v", sel, s.Store)
	}
	s = list()
	if got := storyIDs(s); got != "sto_b" {
		t.Errorf("list with build picked = %q, want sto_b", got)
	}
	if len(s.Stories) == 1 && (!strings.Contains(s.Stories[0].Text, "repo:web") || !strings.Contains(s.Stories[0].Text, "in_progress")) {
		t.Errorf("row = %q, want today's list form with its chips", s.Stories[0].Text)
	}
	if s.Root != "satelle" || len(s.Columns) != 0 || s.Cards != 0 || footerOf(t, s) != "satelle 1.0.0" {
		t.Errorf("board list root %q drew %d columns and %d cards", s.Root, len(s.Columns), s.Cards)
	}
	if len(s.Phases) != 0 || s.Chip != "mode-active" || s.FilterBoxes != 1 {
		t.Errorf("board list: phases %v, chip %q, %d filter boxes; want no phase chips and the list's own filter and switch", s.Phases, s.Chip, s.FilterBoxes)
	}
	noLocalState(t, "after picking build", s)
	s = bar("pick-build")
	if _, _, sel := phaseCounts(s); sel != "" || s.Store["phase:s1"] != "" {
		t.Fatalf("picking build again: selected %q, store %v", sel, s.Store)
	}
	if got := storyIDs(list()); got != "sto_d1,sto_b,sto_o" {
		t.Errorf("list with no phase picked = %q, want every phase active allows", got)
	}
	runPanel(t, panelCase{scenario: "all-mode", storeFile: file, board: boardColumns, version: "satelle 1.0.0"})
	if got := storyIDs(list()); got != "sto_d1,sto_d2,sto_b,sto_s,sto_o" {
		t.Errorf("list with all = %q, want every story", got)
	}
}

func TestPanelListFollowsToolbar(t *testing.T) {
	r := runPanel(t, panelCase{scenario: "follow", board: boardColumns})
	if len(r.Snaps) != 3 {
		t.Fatalf("driver rendered %d times, want 3", len(r.Snaps))
	}
	if got := storyIDs(r.Snaps[0]); got != "sto_d1,sto_b,sto_o" {
		t.Errorf("before = %q", got)
	}
	if got := storyIDs(r.Snaps[1]); got != "sto_d1" {
		t.Errorf("after the toolbar picked design = %q, want sto_d1", got)
	}
	if got := storyIDs(r.Snaps[2]); got != "sto_d1,sto_d2" || r.Snaps[2].Mode != "all" {
		t.Errorf("after the toolbar switched to all = %q (mode %q), want sto_d1,sto_d2", got, r.Snaps[2].Mode)
	}
	if slices.Contains(r.Intervals, 300) {
		t.Errorf("intervals = %v, want no 300ms poll: herdr re-renders every copy on setShared", r.Intervals)
	}
	if open, all := boardCalls(r); open == 0 || all == 0 {
		t.Errorf("calls = %v, want a reload without --open after the switch", r.Calls)
	}
}

func TestPanelWithoutBoardKeepsTheList(t *testing.T) {
	r := runPanel(t, panelCase{version: "satelle 1.0.0", stories: spaceStories})
	s := r.Snaps[0]
	if got := storyIDs(s); got != "sto_a,sto_b" {
		t.Errorf("stories = %q, want the list", got)
	}
	if s.Root != "satelle" || len(s.Phases) != 0 || s.Chip != "mode-active" {
		t.Errorf("list look: root %q, phases %v, chip %q; want satelle, no toolbar, mode-active", s.Root, s.Phases, s.Chip)
	}
	if len(s.Columns) != 0 || s.Cards != 0 {
		t.Errorf("list placement drew %d columns and %d cards", len(s.Columns), s.Cards)
	}
	for _, c := range r.Calls {
		if strings.HasPrefix(c, "story board") {
			t.Errorf("list placement ran %q", c)
		}
	}
}

const detailRoute = `{"status":"in_progress","states":[{"name":"backlog","start":true},{"name":"in_progress","current":true},{"name":"review"},{"name":"done","terminal":true}],` +
	`"transitions":[{"from":["backlog"],"to":"in_progress"},{"from":["in_progress"],"to":"review"},{"from":["review"],"to":"done"}]}`

func detailStory(status string, attachments ...string) string {
	atts := make([]string, 0, len(attachments))
	for _, a := range attachments {
		atts = append(atts, `{"name":"`+a+`","media_type":"text/markdown"}`)
	}
	return `{"id":"sto_b","title":"Build story","status":"` + status + `","repo":"web","workflow":"delivery",` +
		`"body":"The build story body.","criteria":["Given one, then first","Given two, then second"],` +
		`"attachments":[` + strings.Join(atts, ",") + `],"updated_at":"2026-01-03T00:00:00Z"}`
}

func detailLedger(n int) string {
	events := make([]string, 0, n)
	for i := 1; i <= n; i++ {
		events = append(events, fmt.Sprintf(`{"kind":"test.event%02d","at":"2026-01-%02dT00:00:00Z","actor":"someone","payload":{"n":%d}}`, i, i, i))
	}
	return "[" + strings.Join(events, ",") + "]"
}

func detailCase(scenario string) panelCase {
	return panelCase{scenario: scenario, board: listControlColumns, seed: `{"phase:s1":"build"}`, version: "satelle 1.0.0",
		storyJSON: detailStory("in_progress", "plan", "review"), route: detailRoute, ledger: detailLedger(12)}
}

func TestPanelSelectingAStoryOpensItsDetail(t *testing.T) {
	r := runPanel(t, detailCase("open-back"))
	if len(r.Snaps) != 4 {
		t.Fatalf("driver rendered %d times, want 4", len(r.Snaps))
	}
	s := r.Snaps[2]
	if s.Details != 1 || s.Detail == nil || s.State != "in_progress" {
		t.Fatalf("after selecting sto_b: %d detail views in state %q, want 1 in in_progress", s.Details, s.State)
	}
	for _, want := range []string{"Build story", "sto_b", "repo:web", "in_progress", "The build story body.", "Given one, then first",
		"Given two, then second", "plan", "review", "← Back"} {
		if !strings.Contains(*s.Detail, want) {
			t.Errorf("detail = %q, lacks %q", *s.Detail, want)
		}
	}
	if len(s.Steps) == 0 {
		t.Error("the detail draws no workflow progress step chips")
	}
	if !slices.Equal(s.Attachments, []string{"attachment-sto_b-plan", "attachment-sto_b-review"}) {
		t.Errorf("attachments = %v, want plan and review", s.Attachments)
	}
	if len(s.Events) != 10 {
		t.Fatalf("event rows = %d, want the 10 most recent", len(s.Events))
	}
	if !strings.Contains(s.Events[0].Text, "test.event12") || !strings.Contains(s.Events[9].Text, "test.event03") {
		t.Errorf("events run %q .. %q, want newest (event12) first down to event03", s.Events[0].Text, s.Events[9].Text)
	}
	for _, e := range s.Events {
		if strings.Contains(e.Text, "test.event01") || strings.Contains(e.Text, "test.event02") {
			t.Errorf("event row %q is older than the 10 most recent", e.Text)
		}
	}
	if len(r.Runs) != 0 {
		t.Errorf("runs = %+v, want no herdr command (the detail opens in the panel)", r.Runs)
	}

	r = runPanel(t, panelCase{board: listControlColumns, story: "sto_b", storyJSON: detailStory("in_progress", "plan"), route: detailRoute})
	if s := r.Snaps[0]; s.Details != 1 || !strings.Contains(*s.Detail, "Build story") {
		t.Errorf("story prop: %d detail views, want sto_b's detail open", s.Details)
	}
}

func TestPanelBackKeepsTheListState(t *testing.T) {
	r := runPanel(t, detailCase("open-back"))
	if len(r.Snaps) != 4 {
		t.Fatalf("driver rendered %d times, want 4", len(r.Snaps))
	}
	before, back := r.Snaps[1], r.Snaps[3]
	if got := storyIDs(before); got != "sto_k,sto_b" {
		t.Fatalf("list before = %q, want build's sto_k,sto_b under filter sto_ and all", got)
	}
	if back.Details != 0 {
		t.Errorf("after Back: %d detail views, want none", back.Details)
	}
	if back.Chip != before.Chip || back.Filter != before.Filter || storyIDs(back) != storyIDs(before) {
		t.Errorf("after Back: chip %q filter %q stories %q, want %q %q %q", back.Chip, back.Filter, storyIDs(back), before.Chip, before.Filter, storyIDs(before))
	}
	for _, k := range []string{"phase:s1", "mode:s1", "filter:s1"} {
		if back.Store[k] != before.Store[k] {
			t.Errorf("after Back: store[%s] = %q, want %q", k, back.Store[k], before.Store[k])
		}
	}
	for i, s := range r.Snaps[1:] {
		if s.Lists != 1 {
			t.Errorf("snap %d: %d satelle-list elements, want the list kept mounted (its scroll position kept)", i+1, s.Lists)
		}
	}
}

func TestPanelCopyIsItsOwnAction(t *testing.T) {
	r := runPanel(t, detailCase("copy"))
	if len(r.Snaps) != 3 {
		t.Fatalf("driver rendered %d times, want 3", len(r.Snaps))
	}
	copied, opened := r.Snaps[1], r.Snaps[2]
	if !slices.Equal(copied.Clipboard, []string{"sto_b"}) || copied.Details != 0 {
		t.Errorf("after copy: clipboard %v, %d detail views; want [sto_b] and no detail", copied.Clipboard, copied.Details)
	}
	label := ""
	for _, c := range copied.CopyLabels {
		if c.ID == "copy-sto_b" {
			label = c.Text
		}
	}
	if label != "copied" {
		t.Errorf("copy-sto_b label = %q, want copied", label)
	}
	for _, c := range r.Snaps[0].CopyLabels {
		if c.Text != "copy" {
			t.Errorf("%s label = %q, want copy", c.ID, c.Text)
		}
	}
	if !slices.Equal(opened.Clipboard, []string{"sto_b"}) || opened.Details != 1 {
		t.Errorf("after selecting: clipboard %v, %d detail views; want the clipboard unchanged and the detail open", opened.Clipboard, opened.Details)
	}
}

func TestPanelDetailRefreshesFromTheLedger(t *testing.T) {
	c := detailCase("detail-refresh")
	c.nextStory = detailStory("review", "plan", "review", "pr-review")
	c.nextLedger = strings.TrimSuffix(detailLedger(12), "]") + `,{"kind":"item.transitioned","at":"2026-01-13T00:00:00Z","actor":"someone","payload":{"from":"in_progress","to":"review"}}]`
	r := runPanel(t, c)
	if len(r.Snaps) != 3 {
		t.Fatalf("driver rendered %d times, want 3", len(r.Snaps))
	}
	first := slices.Index(r.Calls, "story get sto_b --json")
	if first < 0 || slices.ContainsFunc(r.Calls[:first], func(c string) bool { return strings.HasPrefix(c, "ledger list") }) {
		t.Errorf("calls = %v, want no detail load before the story is selected", r.Calls)
	}
	s := r.Snaps[2]
	if s.Details != 1 || s.State != "review" {
		t.Fatalf("after the refresh: %d detail views in state %q, want sto_b's detail open in review", s.Details, s.State)
	}
	if !slices.Contains(s.Attachments, "attachment-sto_b-pr-review") {
		t.Errorf("refreshed attachments = %v, want pr-review", s.Attachments)
	}
	if len(s.Events) == 0 || !strings.Contains(s.Events[0].Text, "item.transitioned") || !strings.Contains(s.Events[0].Text, "in_progress → review") {
		t.Errorf("newest event = %+v, want the in_progress → review transition first", s.Events)
	}
	if before := r.Snaps[1]; before.State != "in_progress" || slices.Contains(before.Attachments, "attachment-sto_b-pr-review") {
		t.Errorf("detail before the ledger change: state %q, attachments %v", before.State, before.Attachments)
	}
	gets, ledgers := 0, 0
	for _, call := range r.Calls {
		switch call {
		case "story get sto_b --json":
			gets++
		case "ledger list sto_b --json":
			ledgers++
		}
	}
	if gets < 2 || ledgers < 2 {
		t.Errorf("calls = %v, want story get and ledger list for sto_b re-run on refresh", r.Calls)
	}
	if len(r.Runs) != 0 {
		t.Errorf("runs = %+v, want no herdr command", r.Runs)
	}
}

func TestPanelToolbarAndListShareState(t *testing.T) {
	r := runPanel(t, panelCase{scenario: "pair", board: boardColumns, version: "satelle 1.0.0", copies: []string{"toolbar", "board"}})
	if len(r.Snaps) != 15 {
		t.Fatalf("driver rendered %d times, want 15", len(r.Snaps))
	}
	at := func(i int, view string) panelSnap {
		t.Helper()
		if r.Snaps[i].View != view {
			t.Fatalf("snap %d is of %q, want %q", i, r.Snaps[i].View, view)
		}
		return r.Snaps[i]
	}
	for _, c := range []struct {
		label, counts string
		i             int
	}{
		{"the list filtered epic:remotes", "1,0,0,0", 1},
		{"the list switched to all", "2,1,1,1", 3},
		{"the list switched back to active", "1,1,0,1", 5},
	} {
		if _, counts, _ := phaseCounts(at(c.i, "toolbar")); counts != c.counts {
			t.Errorf("toolbar after %s: counts %s, want %s", c.label, counts, c.counts)
		}
	}
	if open, all := boardCalls(r); open == 0 || all == 0 {
		t.Errorf("calls = %v, want the toolbar to reload without --open after the list's switch to all", r.Calls)
	}
	if got := storyIDs(at(7, "board")); got != "sto_b" {
		t.Errorf("list after the toolbar picked build = %q, want sto_b", got)
	}
	if _, _, sel := phaseCounts(at(8, "toolbar")); sel != "phase-build" {
		t.Errorf("toolbar after picking build: selected %q, want phase-build", sel)
	}
	if got := storyIDs(at(9, "board")); got != "sto_d1,sto_b,sto_o" {
		t.Errorf("list after the toolbar picked build again = %q, want every active story", got)
	}
	if _, _, sel := phaseCounts(at(10, "toolbar")); sel != "" {
		t.Errorf("toolbar after picking build again: selected %q, want none", sel)
	}
	if _, _, sel := phaseCounts(at(11, "toolbar")); sel != "" {
		t.Errorf("toolbar in s2: selected %q, want none", sel)
	}
	wantSpace(t, "list in s2", at(12, "board"), "mode-active", "", "sto_d1,sto_b,sto_o")
	if _, _, sel := phaseCounts(at(13, "toolbar")); sel != "phase-build" {
		t.Errorf("toolbar back in s1: selected %q, want phase-build", sel)
	}
	last := at(14, "board")
	wantSpace(t, "list back in s1", last, "mode-active", "sto_b", "sto_b")
	if _, ok := last.Store["phase:s2"]; ok || last.Store["phase:s1"] != "build" || last.Store["mode:s2"] != "all" || last.Store["filter:s1"] != "sto_b" {
		t.Errorf("shared store = %v, want phase:s1=build, filter:s1=sto_b, mode:s2=all and no phase:s2", last.Store)
	}
	noLocalState(t, "paired copies", last)
}
