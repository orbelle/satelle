//go:build unix

package herdr

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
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
      if (k === "on_key_down") return (f) => { node.key = f; return p; };
      if (k === "cursor_pointer") return () => { node.pointer = true; return p; };
      if (k === "selectable") return (v) => { node.selectable = v; return p; };
      if (k === "hover") return (f) => {
        if (typeof f === "function") {
          const st = new Proxy(function () {}, { get(_, m) {
            if (m === "then") return undefined;
            if (m === "underline") return () => { node.underline = true; return st; };
            return () => st;
          } });
          f(st);
        }
        return p;
      };
      return () => p;
    },
  });
  return p;
}
export const div = () => el();
`

const panelBase = `import { el } from "./gpui-kit.mjs";
const flex = (dir) => { const p = el(); p.__node.dir = dir; return p; };
export const v_flex = () => flex("v");
export const h_flex = () => flex("h");
export const InputState = {
  new: () => {
    if (globalThis.__rendering) throw new Error("InputState.new(...) cannot run during render; create state in init() or in an event handler");
    const made = (globalThis.__inputs ??= { made: 0, released: 0, misuse: 0 });
    made.made++;
    let value = "";
    const on = {};
    const h = {
      __released: false,
      on(ev, fn) { on[ev] = fn; },
      value: () => value,
      set_value(v) { if (h.__released) made.misuse++; value = v; },
      __type(v, cx) { if (h.__released) made.misuse++; value = v; on.change?.({}, cx); },
      __focus(cx) { on.focus?.({}, cx); },
      release() { if (h.__released) { made.misuse++; return; } h.__released = true; made.released++; },
    };
    return h;
  },
};
export const Input = { new: () => el() };
export const Scrollbar = { vertical: () => el() };
export const TextView = { markdown: (id, md) => {
  const p = el().id(id);
  p.__node.textView = true;
  p.__node.md = md;
  return p.child(String(md).replace(/  \n/g, "\n").replace(/\\([!-\/:-@\[-\x60{-~])/g, "$1"));
} };
`

const panelHerdr = `import { execFile } from "node:child_process";
import fs from "node:fs";
export const spaces = () => globalThis.__spaces ?? [];
export const panes = () => [];
export const focused = () => null;
const watch = process.env.PANEL_WATCH || undefined;
export const props = () => ({ folder: process.env.PANEL_FOLDER, story: process.env.PANEL_STORY || undefined, watch: watch && watch.startsWith("[") ? JSON.parse(watch) : watch,
  board: process.env.PANEL_BOARD === "1" });
export const checking = () => false;
export const shared = (k) => (globalThis.__shared ??= {})[k];
export const setShared = (k, v) => { (globalThis.__shared ??= {})[k] = v; };
export const theme = () => new Proxy({}, { get: (_, k) => k });
export const run = (cmd, args) => { (globalThis.__runs ??= []).push({ cmd, id: args?.id }); };
export const watchFolder = (dir) => { (globalThis.__watched ??= []).push(dir); return Promise.reject(new Error("stub: no folder watch")); };
export function exec(cmd, args, opts) {
  if (cmd === "satelle" && (args ?? []).includes("--wait")) {
    if (process.env.FAKE_LOG) fs.appendFileSync(process.env.FAKE_LOG, args.join(" ") + "\n");
    return new Promise((resolve) => (globalThis.__waits ??= []).push(resolve));
  }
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
import { InputState } from "./gpui-base.mjs";
import { local } from "./storage.mjs";
import fs from "node:fs";
const storeFile = process.env.STORE_FILE;
const store = storeFile && fs.existsSync(storeFile) ? JSON.parse(fs.readFileSync(storeFile, "utf8")) : JSON.parse(process.env.STORE_SEED || "{}");
globalThis.__shared = store;
const put = (k, v) => { store[k] = v; };
const pending = new Set(), intervals = [], timers = [], afters = [];
const cx = {
  spawn(fn) { const p = Promise.resolve().then(() => fn(cx)); pending.add(p); p.finally(() => pending.delete(p)).catch(() => {}); return p; },
  notify() {}, stop_propagation() {}, write_to_clipboard(v) { (globalThis.__clip ??= []).push(v); },
  timer: { every(ms, fn) { intervals.push(ms); timers.push({ ms, fn }); }, after(ms, fn) { afters.push({ ms, fn }); } },
  focus_handle: () => ({ focus() {} }),
};
if (process.env.PANEL_OPEN_URL === "1") cx.open_url = (u) => { (globalThis.__opened ??= []).push(u); };
const held = () => (globalThis.__waits ?? []).length;
const settle = async () => { while (pending.size > held()) await new Promise((r) => setImmediate(r)); };
const wake = async (result) => { const w = (globalThis.__waits ?? []).shift(); if (!w) throw new Error("no waiting satelle process to wake"); w(result); await settle(); };
const logged = () => process.env.FAKE_LOG && fs.existsSync(process.env.FAKE_LOG) ? fs.readFileSync(process.env.FAKE_LOG, "utf8").split("\n").filter(Boolean).length : 0;
const fire = async () => { for (const a of afters.splice(0)) a.fn(cx); await settle(); };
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
const press = async (view, key) => {
  const root = view.render(cx).__node;
  if (!root.key) throw new Error("the panel frame takes no key");
  root.key({ key }, cx);
  await settle();
};
const outline = (n) => ({ id: n.id, dir: n.dir ?? "", text: text(n), kids: n.kids.filter((k) => k && k.kids).map(outline) });
const named = (root, pred) => find(root, (n) => typeof n.id === "string" && pred(n.id)).map((n) => ({ id: n.id, text: text(n), color: n.color }));
const heldInputs = {};
const inputCounts = () => { const c = globalThis.__inputs ?? { made: 0, released: 0, misuse: 0 }; return { made: c.made, released: c.released, misuse: c.misuse, live: c.made - c.released }; };
const rowIdsOf = (view) => [...new Set([...(view.mineRows ?? []), ...(view.everyoneRows ?? [])].map((row) => row.id))].sort();
const snap = (view, label) => {
  const root = view.render(cx).__node;
  const rowIds = rowIdsOf(view);
  const footer = find(root, (n) => n.id === "satelle-footer");
  const approvals = find(root, (n) => n.id === "satelle-approvals");
  return {
    tabs: find(root, (n) => typeof n.id === "string" && n.id.startsWith("tab-") && n.bg).map((n) => n.id).join(","),
    approvalsCount: find(root, (n) => n.id === "approvals-count").map(text)[0] ?? null,
    asked: find(root, (n) => typeof n.id === "string" && n.id.startsWith("asked-") && n.bg).map((n) => n.id).join(","),
    reqScope: find(root, (n) => typeof n.id === "string" && n.id.startsWith("reqscope-") && n.bg).map((n) => n.id).join(","),
    approvals: approvals.length ? text(approvals[0]) : null,
    project: find(root, (n) => n.id === "satelle-project").map(text).join(""),
    synced: find(root, (n) => n.id === "satelle-synced").map(text)[0] ?? null,
    stale: find(root, (n) => n.id === "satelle-stale").map(text)[0] ?? null,
    requests: named(root, (id) => id.startsWith("request-")),
    nodes: approvals.length ? named(approvals[0], () => true) : [],
    cardCols: Object.fromEntries(find(root, (n) => typeof n.id === "string" && n.id.startsWith("cardcol-")).map((n) => [n.id, outline(n)])),
    noteBoxes: Object.fromEntries(Object.entries(view.noteInputs ?? {}).map(([k, v]) => [k, v.value()])),
    commentBoxes: Object.fromEntries(Object.entries(view.commentInputs ?? {}).map(([k, v]) => [k, v.value()])),
    inputs: inputCounts(),
    rows: rowIds.length,
    rowIds: rowIds.join(","),
    held: Object.fromEntries(Object.entries(heldInputs).map(([k, h]) => [k, { note: h.note?.__released === true, comment: h.comment?.__released === true }])),
    selected: view.selected ?? null,
    expanded: view.expanded ?? null,
    typing: Boolean(view.typing),
    opened: [...(globalThis.__opened ?? [])],
    view: label ?? "",
    callsAt: logged(),
    root: root.id,
    mode: view.mode,
    groups: find(root, (n) => typeof n.id === "string" && n.id.startsWith("grouped-")).map((n) => {
      const name = n.id.slice("grouped-".length), head = find(n, (k) => k.id === "group-" + name)[0], count = find(n, (k) => k.id === "group-count-" + name)[0];
      return { id: "group-" + name, text: head ? text(head) : "", count: count ? text(count) : "", countColor: count?.color ?? "", folded: Boolean(head) && text(head).startsWith("▸"),
        rows: find(n, (k) => typeof k.id === "string" && k.id.startsWith("story-")).map((k) => k.id.slice("story-".length)) };
    }),
    headers: find(root, (n) => typeof n.id === "string" && n.id.startsWith("group-") && !n.id.startsWith("group-count-")).length,
    states: Object.fromEntries(find(root, (n) => typeof n.id === "string" && n.id.startsWith("state-")).map((n) => [n.id.slice("state-".length), text(n)])),
    phasesOf: Object.fromEntries(find(root, (n) => typeof n.id === "string" && n.id.startsWith("row-phase-")).map((n) => [n.id.slice("row-phase-".length), text(n)])),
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
    reqFilter: view.reqInput?.value() ?? null,
    filterBoxes: find(root, (n) => n.id === "satelle-filter").length,
    switches: find(root, (n) => typeof n.id === "string" && n.id.startsWith("mode-")).length,
    viewChip: find(root, (n) => typeof n.id === "string" && n.id.startsWith("view-") && n.bg).map((n) => n.id).join(","),
    viewSwitches: find(root, (n) => typeof n.id === "string" && n.id.startsWith("view-")).length,
    mine: find(root, (n) => n.id === "mine").map((n) => n.bg ? "on" : "off").join(","),
    mineSwitches: find(root, (n) => n.id === "mine").length,
    showEmpty: find(root, (n) => n.id === "show-empty").map((n) => n.bg ? "on" : "off").join(","),
    byRepo: find(root, (n) => n.id === "by-repo").map((n) => n.bg ? "on" : "off").join(","),
    byRepoSwitches: find(root, (n) => n.id === "by-repo").length,
    repos: find(root, (n) => typeof n.id === "string" && n.id.startsWith("repogroup-")).map((n) => {
      const name = n.id.slice("repogroup-".length), head = find(n, (k) => k.id === "repohead-" + name)[0], count = find(n, (k) => k.id === "repo-count-" + name)[0];
      return { id: n.id, count: count ? text(count) : "", folded: Boolean(head) && text(head).startsWith("▸"),
        groups: find(n, (k) => typeof k.id === "string" && k.id.startsWith("grouped-")).map((k) => "group-" + k.id.slice("grouped-".length)),
        rows: find(n, (k) => typeof k.id === "string" && k.id.startsWith("story-")).map((k) => k.id.slice("story-".length)) };
    }),
    clear: find(root, (n) => n.id === "satelle-filter-clear").map(text),
    detail: find(root, (n) => n.id === "satelle-detail").map(text)[0] ?? null,
    details: find(root, (n) => n.id === "satelle-detail").length,
    state: find(root, (n) => n.id === "detail-state").map(text).join(""),
    lists: find(root, (n) => n.id === "satelle-list").length,
    attachments: find(root, (n) => typeof n.id === "string" && n.id.startsWith("attachment-")).map((n) => n.id),
    events: find(root, (n) => typeof n.id === "string" && n.id.startsWith("event-")).map((n) => ({ id: n.id, text: text(n) })),
    clipboard: [...(globalThis.__clip ?? [])],
    ids: find(root, (n) => typeof n.id === "string" && (n.id.startsWith("id-") || n.id === "detail-id")).map((n) => ({ id: n.id, text: text(n),
      pointer: Boolean(n.pointer), underline: Boolean(n.underline), click: Boolean(n.click) })),
    copyControls: [...find(root, (n) => typeof n.id === "string" && n.id.includes("copy")).map((n) => n.id),
      ...find(root, (n) => n.kids.some((k) => k === "copy")).map((n) => "<" + text(n) + ">")],
    steps: counted(root, "step-"),
    gates: counted(root, "gate-"),
    textViews: find(root, (n) => n.textView).map((n) => ({ id: n.id, md: n.md, selectable: n.selectable === true })),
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
  async "list-controls"(view) {
    for (const words of ["sto_ep", "build", "plan", "epic:remotes"]) {
      view.input.__type(words, cx);
      out.snaps.push(snap(view));
    }
    view.input.__type("", cx);
    await click(view, "mode-all");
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
  async "id-copy"(view) {
    await click(view, "id-sto_b");
    out.snaps.push(snap(view));
    await fire();
    out.snaps.push(snap(view));
    await click(view, "story-sto_b");
    out.snaps.push(snap(view));
    await click(view, "detail-id");
    out.snaps.push(snap(view));
    await fire();
    out.snaps.push(snap(view));
    await click(view, "detail-back");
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
  async grouped(view) {
    view.input.__type("approved", cx);
    out.snaps.push(snap(view));
    view.input.__type("", cx);
    await click(view, "mode-all");
    out.snaps.push(snap(view));
  },
  async views(view) {
    await click(view, "view-working");
    out.snaps.push(snap(view));
    await enter(view, "s2");
    out.snaps.push(snap(view));
    await enter(view, "s1");
    out.snaps.push(snap(view));
  },
  async fold(view) {
    await click(view, "group-plan");
    out.snaps.push(snap(view));
    await enter(view, "s2");
    out.snaps.push(snap(view));
    await enter(view, "s1");
    out.snaps.push(snap(view));
    await click(view, "group-plan");
    out.snaps.push(snap(view));
  },
  async "fold-set"(view) {
    await click(view, "group-plan");
    out.snaps.push(snap(view));
  },
  async mine(view) {
    await click(view, "mine");
    out.snaps.push(snap(view));
    await click(view, "mine");
    out.snaps.push(snap(view));
  },
  async "mine-all"(view) {
    await click(view, "mode-all");
    await click(view, "mine");
    out.snaps.push(snap(view));
  },
  async "mine-set"(view) {
    await click(view, "mine");
    out.snaps.push(snap(view));
  },
  async "mine-spaces"(view) {
    await click(view, "mine");
    out.snaps.push(snap(view));
    await enter(view, "s2");
    out.snaps.push(snap(view));
    await enter(view, "s1");
    out.snaps.push(snap(view));
  },
  async steps(view) {
    for (const [verb, arg, more] of JSON.parse(process.env.STEPS || "[]")) {
      if (verb === "click") await click(view, arg);
      else if (verb === "press") await press(view, arg);
      else if (verb === "tick") await tick(arg);
      else if (verb === "fire") await fire();
      else if (verb === "type") { view.render(cx); view.noteInputs[arg].__type(more, cx); }
      else if (verb === "typecomment") { view.render(cx); view.commentInputs[arg].__type(more, cx); }
      else if (verb === "focus") { view.render(cx); view.noteInputs[arg].__focus(cx); }
      else if (verb === "filter") { view.render(cx); view.reqInput.__type(arg, cx); }
      else if (verb === "write") fs.writeFileSync(process.env[arg], more);
      else if (verb === "snap") out.snaps.push(snap(view, arg));
      else if (verb === "wake") await wake({ code: 0, stdout: fs.readFileSync(process.env.FAKE_BOARD, "utf8"), stderr: "" });
      else if (verb === "failwait") await wake({ code: 1, stdout: "", stderr: "satelle: wait broke" });
      else if (verb === "enter") await enter(view, arg);
      else if (verb === "cd") { process.env.PANEL_FOLDER = process.env[arg]; await rendered(view); }
      else if (verb === "hold") heldInputs[arg] = { note: view.noteInputs[arg], comment: view.commentInputs[arg] };
      else if (verb === "scope") { view.setReqScope(arg, cx); await settle(); }
      else if (verb === "asked") { view.setAsked(arg, cx); await settle(); }
      else throw new Error("unknown step " + verb);
    }
  },
  async churn(view) {
    const sets = JSON.parse(process.env.CHURN_SETS), load = (set) => { fs.writeFileSync(process.env.FAKE_REQ_MINE, set.mine); fs.writeFileSync(process.env.FAKE_REQUESTS, set.everyone); };
    const go = async (folder) => { process.env.PANEL_FOLDER = process.env[folder]; await rendered(view); await settle(); };
    process.env.PANEL_FOLDER = process.env.PANEL_REPO;
    load(sets[0]);
    await click(view, "tab-approvals");
    out.churn = [];
    for (let i = 0; i < Number(process.env.CHURN); i++) {
      load(sets[i % sets.length]);
      view.setReqScope(view.reqScope === "all" ? "active" : "all", cx);
      view.setAsked(view.asked === "mine" ? "everyone" : "mine", cx);
      await go("PANEL_ELSEWHERE");
      const awayRows = rowIdsOf(view).length;
      await go("PANEL_REPO");
      const ids = rowIdsOf(view), c = inputCounts();
      out.churn.push({ live: c.live, misuse: c.misuse, rows: ids.length, awayRows, ids: ids.join(",") });
    }
  },
  async "render-guard"() {
    globalThis.__rendering = true;
    try { InputState.new({}); out.guard = "none"; } catch (e) { out.guard = String(e.message); } finally { globalThis.__rendering = false; }
  },
  async "mine-pull"(view) {
    globalThis.__shared["mine:s1"] = "on";
    await rendered(view);
    out.snaps.push(snap(view));
  },
};
const out = { snaps: [], intervals, threw: false, sameView: false };
try {
  if (process.env.SCENARIO) globalThis.__spaces = [{ id: "s1", active: true, tabs: [] }, { id: "s2", active: false, tabs: [] }];
  const view = new Satelle();
  const draw = view.render.bind(view);
  view.render = (cx) => { globalThis.__rendering = true; try { return draw(cx); } finally { globalThis.__rendering = false; } };
  view.init({}, cx);
  await settle();
  if (process.env.PANEL_WATCH) {
    await scenarios[process.env.SCENARIO]?.(view);
    out.runs = globalThis.__runs ?? [];
    throw "watcher";
  }
  out.snaps.push(snap(view));
  if (process.env.NEXT_VERSION) {
    fs.writeFileSync(process.env.FAKE_VERSION_FILE, process.env.NEXT_VERSION + "\n");
    const before = view;
    view.refresh(cx);
    await settle();
    out.snaps.push(snap(view));
    out.sameView = before === view;
  }
  await scenarios[process.env.SCENARIO]?.(view);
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
if [ -e .ungoverned ] && [ "$1" != version ]; then echo "satelle: no satelle repository here" >&2; exit 1; fi
case "$1" in
version)
  if [ "${FAKE_VERSION_CODE:-0}" != 0 ]; then echo "satelle: version broke" >&2; exit "$FAKE_VERSION_CODE"; fi
  cat "$FAKE_VERSION_FILE"; exit 0 ;;
story)
  if [ "$FAKE_MINE_REFUSE" = 1 ]; then for a in "$@"; do if [ "$a" = --mine ]; then echo "satelle: --mine needs a satelle login: run satelle login" >&2; exit 1; fi; done; fi
  if [ "$2" = route ]; then cat "$FAKE_ROUTE"; exit 0; fi
  if [ "$2" = get ]; then cat "$FAKE_STORY"; exit 0; fi
  if [ "$2" = board ]; then cat "$FAKE_BOARD"; exit 0; fi
  for a in "$@"; do if [ "$a" = --parent ]; then cat "$FAKE_CHILDREN"; exit 0; fi; done
  cat "$FAKE_STORIES"; exit 0 ;;
ledger) cat "$FAKE_LEDGER"; exit 0 ;;
status) cat "$FAKE_STATUS"; exit 0 ;;
request)
  mine=
  for a in "$@"; do if [ "$a" = --mine ]; then mine=1; fi; done
  case "$2" in
  list)
    if [ -n "$mine" ] && [ "$FAKE_MINE_REFUSE" = 1 ]; then echo "satelle: --mine needs a satelle login: run satelle login" >&2; exit 1; fi
    if [ -n "$mine" ]; then cat "$FAKE_REQ_MINE"; exit 0; fi
    cat "$FAKE_REQUESTS"; exit 0 ;;
  answer)
    echo "as-person argc=$# SATELLE_SESSION=${SATELLE_SESSION-unset}" >> "$FAKE_LOG"
    if [ -n "$FAKE_ANSWER_REFUSE" ]; then echo "satelle: $FAKE_ANSWER_REFUSE" >&2; exit 1; fi
    if [ -n "$FAKE_REQ_MINE_ANSWERED" ]; then cat "$FAKE_REQ_MINE_ANSWERED" > "$FAKE_REQ_MINE"; fi
    if [ -n "$FAKE_REQUESTS_ANSWERED" ]; then cat "$FAKE_REQUESTS_ANSWERED" > "$FAKE_REQUESTS"; fi
    printf '%s' "$FAKE_ACT_LINE"; exit 0 ;;
  note)
    echo "as-person argc=$# SATELLE_SESSION=${SATELLE_SESSION-unset}" >> "$FAKE_LOG"
    if [ -n "$FAKE_NOTE_REFUSE" ]; then echo "satelle: $FAKE_NOTE_REFUSE" >&2; exit 1; fi
    printf '%s' "$FAKE_NOTE_LINE"; exit 0 ;;
  get) cat "$FAKE_REQ_GET"; exit 0 ;;
  esac
  exit 1 ;;
runtime)
  if [ "$2" = path ]; then echo "$FAKE_RUNTIME"; exit "${FAKE_RUNTIME_CODE:-0}"; fi
  exit 1 ;;
*) exit 1 ;;
esac
`

type panelTextView struct {
	ID         string `json:"id"`
	MD         string `json:"md"`
	Selectable bool   `json:"selectable"`
}

type panelSnap struct {
	Tabs           string                  `json:"tabs"`
	ApprovalsCount *string                 `json:"approvalsCount"`
	Asked          string                  `json:"asked"`
	ReqScope       string                  `json:"reqScope"`
	Approvals      *string                 `json:"approvals"`
	Project        string                  `json:"project"`
	Synced         *string                 `json:"synced"`
	Stale          *string                 `json:"stale"`
	Requests       []panelText             `json:"requests"`
	Nodes          []panelText             `json:"nodes"`
	CardCols       map[string]panelOutline `json:"cardCols"`
	NoteBoxes      map[string]string       `json:"noteBoxes"`
	CommentBoxes   map[string]string       `json:"commentBoxes"`
	Inputs         panelInputs             `json:"inputs"`
	Rows           int                     `json:"rows"`
	RowIDs         string                  `json:"rowIds"`
	Held           map[string]panelHeld    `json:"held"`
	Selected       *string                 `json:"selected"`
	Expanded       *string                 `json:"expanded"`
	Typing         bool                    `json:"typing"`
	Opened         []string                `json:"opened"`
	View           string                  `json:"view"`
	CallsAt        int                     `json:"callsAt"`
	Root           string                  `json:"root"`
	Mode           string                  `json:"mode"`
	Groups         []panelGroup            `json:"groups"`
	Headers        int                     `json:"headers"`
	States         map[string]string       `json:"states"`
	PhasesOf       map[string]string       `json:"phasesOf"`
	Footer         *string                 `json:"footer"`
	Footers        int                     `json:"footers"`
	Stories        []struct {
		ID   string `json:"id"`
		Text string `json:"text"`
	} `json:"stories"`
	Kids []struct {
		ID   string `json:"id"`
		Text string `json:"text"`
	} `json:"kids"`
	Columns        []panelColumn                `json:"columns"`
	Cards          int                          `json:"cards"`
	Nested         map[string]string            `json:"nested"`
	Rails          map[string]panelRail         `json:"rails"`
	List           string                       `json:"list"`
	Chip           string                       `json:"chip"`
	Filter         string                       `json:"filter"`
	ReqFilter      string                       `json:"reqFilter"`
	FilterBoxes    int                          `json:"filterBoxes"`
	Switches       int                          `json:"switches"`
	ViewChip       string                       `json:"viewChip"`
	ViewSwitches   int                          `json:"viewSwitches"`
	Mine           string                       `json:"mine"`
	MineSwitches   int                          `json:"mineSwitches"`
	ShowEmpty      string                       `json:"showEmpty"`
	ByRepo         string                       `json:"byRepo"`
	ByRepoSwitches int                          `json:"byRepoSwitches"`
	Repos          []panelRepo                  `json:"repos"`
	Clear          []string                     `json:"clear"`
	Store          map[string]string            `json:"store"`
	Local          map[string]map[string]string `json:"local"`
	Steps          []panelStep                  `json:"steps"`
	Gates          []panelStep                  `json:"gates"`
	TextViews      []panelTextView              `json:"textViews"`
	Detail         *string                      `json:"detail"`
	Details        int                          `json:"details"`
	State          string                       `json:"state"`
	Lists          int                          `json:"lists"`
	Attachments    []string                     `json:"attachments"`
	Events         []panelText                  `json:"events"`
	Clipboard      []string                     `json:"clipboard"`
	IDs            []panelID                    `json:"ids"`
	CopyControls   []string                     `json:"copyControls"`
}

type panelInputs struct {
	Made     int `json:"made"`
	Released int `json:"released"`
	Misuse   int `json:"misuse"`
	Live     int `json:"live"`
}

type panelHeld struct {
	Note    bool `json:"note"`
	Comment bool `json:"comment"`
}

type panelChurn struct {
	Live     int    `json:"live"`
	Misuse   int    `json:"misuse"`
	Rows     int    `json:"rows"`
	AwayRows int    `json:"awayRows"`
	IDs      string `json:"ids"`
}

type panelID struct {
	ID        string `json:"id"`
	Text      string `json:"text"`
	Pointer   bool   `json:"pointer"`
	Underline bool   `json:"underline"`
	Click     bool   `json:"click"`
}

type panelOutline struct {
	ID   string         `json:"id"`
	Dir  string         `json:"dir"`
	Text string         `json:"text"`
	Kids []panelOutline `json:"kids"`
}

type panelText struct {
	ID    string `json:"id"`
	Text  string `json:"text"`
	Color string `json:"color"`
}

type panelGroup struct {
	ID         string   `json:"id"`
	Text       string   `json:"text"`
	Count      string   `json:"count"`
	CountColor string   `json:"countColor"`
	Folded     bool     `json:"folded"`
	Rows       []string `json:"rows"`
}

type panelRepo struct {
	ID     string   `json:"id"`
	Count  string   `json:"count"`
	Folded bool     `json:"folded"`
	Groups []string `json:"groups"`
	Rows   []string `json:"rows"`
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
	Snaps     []panelSnap  `json:"snaps"`
	Intervals []int        `json:"intervals"`
	Threw     bool         `json:"threw"`
	Error     string       `json:"error"`
	SameView  bool         `json:"sameView"`
	Runs      []panelCall  `json:"runs"`
	Watched   []string     `json:"watched"`
	Guard     string       `json:"guard"`
	Churn     []panelChurn `json:"churn"`
	Calls     []string     `json:"-"`
}

type panelCall struct {
	Cmd string `json:"cmd"`
	ID  string `json:"id"`
}

type panelCase struct {
	version          string
	versionCode      string
	stories          string
	next             string
	noSatelle        bool
	scenario         string
	storeFile        string
	seed             string
	story            string
	route            string
	ledger           string
	children         string
	checking         string
	watch            string
	runtime          string
	runtimeCode      string
	board            string
	storyJSON        string
	nextStory        string
	nextLedger       string
	shared           string
	mineRefuse       bool
	requests         string
	reqMine          string
	reqGet           string
	reqMineAnswered  string
	requestsAnswered string
	steps            string
	statusJSON       string
	elsewhere        bool
	env              []string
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

func runPanel(t *testing.T, c panelCase) panelRun {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	dir := t.TempDir()
	bin, empty, folder := filepath.Join(dir, "bin"), filepath.Join(dir, "empty"), filepath.Join(dir, "repo")
	elsewhere := filepath.Join(dir, "elsewhere")
	for _, d := range []string{bin, empty, folder, elsewhere} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(elsewhere, ".ungoverned"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if c.elsewhere {
		folder = elsewhere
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
	requestsFile, reqMineFile, reqGetFile := filepath.Join(dir, "requests.json"), filepath.Join(dir, "req-mine.json"), filepath.Join(dir, "req-get.json")
	statusFile := filepath.Join(dir, "status.json")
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
		requestsFile:                        orDefault(c.requests, "[]"),
		reqMineFile:                         orDefault(c.reqMine, "[]"),
		reqGetFile:                          orDefault(c.reqGet, "{}"),
		statusFile:                          orDefault(c.statusJSON, "{}"),
	}
	for name, body := range files {
		if err := os.WriteFile(name, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if env, err := exec.LookPath("env"); err == nil {
		if err := os.Symlink(env, filepath.Join(bin, "env")); err != nil {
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
	cmd.Env = []string{"PATH=" + path, "HOME=" + dir, "PANEL_FOLDER=" + folder, "PANEL_REPO=" + filepath.Join(dir, "repo"), "PANEL_ELSEWHERE=" + elsewhere,
		"FAKE_VERSION_FILE=" + versionFile, "FAKE_VERSION_CODE=" + code, "FAKE_STORIES=" + storiesFile, "NEXT_VERSION=" + c.next,
		"SCENARIO=" + c.scenario, "STORE_FILE=" + c.storeFile, "STORE_SEED=" + c.seed,
		"PANEL_STORY=" + c.story, "FAKE_ROUTE=" + routeFile, "FAKE_LEDGER=" + ledgerFile, "FAKE_CHILDREN=" + childrenFile,
		"PANEL_WATCH=" + c.watch, "FAKE_RUNTIME=" + c.runtime, "FAKE_RUNTIME_CODE=" + orDefault(c.runtimeCode, "0"),
		"FAKE_BOARD=" + boardFile, "FAKE_LOG=" + logFile, "FAKE_STORY=" + storyFile, "NEXT_STORY=" + c.nextStory, "NEXT_LEDGER=" + c.nextLedger,
		"FAKE_REQUESTS=" + requestsFile, "FAKE_REQ_MINE=" + reqMineFile, "FAKE_REQ_GET=" + reqGetFile,
		"FAKE_STATUS=" + statusFile, "TZ=UTC", "STEPS=" + c.steps, "SATELLE_SESSION=sess_test"}
	for env, body := range map[string]string{"FAKE_REQ_MINE_ANSWERED": c.reqMineAnswered, "FAKE_REQUESTS_ANSWERED": c.requestsAnswered} {
		if body == "" {
			continue
		}
		name := filepath.Join(dir, strings.ToLower(env)+".json")
		if err := os.WriteFile(name, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		cmd.Env = append(cmd.Env, env+"="+name)
	}
	cmd.Env = append(cmd.Env, c.env...)
	if c.board != "" {
		cmd.Env = append(cmd.Env, "PANEL_BOARD=1")
	}
	if c.mineRefuse {
		cmd.Env = append(cmd.Env, "FAKE_MINE_REFUSE=1")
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
			for _, kind := range []string{"phase:", "filter:", "mode:", "view:", "folded:", "mine:", "empty:", "tab:", "asked:", "reqscope:", "reqfilter:"} {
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
	r = runPanel(t, panelCase{checking: "true", board: phaseColumns})
	s = r.Snaps[0]
	if len(s.Groups) != 1 || s.Groups[0].ID != "group-sample" || s.Groups[0].Count != "[1]" || strings.Join(s.Groups[0].Rows, ",") != "sto_sample" {
		t.Errorf("checking grouped: groups %+v, want group-sample [1] holding the sample story", s.Groups)
	}
	if s.States["sto_sample"] != "middle" {
		t.Errorf("checking grouped: states %v, want the sample row labelled middle under the sample phase", s.States)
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

func TestPanelIsEmptyInAnUngovernedFolder(t *testing.T) {
	t.Run("stories and approvals are empty", func(t *testing.T) {
		x := waitingReq("req_x", nil)
		r := runPanel(t, panelCase{scenario: "steps", stories: controlStories, reqMine: reqJSON(t, x), requests: reqJSON(t, x),
			steps: steps(t, []any{"snap", "governed"}, openTab, []any{"snap", "governed-approvals"}, []any{"click", "tab-stories"},
				[]any{"cd", "PANEL_ELSEWHERE"}, []any{"snap", "elsewhere"}, openTab, []any{"snap", "elsewhere-approvals"})})
		governed, governedApprovals, elsewhere, elsewhereApprovals := r.Snaps[1], r.Snaps[2], r.Snaps[3], r.Snaps[4]
		if got := storyIDs(governed); got != "sto_ctl" || governed.Project != "repo" {
			t.Fatalf("governed: stories = %q, project = %q; want sto_ctl in repo", got, governed.Project)
		}
		if got := requestIDs(governedApprovals); got != "req_x" {
			t.Fatalf("governed approvals: requests = %q, want req_x", got)
		}
		if len(elsewhere.Stories) != 0 || !strings.Contains(elsewhere.List, panelNotProject) || strings.Contains(elsewhere.List, "no satelle repository") {
			t.Errorf("elsewhere: stories = %+v, list = %q; want no stories, the not-a-project line and no story command run", elsewhere.Stories, elsewhere.List)
		}
		if elsewhere.Project != "" {
			t.Errorf("elsewhere: project = %q, want none named", elsewhere.Project)
		}
		if got := requestIDs(elsewhereApprovals); got != "" || elsewhereApprovals.Approvals == nil || !strings.Contains(*elsewhereApprovals.Approvals, panelNotProject) {
			t.Errorf("elsewhere approvals: requests = %q, approvals = %v; want none and the not-a-project line", got, elsewhereApprovals.Approvals)
		}
		if elsewhereApprovals.ApprovalsCount != nil {
			t.Errorf("elsewhere approvals: count chip %v, want none", *elsewhereApprovals.ApprovalsCount)
		}
	})
	t.Run("back in a governed folder shows its project", func(t *testing.T) {
		r := runPanel(t, panelCase{scenario: "steps", stories: controlStories,
			steps: steps(t, []any{"snap"}, []any{"cd", "PANEL_ELSEWHERE"}, []any{"snap"}, []any{"cd", "PANEL_REPO"}, []any{"snap", "back"})})
		back := r.Snaps[3]
		if got := storyIDs(back); got != "sto_ctl" || back.Project != "repo" || strings.Contains(back.List, panelNotProject) {
			t.Errorf("back: stories = %q, project = %q, list = %q; want sto_ctl in repo and no not-a-project line", got, back.Project, back.List)
		}
	})
	t.Run("watcher keeps the panel shown", func(t *testing.T) {
		r := runPanel(t, panelCase{watch: "w1", scenario: "steps", steps: steps(t, []any{"cd", "PANEL_ELSEWHERE"})})
		want := []panelCall{{Cmd: "layout.show", ID: "w1"}}
		if !slices.Equal(r.Runs, want) {
			t.Errorf("watcher runs = %+v, want %+v and no layout.hide", r.Runs, want)
		}
	})
}

const panelNotProject = "This folder is not a satelle project"

func TestPanelHidesInASpaceThatShowedNoProject(t *testing.T) {
	t.Run("watcher hides in a fresh space", func(t *testing.T) {
		r := runPanel(t, panelCase{watch: "w1", scenario: "steps", elsewhere: true})
		want := []panelCall{{Cmd: "layout.hide", ID: "w1"}}
		if !slices.Equal(r.Runs, want) {
			t.Errorf("watcher runs = %+v, want %+v", r.Runs, want)
		}
	})
	t.Run("shown is per space", func(t *testing.T) {
		r := runPanel(t, panelCase{watch: "w1", scenario: "steps",
			steps: steps(t, []any{"cd", "PANEL_ELSEWHERE"}, []any{"enter", "s2"}, []any{"enter", "s1"})})
		want := []panelCall{{Cmd: "layout.show", ID: "w1"}, {Cmd: "layout.hide", ID: "w1"}, {Cmd: "layout.show", ID: "w1"}}
		if !slices.Equal(r.Runs, want) {
			t.Errorf("watcher runs = %+v, want %+v", r.Runs, want)
		}
	})
	t.Run("another space shows nothing of the project", func(t *testing.T) {
		x := waitingReq("req_x", nil)
		r := runPanel(t, panelCase{scenario: "steps", stories: controlStories, requests: reqJSON(t, x), reqMine: reqJSON(t, x),
			steps: steps(t, []any{"snap", "s1"}, []any{"cd", "PANEL_ELSEWHERE"}, []any{"enter", "s2"}, []any{"snap", "s2"}, openTab, []any{"snap", "s2-approvals"})})
		if got := storyIDs(r.Snaps[1]); got != "sto_ctl" {
			t.Fatalf("s1: stories = %q, want sto_ctl", got)
		}
		s2, approvals := r.Snaps[2], r.Snaps[3]
		if len(s2.Stories) != 0 || strings.Contains(s2.List, "sto_ctl") || !strings.Contains(s2.List, panelNotProject) || s2.Project != "" {
			t.Errorf("s2: stories = %+v, list = %q, project = %q; want nothing from s1 and the not-a-project line", s2.Stories, s2.List, s2.Project)
		}
		if got := requestIDs(approvals); got != "" || approvals.Approvals == nil || !strings.Contains(*approvals.Approvals, panelNotProject) {
			t.Errorf("s2 approvals: requests = %q, approvals = %v; want none and the not-a-project line", got, approvals.Approvals)
		}
	})
	t.Run("panel says the folder is not a satelle project", func(t *testing.T) {
		r := runPanel(t, panelCase{scenario: "steps", stories: controlStories, elsewhere: true})
		s := r.Snaps[0]
		if len(s.Stories) != 0 || !strings.Contains(s.List, panelNotProject) || strings.Contains(s.List, "no satelle repository here") {
			t.Errorf("stories = %+v, list = %q; want no stories and the not-a-project line", s.Stories, s.List)
		}
	})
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

const listControlColumns = `{"columns":[` +
	`{"name":"design","stories":[` +
	`{"id":"sto_d1","title":"Design one","status":"plan","repo":"self","tags":["epic:remotes"],"updated_at":"2026-01-05T00:00:00Z"},` +
	`{"id":"sto_d2","title":"Design two","status":"queued","start":true,"updated_at":"2026-01-04T00:00:00Z"}]},` +
	`{"name":"build","stories":[{"id":"sto_b","title":"Build story","status":"in_progress","repo":"web","updated_at":"2026-01-03T00:00:00Z"},` +
	`{"id":"sto_k","title":"Child story","status":"review","parent":"sto_ep","tags":["epic:remotes"],"updated_at":"2026-01-06T00:00:00Z"}]},` +
	`{"name":"ship","stories":[{"id":"sto_s","title":"Shipped story","status":"gone","terminal":true,"updated_at":"2026-01-02T00:00:00Z"}]},` +
	`{"name":"other","stories":[{"id":"sto_o","title":"Other story","status":"stuck","park":true,"updated_at":"2026-01-01T00:00:00Z"}]}]}`

func TestPanelBoardListHoldsFilterAndSwitch(t *testing.T) {
	r := runPanel(t, panelCase{scenario: "list-controls", board: listControlColumns, seed: `{"view:s1":"working"}`, version: "satelle 1.0.0"})
	if len(r.Snaps) != 6 {
		t.Fatalf("driver rendered %d times, want 6", len(r.Snaps))
	}
	s := r.Snaps[0]
	if s.Root != "satelle" || s.FilterBoxes != 1 || s.Switches != 3 || s.Chip != "mode-active" || s.ViewSwitches != 2 || s.ViewChip != "view-working" {
		t.Errorf("board list: root %q, %d filter boxes, %d switch pills, chip %q, %d view pills, view %q; want satelle, 1, 3, mode-active, 2, view-working",
			s.Root, s.FilterBoxes, s.Switches, s.Chip, s.ViewSwitches, s.ViewChip)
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

func TestPanelWithoutBoardKeepsTheList(t *testing.T) {
	r := runPanel(t, panelCase{version: "satelle 1.0.0", stories: spaceStories})
	s := r.Snaps[0]
	if got := storyIDs(s); got != "sto_a,sto_b" {
		t.Errorf("stories = %q, want the list", got)
	}
	if s.Root != "satelle" || len(s.Groups) != 0 || s.ViewSwitches != 0 || s.Chip != "mode-active" {
		t.Errorf("list look: root %q, groups %v, %d view pills, chip %q; want satelle, no groups, no view switch, mode-active", s.Root, s.Groups, s.ViewSwitches, s.Chip)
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
	return panelCase{scenario: scenario, board: listControlColumns, version: "satelle 1.0.0",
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
	if got := storyIDs(before); got != "sto_d1,sto_d2,sto_k,sto_b,sto_s,sto_o" {
		t.Fatalf("list before = %q, want every story grouped by phase under filter sto_ and all", got)
	}
	if back.Details != 0 {
		t.Errorf("after Back: %d detail views, want none", back.Details)
	}
	if back.Chip != before.Chip || back.Filter != before.Filter || storyIDs(back) != storyIDs(before) {
		t.Errorf("after Back: chip %q filter %q stories %q, want %q %q %q", back.Chip, back.Filter, storyIDs(back), before.Chip, before.Filter, storyIDs(before))
	}
	for _, k := range []string{"view:s1", "folded:s1", "mode:s1", "filter:s1"} {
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

type idCopyCase struct {
	name, view string
	c          panelCase
}

func idCopyCases() []idCopyCase {
	working := detailCase("id-copy")
	working.seed = `{"view:s1":"working"}`
	return []idCopyCase{
		{name: "grouped", c: detailCase("id-copy"), view: "view-grouped"},
		{name: "working", c: working, view: "view-working"},
	}
}

func runIDCopy(t *testing.T, c idCopyCase) panelRun {
	t.Helper()
	r := runPanel(t, c.c)
	if len(r.Snaps) != 7 {
		t.Fatalf("driver rendered %d times, want 7", len(r.Snaps))
	}
	return r
}

func idOf(s panelSnap, id string) (panelID, bool) {
	for _, e := range s.IDs {
		if e.ID == id {
			return e, true
		}
	}
	return panelID{}, false
}

func wantIDText(t *testing.T, label string, s panelSnap, id, text string) {
	t.Helper()
	e, ok := idOf(s, id)
	if !ok || e.Text != text {
		t.Errorf("%s: %s = %+v (found %v), want it to read %q", label, id, e, ok, text)
	}
}

func wantIDLink(t *testing.T, label string, s panelSnap, id, text string) {
	t.Helper()
	e, ok := idOf(s, id)
	if !ok || !e.Pointer || !e.Underline || !e.Click || e.Text != text {
		t.Errorf("%s: %s = %+v (found %v), want a clickable %q with a pointer cursor and a hover underline", label, id, e, ok, text)
	}
}

func TestPanelIDClickCopiesWithoutOpening(t *testing.T) {
	for _, c := range idCopyCases() {
		t.Run(c.name, func(t *testing.T) {
			r := runIDCopy(t, c)
			s := r.Snaps[0]
			if s.ViewChip != c.view || s.Details != 0 || len(s.CopyControls) != 0 {
				t.Errorf("list: view %q, %d detail views, copy controls %v; want %s, none, none", s.ViewChip, s.Details, s.CopyControls, c.view)
			}
			if len(s.Stories) == 0 {
				t.Fatal("list: no story rows")
			}
			for _, st := range s.Stories {
				id := strings.TrimPrefix(st.ID, "story-")
				wantIDLink(t, "list", s, "id-"+id, id)
			}
			for i := 1; i <= 2; i++ {
				if s := r.Snaps[i]; !slices.Equal(s.Clipboard, []string{"sto_b"}) || s.Details != 0 {
					t.Errorf("snap %d: clipboard %v, %d detail views; want [sto_b] and no detail", i, s.Clipboard, s.Details)
				}
			}
			wantIDText(t, "after the id click", r.Snaps[1], "id-sto_b", "copied")
			wantIDText(t, "after the moment", r.Snaps[2], "id-sto_b", "sto_b")
			d := r.Snaps[3]
			if len(d.CopyControls) != 0 {
				t.Errorf("detail: copy controls %v, want none", d.CopyControls)
			}
			wantIDLink(t, "detail", d, "detail-id", "sto_b")
			if s := r.Snaps[4]; !slices.Equal(s.Clipboard, []string{"sto_b", "sto_b"}) || s.Details != 1 {
				t.Errorf("after the detail id click: clipboard %v, %d detail views; want [sto_b sto_b] and the detail still open", s.Clipboard, s.Details)
			}
			wantIDText(t, "after the detail id click", r.Snaps[4], "detail-id", "copied")
			if s := r.Snaps[5]; s.Details != 1 {
				t.Errorf("after the detail moment: %d detail views, want the detail still open", s.Details)
			}
			wantIDText(t, "after the detail moment", r.Snaps[5], "detail-id", "sto_b")
		})
	}
}

func TestPanelRowClickOpensTheDetail(t *testing.T) {
	for _, c := range idCopyCases() {
		t.Run(c.name, func(t *testing.T) {
			r := runIDCopy(t, c)
			if s := r.Snaps[3]; s.Details != 1 || s.State != "in_progress" || !slices.Equal(s.Clipboard, []string{"sto_b"}) {
				t.Errorf("after the row click: %d detail views in state %q, clipboard %v; want the detail open in in_progress and the clipboard unchanged",
					s.Details, s.State, s.Clipboard)
			}
			if s := r.Snaps[6]; s.Details != 0 || s.Lists != 1 || s.ViewChip != c.view {
				t.Errorf("after Back: %d detail views, %d lists, view %q; want none, 1, %s", s.Details, s.Lists, s.ViewChip, c.view)
			}
		})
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

const phaseColumns = `{"columns":[` +
	`{"name":"queue","stories":[{"id":"sto_q","title":"Queued one","status":"queued","start":true,"updated_at":"2026-01-01T06:00:00Z"}]},` +
	`{"name":"plan","stories":[` +
	`{"id":"sto_p1","title":"Plan one","status":"plan","updated_at":"2026-01-02T00:00:00Z"},` +
	`{"id":"sto_p2","title":"Plan two","status":"plan","updated_at":"2026-01-04T00:00:00Z"}]},` +
	`{"name":"release","stories":[` +
	`{"id":"sto_ap","title":"Approved one","status":"approved","updated_at":"2026-01-05T00:00:00Z"},` +
	`{"id":"sto_rl","title":"Releasing one","status":"release","updated_at":"2026-01-03T00:00:00Z"},` +
	`{"id":"sto_sh","title":"Shipped one","status":"shipped","terminal":true,"updated_at":"2026-01-06T00:00:00Z"}]},` +
	`{"name":"other","stories":[{"id":"sto_pk","title":"Parked one","status":"park","park":true,"updated_at":"2026-01-01T00:00:00Z"}]}]}`

const workedColumns = `{"columns":[` +
	`{"name":"queue","stories":[` +
	`{"id":"sto_qw","title":"Worked queued","status":"queued","start":true,"working":["alice"],"updated_at":"2026-01-05T00:00:00Z"},` +
	`{"id":"sto_q","title":"Idle queued","status":"queued","start":true,"updated_at":"2026-01-06T00:00:00Z"}]},` +
	`{"name":"plan","stories":[{"id":"sto_p","title":"Plan one","status":"plan","updated_at":"2026-01-02T00:00:00Z"}]},` +
	`{"name":"release","stories":[{"id":"sto_sh","title":"Shipped one","status":"shipped","terminal":true,"working":["bob"],"updated_at":"2026-01-07T00:00:00Z"}]}]}`

func TestPanelActiveShowsWorkedStartState(t *testing.T) {
	r := runPanel(t, panelCase{board: workedColumns, version: "satelle 1.0.0"})
	s := r.Snaps[0]
	if s.Chip != "mode-active" || s.ViewChip != "view-grouped" {
		t.Fatalf("chip %q view %q, want mode-active view-grouped", s.Chip, s.ViewChip)
	}
	wantGroups(t, "active grouped", s, []wantGroup{
		{"group-queue", "[1]", "accent", "sto_qw"},
		{"group-plan", "[1]", "accent", "sto_p"},
	})
	if got := strings.Split(storyIDs(s), ","); slices.Contains(got, "sto_sh") || slices.Contains(got, "sto_q") {
		t.Errorf("active grouped stories = %q, want the unworked start story and the terminal story hidden", got)
	}

	r = runPanel(t, panelCase{scenario: "restart-read", board: workedColumns, seed: `{"view:s1":"working"}`, version: "satelle 1.0.0"})
	s = r.Snaps[0]
	if s.Chip != "mode-active" || s.ViewChip != "view-working" {
		t.Fatalf("chip %q view %q, want mode-active view-working", s.Chip, s.ViewChip)
	}
	if got := storyIDs(s); got != "sto_qw,sto_p" {
		t.Errorf("active working stories = %q, want sto_qw,sto_p: the worked start story listed, the unworked start and terminal stories hidden", got)
	}
}

const switchRows = `{"id":"sto_st","title":"Start idle","status":"queued","start":true,"updated_at":"2026-01-05T00:00:00Z"},` +
	`{"id":"sto_sw","title":"Start worked","status":"queued","start":true,"working":["alice"],"updated_at":"2026-01-04T00:00:00Z"},` +
	`{"id":"sto_mid","title":"In flight","status":"plan","updated_at":"2026-01-03T00:00:00Z"},` +
	`{"id":"sto_dn","title":"Done one","status":"done","terminal":true,"updated_at":"2026-01-02T00:00:00Z"},` +
	`{"id":"sto_cx","title":"Cancelled one","status":"cancelled","terminal":true,"updated_at":"2026-01-01T00:00:00Z"}`

const switchStories = `[` + switchRows + `]`

const switchColumns = `{"columns":[` +
	`{"name":"queue","stories":[` +
	`{"id":"sto_st","title":"Start idle","status":"queued","start":true,"updated_at":"2026-01-05T00:00:00Z"},` +
	`{"id":"sto_sw","title":"Start worked","status":"queued","start":true,"working":["alice"],"updated_at":"2026-01-04T00:00:00Z"}]},` +
	`{"name":"plan","stories":[{"id":"sto_mid","title":"In flight","status":"plan","updated_at":"2026-01-03T00:00:00Z"}]},` +
	`{"name":"empty","stories":[]},` +
	`{"name":"closed","stories":[` +
	`{"id":"sto_dn","title":"Done one","status":"done","terminal":true,"updated_at":"2026-01-02T00:00:00Z"},` +
	`{"id":"sto_cx","title":"Cancelled one","status":"cancelled","terminal":true,"updated_at":"2026-01-01T00:00:00Z"}]}]}`

func sortedIDs(s panelSnap) string {
	ids := strings.Split(storyIDs(s), ",")
	slices.Sort(ids)
	return strings.Join(ids, ",")
}

func TestPanelSwitchActiveOpenAll(t *testing.T) {
	cycle := steps(t, []any{"click", "mode-open"}, []any{"snap"}, []any{"click", "mode-all"}, []any{"snap"}, []any{"click", "mode-active"}, []any{"snap"})
	want := []struct{ chip, stories string }{
		{"mode-active", "sto_mid,sto_sw"},
		{"mode-open", "sto_mid,sto_st,sto_sw"},
		{"mode-all", "sto_cx,sto_dn,sto_mid,sto_st,sto_sw"},
		{"mode-active", "sto_mid,sto_sw"},
	}
	t.Run("list", func(t *testing.T) {
		r := runPanel(t, panelCase{scenario: "steps", stories: switchStories, steps: cycle})
		if len(r.Snaps) != len(want) {
			t.Fatalf("driver rendered %d times, want %d", len(r.Snaps), len(want))
		}
		for i, w := range want {
			s := r.Snaps[i]
			if s.Switches != 3 || s.Chip != w.chip || sortedIDs(s) != w.stories {
				t.Errorf("snap %d: %d mode pills, chip %q, stories %q; want 3, %s, %s", i, s.Switches, s.Chip, sortedIDs(s), w.chip, w.stories)
			}
		}
		if r.Snaps[1].Store["mode:s1"] != "open" {
			t.Errorf("open: store %v, want mode:s1=open", r.Snaps[1].Store)
		}
		if callCount(r, "story list --json --open") == 0 || callCount(r, "story list --json") == 0 {
			t.Errorf("calls = %v, want story list --json --open for active and open and story list --json for all", r.Calls)
		}

		r = runPanel(t, panelCase{scenario: "steps", stories: switchStories, steps: steps(t, []any{"click", "mode-open"}, []any{"snap"})})
		if s := r.Snaps[1]; s.Chip != "mode-open" || sortedIDs(s) != "sto_mid,sto_st,sto_sw" {
			t.Errorf("open: chip %q, stories %q; want mode-open, sto_mid,sto_st,sto_sw", s.Chip, sortedIDs(s))
		}
		if callCount(r, "story list --json") != 0 || callCount(r, "story list --json --open") == 0 {
			t.Errorf("calls = %v, want active and open to read story list --json --open only", r.Calls)
		}

		r = runPanel(t, panelCase{scenario: "restart-read", seed: `{"mode:s1":"open"}`, stories: switchStories})
		if s := r.Snaps[0]; s.Chip != "mode-open" || sortedIDs(s) != "sto_mid,sto_st,sto_sw" {
			t.Errorf("stored open: chip %q, stories %q; want mode-open kept, sto_mid,sto_st,sto_sw", s.Chip, sortedIDs(s))
		}
	})
	t.Run("board grouped", func(t *testing.T) {
		r := runPanel(t, panelCase{scenario: "steps", board: switchColumns, steps: cycle})
		if len(r.Snaps) != 4 {
			t.Fatalf("driver rendered %d times, want 4", len(r.Snaps))
		}
		active := []wantGroup{
			{"group-queue", "[1]", "accent", "sto_sw"},
			{"group-plan", "[1]", "accent", "sto_mid"},
		}
		wantGroups(t, "active", r.Snaps[0], active)
		wantGroups(t, "open", r.Snaps[1], []wantGroup{
			{"group-queue", "[2]", "accent", "sto_st,sto_sw"},
			{"group-plan", "[1]", "accent", "sto_mid"},
		})
		wantGroups(t, "all", r.Snaps[2], []wantGroup{
			{"group-queue", "[2]", "accent", "sto_st,sto_sw"},
			{"group-plan", "[1]", "accent", "sto_mid"},
			{"group-closed", "[2]", "accent", "sto_dn,sto_cx"},
		})
		wantGroups(t, "active again", r.Snaps[3], active)
		if open, every := boardCalls(r); open == 0 || every == 0 {
			t.Errorf("calls = %v, want story board --json --open for active and open and story board --json for all", r.Calls)
		}
	})
}

type wantGroup struct{ id, count, color, rows string }

func wantGroups(t *testing.T, label string, s panelSnap, want []wantGroup) {
	t.Helper()
	if len(s.Groups) != len(want) {
		t.Fatalf("%s: groups = %+v, want %d", label, s.Groups, len(want))
	}
	for i, w := range want {
		g := s.Groups[i]
		if g.ID != w.id || g.Count != w.count || g.CountColor != w.color || strings.Join(g.Rows, ",") != w.rows {
			t.Errorf("%s: group %d = %s %s (%s) rows %q, want %s %s (%s) rows %q", label, i, g.ID, g.Count, g.CountColor, strings.Join(g.Rows, ","), w.id, w.count, w.color, w.rows)
		}
	}
}

func TestPanelGroupedHeadersCountAndOrder(t *testing.T) {
	r := runPanel(t, panelCase{scenario: "grouped", board: phaseColumns, version: "satelle 1.0.0"})
	if len(r.Snaps) != 3 {
		t.Fatalf("driver rendered %d times, want 3", len(r.Snaps))
	}
	active := r.Snaps[0]
	if active.ViewChip != "view-grouped" {
		t.Errorf("default view = %q, want view-grouped", active.ViewChip)
	}
	if active.ShowEmpty != "off" {
		t.Errorf("default Show Empty = %q, want one pill, off", active.ShowEmpty)
	}
	wantGroups(t, "active", active, []wantGroup{
		{"group-plan", "[2]", "accent", "sto_p2,sto_p1"},
		{"group-release", "[2]", "accent", "sto_ap,sto_rl"},
		{"group-other", "[1]", "accent", "sto_pk"},
	})
	if want := map[string]string{"sto_ap": "approved", "sto_pk": "park"}; !maps.Equal(active.States, want) {
		t.Errorf("active: state labels = %v, want %v: a state named as its phase shows no label", active.States, want)
	}
	if len(active.PhasesOf) != 0 {
		t.Errorf("active: phase labels on rows = %v, want none in the grouped view", active.PhasesOf)
	}
	wantGroups(t, "filter approved", r.Snaps[1], []wantGroup{
		{"group-release", "[1]", "accent", "sto_ap"},
	})
	all := r.Snaps[2]
	wantGroups(t, "all", all, []wantGroup{
		{"group-queue", "[1]", "accent", "sto_q"},
		{"group-plan", "[2]", "accent", "sto_p2,sto_p1"},
		{"group-release", "[3]", "accent", "sto_sh,sto_ap,sto_rl"},
		{"group-other", "[1]", "accent", "sto_pk"},
	})
	if all.States["sto_sh"] != "shipped" || all.States["sto_q"] != "queued" {
		t.Errorf("all: state labels = %v, want shipped under release and queued under queue", all.States)
	}
	if open, every := boardCalls(r); open == 0 || every == 0 {
		t.Errorf("calls = %v, want story board --json --open for active and story board --json for all", r.Calls)
	}
}

func TestPanelShowEmptyBringsBackEmptyGroups(t *testing.T) {
	shown := []wantGroup{
		{"group-queue", "[0]", "muted", ""},
		{"group-plan", "[2]", "accent", "sto_p2,sto_p1"},
		{"group-release", "[2]", "accent", "sto_ap,sto_rl"},
		{"group-other", "[1]", "accent", "sto_pk"},
	}
	hidden := shown[1:]
	r := runPanel(t, panelCase{scenario: "steps", board: phaseColumns,
		steps: steps(t, []any{"click", "show-empty"}, []any{"snap"}, []any{"click", "show-empty"}, []any{"snap"})})
	if len(r.Snaps) != 3 {
		t.Fatalf("driver rendered %d times, want 3", len(r.Snaps))
	}
	if s := r.Snaps[0]; s.ShowEmpty != "off" {
		t.Errorf("default: Show Empty %q, want one pill, off", s.ShowEmpty)
	}
	wantGroups(t, "default", r.Snaps[0], hidden)
	on := r.Snaps[1]
	if on.ShowEmpty != "on" || on.Store["empty:s1"] != "on" {
		t.Errorf("on: Show Empty %q, store %v; want on with empty:s1=on", on.ShowEmpty, on.Store)
	}
	wantGroups(t, "on", on, shown)
	off := r.Snaps[2]
	if off.ShowEmpty != "off" || off.Store["empty:s1"] != "off" {
		t.Errorf("off again: Show Empty %q, store %v; want off with empty:s1=off", off.ShowEmpty, off.Store)
	}
	wantGroups(t, "off again", off, hidden)
	noLocalState(t, "show empty", off)
	if len(r.Runs) != 0 {
		t.Errorf("runs = %+v, want no herdr command", r.Runs)
	}

	r = runPanel(t, panelCase{scenario: "restart-read", seed: `{"empty:s1":"on"}`, board: phaseColumns})
	if s := r.Snaps[0]; s.ShowEmpty != "on" {
		t.Errorf("stored on: Show Empty %q, want on", s.ShowEmpty)
	}
	wantGroups(t, "stored on", r.Snaps[0], shown)
	r = runPanel(t, panelCase{scenario: "restart-read", seed: `{"empty:s1":"bogus"}`, board: phaseColumns})
	if s := r.Snaps[0]; s.ShowEmpty != "off" {
		t.Errorf("stored bogus: Show Empty %q, want off", s.ShowEmpty)
	}
	wantGroups(t, "stored bogus", r.Snaps[0], hidden)

	r = runPanel(t, panelCase{scenario: "restart-read", seed: `{"view:s1":"working"}`, board: phaseColumns})
	if s := r.Snaps[0]; s.ShowEmpty != "" {
		t.Errorf("working view: Show Empty %q, want no pill", s.ShowEmpty)
	}
	r = runPanel(t, panelCase{stories: switchStories})
	if s := r.Snaps[0]; s.ShowEmpty != "" {
		t.Errorf("list look: Show Empty %q, want no pill", s.ShowEmpty)
	}
}

const repoColumns = `{"columns":[` +
	`{"name":"queue","stories":[{"id":"sto_q","title":"Queued one","status":"queued","start":true,"repo":"web","updated_at":"2026-01-01T06:00:00Z"}]},` +
	`{"name":"plan","stories":[` +
	`{"id":"sto_a1","title":"Self plan","status":"plan","updated_at":"2026-01-02T00:00:00Z"},` +
	`{"id":"sto_w1","title":"Web plan","status":"plan","repo":"web","updated_at":"2026-01-07T00:00:00Z"},` +
	`{"id":"sto_x1","title":"Api plan","status":"plan","repo":"api","updated_at":"2026-01-03T00:00:00Z"}]},` +
	`{"name":"release","stories":[` +
	`{"id":"sto_s2","title":"Self release","status":"release","repo":"self","updated_at":"2026-01-05T00:00:00Z"},` +
	`{"id":"sto_w2","title":"Web release","status":"release","repo":"web","updated_at":"2026-01-04T00:00:00Z"}]},` +
	`{"name":"other","stories":[{"id":"sto_x2","title":"Api parked","status":"park","park":true,"repo":"api","updated_at":"2026-01-06T00:00:00Z"}]}]}`

type wantRepo struct{ id, count, groups, rows string }

func wantRepos(t *testing.T, label string, s panelSnap, want []wantRepo) {
	t.Helper()
	if len(s.Repos) != len(want) {
		t.Fatalf("%s: %d repo groups %+v, want %d", label, len(s.Repos), s.Repos, len(want))
	}
	for i, w := range want {
		g := s.Repos[i]
		if g.ID != w.id || g.Count != w.count || strings.Join(g.Groups, ",") != w.groups || strings.Join(g.Rows, ",") != w.rows {
			t.Errorf("%s: repo %d = %s %s groups %q rows %q, want %s %s groups %q rows %q", label, i,
				g.ID, g.Count, strings.Join(g.Groups, ","), strings.Join(g.Rows, ","), w.id, w.count, w.groups, w.rows)
		}
	}
}

func TestPanelGroupByRepo(t *testing.T) {
	r := runPanel(t, panelCase{scenario: "steps", board: repoColumns, steps: steps(t,
		[]any{"click", "by-repo"}, []any{"snap"},
		[]any{"click", "show-empty"}, []any{"snap"},
		[]any{"click", "show-empty"}, []any{"click", "view-working"}, []any{"snap"},
		[]any{"click", "repohead-web"}, []any{"snap"},
		[]any{"enter", "s2"}, []any{"snap"},
		[]any{"enter", "s1"}, []any{"snap"},
		[]any{"click", "by-repo"}, []any{"click", "view-grouped"}, []any{"snap"})})
	if len(r.Snaps) != 8 {
		t.Fatalf("driver rendered %d times, want 8", len(r.Snaps))
	}
	off := r.Snaps[0]
	if off.ByRepo != "off" || off.ByRepoSwitches != 1 || len(off.Repos) != 0 {
		t.Errorf("default: Group By Repo %q with %d pills and repos %+v; want one pill, off, no repo groups", off.ByRepo, off.ByRepoSwitches, off.Repos)
	}
	plain := []wantGroup{
		{"group-plan", "[3]", "accent", "sto_w1,sto_x1,sto_a1"},
		{"group-release", "[2]", "accent", "sto_s2,sto_w2"},
		{"group-other", "[1]", "accent", "sto_x2"},
	}
	wantGroups(t, "default", off, plain)

	on := r.Snaps[1]
	if on.ByRepo != "on" || on.Store["byrepo:s1"] != "on" {
		t.Errorf("on: Group By Repo %q, store %v; want on with byrepo:s1=on", on.ByRepo, on.Store)
	}
	wantRepos(t, "grouped", on, []wantRepo{
		{"repogroup-self", "[2]", "group-plan,group-release", "sto_a1,sto_s2"},
		{"repogroup-api", "[2]", "group-plan,group-other", "sto_x1,sto_x2"},
		{"repogroup-web", "[2]", "group-plan,group-release", "sto_w1,sto_w2"},
	})
	if on.Headers != 6 {
		t.Errorf("grouped: %d phase headers, want 6 (the phases holding each repository's stories)", on.Headers)
	}

	wantRepos(t, "show empty", r.Snaps[2], []wantRepo{
		{"repogroup-self", "[2]", "group-queue,group-plan,group-release,group-other", "sto_a1,sto_s2"},
		{"repogroup-api", "[2]", "group-queue,group-plan,group-release,group-other", "sto_x1,sto_x2"},
		{"repogroup-web", "[2]", "group-queue,group-plan,group-release,group-other", "sto_w1,sto_w2"},
	})

	working := r.Snaps[3]
	wantRepos(t, "working", working, []wantRepo{
		{"repogroup-self", "[2]", "", "sto_s2,sto_a1"},
		{"repogroup-api", "[2]", "", "sto_x2,sto_x1"},
		{"repogroup-web", "[2]", "", "sto_w1,sto_w2"},
	})
	if working.Headers != 0 || working.PhasesOf["sto_w1"] != "plan" || working.PhasesOf["sto_x2"] != "other" {
		t.Errorf("working: %d phase headers, phase labels %v; want none and each row labelled with its phase", working.Headers, working.PhasesOf)
	}

	folded := r.Snaps[4]
	wantRepos(t, "web folded", folded, []wantRepo{
		{"repogroup-self", "[2]", "", "sto_s2,sto_a1"},
		{"repogroup-api", "[2]", "", "sto_x2,sto_x1"},
		{"repogroup-web", "[2]", "", ""},
	})
	if !folded.Repos[2].Folded || folded.Repos[0].Folded || folded.Repos[1].Folded {
		t.Errorf("web folded: repos %+v, want only web folded", folded.Repos)
	}

	if s := r.Snaps[5]; s.ByRepo != "off" || len(s.Repos) != 0 {
		t.Errorf("space s2: Group By Repo %q with repos %+v, want off: the toggle is kept per space", s.ByRepo, s.Repos)
	}
	if s := r.Snaps[6]; s.ByRepo != "on" || len(s.Repos) != 3 || !s.Repos[2].Folded {
		t.Errorf("back on s1: Group By Repo %q with repos %+v, want on with web still folded", s.ByRepo, s.Repos)
	}
	back := r.Snaps[7]
	if back.ByRepo != "off" || back.Store["byrepo:s1"] != "off" || len(back.Repos) != 0 {
		t.Errorf("off again: Group By Repo %q, store %v, repos %+v; want off with byrepo:s1=off and no repo groups", back.ByRepo, back.Store, back.Repos)
	}
	wantGroups(t, "off again", back, plain)
	noLocalState(t, "group by repo", back)
	if len(r.Runs) != 0 {
		t.Errorf("runs = %+v, want no herdr command", r.Runs)
	}

	r = runPanel(t, panelCase{scenario: "restart-read", seed: `{"byrepo:s1":"on"}`, board: repoColumns})
	if s := r.Snaps[0]; s.ByRepo != "on" || len(s.Repos) != 3 {
		t.Errorf("stored on: Group By Repo %q with %d repos, want on with 3", s.ByRepo, len(s.Repos))
	}
	r = runPanel(t, panelCase{scenario: "restart-read", seed: `{"byrepo:s1":"bogus"}`, board: repoColumns})
	if s := r.Snaps[0]; s.ByRepo != "off" || len(s.Repos) != 0 {
		t.Errorf("stored bogus: Group By Repo %q with %d repos, want off with none", s.ByRepo, len(s.Repos))
	}
	r = runPanel(t, panelCase{scenario: "restart-read", seed: `{"byrepo:s1":"on"}`, stories: treeStories})
	if s := r.Snaps[0]; s.ByRepo != "on" || len(s.Repos) == 0 {
		t.Errorf("list look: Group By Repo %q with repos %+v, want the pill on and repo groups without a board", s.ByRepo, s.Repos)
	}
}

const declaredColumns = `{"columns":[` +
	`{"name":"zeta","stories":[` +
	`{"id":"sto_z1","title":"Self zeta","status":"zeta","updated_at":"2026-01-01T00:00:00Z"},` +
	`{"id":"sto_z2","title":"Web zeta","status":"zeta","repo":"web","updated_at":"2026-01-02T00:00:00Z"}]},` +
	`{"name":"alpha","stories":[` +
	`{"id":"sto_a1","title":"Web alpha","status":"alpha","repo":"web","updated_at":"2026-01-05T00:00:00Z"},` +
	`{"id":"sto_a2","title":"Self alpha","status":"alpha","updated_at":"2026-01-06T00:00:00Z"}]},` +
	`{"name":"mid","stories":[{"id":"sto_m1","title":"Web mid","status":"mid","repo":"web","updated_at":"2026-01-07T00:00:00Z"}]},` +
	`{"name":"done","stories":[{"id":"sto_d1","title":"Self done","status":"done","updated_at":"2026-01-08T00:00:00Z"}]}]}`

func TestPanelGroupsFollowTheBoardColumnOrder(t *testing.T) {
	r := runPanel(t, panelCase{scenario: "steps", board: declaredColumns, steps: steps(t, []any{"click", "by-repo"}, []any{"snap"})})
	if len(r.Snaps) != 2 {
		t.Fatalf("driver rendered %d times, want 2", len(r.Snaps))
	}
	wantGroups(t, "grouped", r.Snaps[0], []wantGroup{
		{"group-zeta", "[2]", "accent", "sto_z2,sto_z1"},
		{"group-alpha", "[2]", "accent", "sto_a2,sto_a1"},
		{"group-mid", "[1]", "accent", "sto_m1"},
		{"group-done", "[1]", "accent", "sto_d1"},
	})
	wantRepos(t, "grouped by repo", r.Snaps[1], []wantRepo{
		{"repogroup-self", "[3]", "group-zeta,group-alpha,group-done", "sto_z1,sto_a2,sto_d1"},
		{"repogroup-web", "[3]", "group-zeta,group-alpha,group-mid", "sto_z2,sto_a1,sto_m1"},
	})
}

const unresolvedColumns = `{"columns":[` +
	`{"name":"plan","stories":[{"id":"sto_p","title":"Plan one","status":"plan","workflow":"phased","updated_at":"2026-01-02T00:00:00Z"}]},` +
	`{"name":"other","stories":[{"id":"sto_o","title":"Other one","status":"park","workflow":"phased","updated_at":"2026-01-03T00:00:00Z"}]},` +
	`{"name":"unresolved","stories":[{"id":"sto_u","title":"Retired one","status":"cancelled","workflow":"delivery","unresolved":true,"updated_at":"2026-01-04T00:00:00Z"}]}]}`

func TestPanelListsUnresolvedLast(t *testing.T) {
	r := runPanel(t, panelCase{scenario: "restart-read", board: unresolvedColumns, seed: `{"mode:s1":"all"}`, version: "satelle 1.0.0"})
	s := r.Snaps[0]
	wantGroups(t, "grouped", s, []wantGroup{
		{"group-plan", "[1]", "accent", "sto_p"},
		{"group-other", "[1]", "accent", "sto_o"},
		{"group-unresolved", "[1]", "accent", "sto_u"},
	})
	for _, st := range s.Stories {
		if st.ID == "story-sto_u" {
			if !strings.Contains(st.Text, "workflow:delivery") {
				t.Errorf("unresolved row text = %q, want its workflow:delivery chip", st.Text)
			}
			return
		}
	}
	t.Errorf("stories = %+v, want a row for sto_u", s.Stories)
}

func TestPanelActiveAndOpenLeaveOutAnUnresolvedWorkflow(t *testing.T) {
	r := runPanel(t, panelCase{scenario: "steps", board: unresolvedColumns,
		steps: steps(t, []any{"snap"}, []any{"click", "mode-open"}, []any{"snap"}, []any{"click", "mode-all"}, []any{"snap"})})
	if len(r.Snaps) < 4 {
		t.Fatalf("driver rendered %d times, want 4", len(r.Snaps))
	}
	kept := []wantGroup{
		{"group-plan", "[1]", "accent", "sto_p"},
		{"group-other", "[1]", "accent", "sto_o"},
	}
	for i, label := range map[int]string{1: "active", 2: "open"} {
		s := r.Snaps[i]
		wantGroups(t, label, s, kept)
		for _, st := range s.Stories {
			if st.ID == "story-sto_u" {
				t.Errorf("%s lists sto_u, whose workflow does not resolve", label)
			}
		}
	}
	wantGroups(t, "all", r.Snaps[3], append(kept, wantGroup{"group-unresolved", "[1]", "accent", "sto_u"}))

	r = runPanel(t, panelCase{scenario: "steps", board: unresolvedColumns, seed: `{"mode:s1":"open","empty:s1":"on"}`,
		steps: steps(t, []any{"snap"})})
	s := r.Snaps[len(r.Snaps)-1]
	if s.Chip != "mode-open" {
		t.Fatalf("seeded open: chip %q, want mode-open", s.Chip)
	}
	for _, g := range s.Groups {
		if g.ID == "group-unresolved" && (g.Count != "[0]" || len(g.Rows) != 0) {
			t.Errorf("open with Show Empty: group-unresolved %s rows %v, want [0] with no row", g.Count, g.Rows)
		}
	}
	for _, st := range s.Stories {
		if st.ID == "story-sto_u" {
			t.Errorf("open with Show Empty lists sto_u, whose workflow does not resolve")
		}
	}
}

func TestPanelViewSwitchFollowsSpace(t *testing.T) {
	file := filepath.Join(t.TempDir(), "store.json")
	r := runPanel(t, panelCase{scenario: "views", storeFile: file, board: phaseColumns})
	if len(r.Snaps) != 4 {
		t.Fatalf("driver rendered %d times, want 4", len(r.Snaps))
	}
	first := r.Snaps[0]
	if first.ViewChip != "view-grouped" || first.ViewSwitches != 2 || first.FilterBoxes != 1 || first.Switches != 3 {
		t.Errorf("first: view %q, %d view pills, %d filter boxes, %d mode pills; want view-grouped, 2, 1, 3", first.ViewChip, first.ViewSwitches, first.FilterBoxes, first.Switches)
	}
	for _, c := range []struct {
		label, view string
		groups      bool
		i           int
	}{{"s1 picked working", "view-working", false, 1}, {"s2", "view-grouped", true, 2}, {"back to s1", "view-working", false, 3}} {
		s := r.Snaps[c.i]
		if s.ViewChip != c.view || (s.Headers > 0) != c.groups {
			t.Errorf("%s: view %q with %d group headers, want %s", c.label, s.ViewChip, s.Headers, c.view)
		}
	}
	if r.Snaps[1].Store["view:s1"] != "working" {
		t.Errorf("store = %v, want view:s1=working", r.Snaps[1].Store)
	}
	if _, ok := r.Snaps[3].Store["view:s2"]; ok {
		t.Errorf("store = %v, want nothing written for s2", r.Snaps[3].Store)
	}
	noLocalState(t, "views", r.Snaps[3])
	r = runPanel(t, panelCase{scenario: "restart-read", storeFile: file, board: phaseColumns})
	if r.Snaps[0].ViewChip != "view-working" {
		t.Errorf("after restart: view %q, want view-working", r.Snaps[0].ViewChip)
	}
	r = runPanel(t, panelCase{scenario: "restart-read", seed: `{"view:s1":"bogus"}`, board: phaseColumns})
	if r.Snaps[0].ViewChip != "view-grouped" || r.Snaps[0].Headers != 3 {
		t.Errorf("stored bogus view: view %q with %d headers, want view-grouped with 3 (the empty queue hidden)", r.Snaps[0].ViewChip, r.Snaps[0].Headers)
	}
}

func groupOf(t *testing.T, s panelSnap, id string) panelGroup {
	t.Helper()
	for _, g := range s.Groups {
		if g.ID == id {
			return g
		}
	}
	t.Fatalf("no %s among %+v", id, s.Groups)
	return panelGroup{}
}

func TestPanelGroupFoldsPerSpace(t *testing.T) {
	r := runPanel(t, panelCase{scenario: "fold", board: phaseColumns})
	if len(r.Snaps) != 5 {
		t.Fatalf("driver rendered %d times, want 5", len(r.Snaps))
	}
	for _, c := range []struct {
		label  string
		folded bool
		rows   string
		i      int
	}{
		{"before", false, "sto_p2,sto_p1", 0},
		{"after selecting plan", true, "", 1},
		{"s2", false, "sto_p2,sto_p1", 2},
		{"back to s1", true, "", 3},
		{"selecting plan again", false, "sto_p2,sto_p1", 4},
	} {
		g := groupOf(t, r.Snaps[c.i], "group-plan")
		if g.Folded != c.folded || strings.Join(g.Rows, ",") != c.rows || g.Count != "[2]" {
			t.Errorf("%s: plan folded %v rows %q count %s, want folded %v rows %q count [2]", c.label, g.Folded, strings.Join(g.Rows, ","), g.Count, c.folded, c.rows)
		}
		if rl := groupOf(t, r.Snaps[c.i], "group-release"); rl.Folded || len(rl.Rows) != 2 {
			t.Errorf("%s: release %+v, want it open with its rows", c.label, rl)
		}
	}
	if got := r.Snaps[1].Store["folded:s1"]; got != `["plan"]` {
		t.Errorf("after folding: folded:s1 = %q, want [\"plan\"]", got)
	}
	if got := r.Snaps[4].Store["folded:s1"]; got != "[]" {
		t.Errorf("after unfolding: folded:s1 = %q, want []", got)
	}
	noLocalState(t, "fold", r.Snaps[4])

	file := filepath.Join(t.TempDir(), "store.json")
	runPanel(t, panelCase{scenario: "fold-set", storeFile: file, board: phaseColumns})
	r = runPanel(t, panelCase{scenario: "restart-read", storeFile: file, board: phaseColumns})
	if g := groupOf(t, r.Snaps[0], "group-plan"); !g.Folded || len(g.Rows) != 0 {
		t.Errorf("after restart: plan %+v, want it folded", g)
	}
	r = runPanel(t, panelCase{scenario: "restart-read", seed: `{"folded:s1":"not json"}`, board: phaseColumns})
	for _, g := range r.Snaps[0].Groups {
		if g.Folded {
			t.Errorf("stored bad fold: %s folded, want every group open", g.ID)
		}
	}
}

func TestPanelWorkingViewNewestFirst(t *testing.T) {
	r := runPanel(t, panelCase{scenario: "all-mode", seed: `{"view:s1":"working"}`, board: phaseColumns})
	if len(r.Snaps) != 2 {
		t.Fatalf("driver rendered %d times, want 2", len(r.Snaps))
	}
	phase := map[string]string{"sto_q": "queue", "sto_p1": "plan", "sto_p2": "plan", "sto_ap": "release", "sto_rl": "release", "sto_sh": "release", "sto_pk": "other"}
	state := map[string]string{"sto_q": "queued", "sto_p1": "plan", "sto_p2": "plan", "sto_ap": "approved", "sto_rl": "release", "sto_sh": "shipped", "sto_pk": "park"}
	for _, c := range []struct {
		label, order string
		s            panelSnap
	}{
		{"active", "sto_ap,sto_p2,sto_rl,sto_p1,sto_pk", r.Snaps[0]},
		{"all", "sto_sh,sto_ap,sto_p2,sto_rl,sto_p1,sto_q,sto_pk", r.Snaps[1]},
	} {
		if got := storyIDs(c.s); got != c.order {
			t.Errorf("%s: stories = %q, want %q newest updated first across phases", c.label, got, c.order)
		}
		if c.s.Headers != 0 || len(c.s.Groups) != 0 {
			t.Errorf("%s: %d group headers, want none in the working view", c.label, c.s.Headers)
		}
		for _, st := range c.s.Stories {
			id := strings.TrimPrefix(st.ID, "story-")
			if c.s.PhasesOf[id] != phase[id] || c.s.States[id] != state[id] {
				t.Errorf("%s: %s shows phase %q state %q, want %q %q", c.label, id, c.s.PhasesOf[id], c.s.States[id], phase[id], state[id])
			}
		}
	}
}

func callAfter(r panelRun, from int, want string) int {
	for i := from; i < len(r.Calls); i++ {
		if r.Calls[i] == want {
			return i
		}
	}
	return -1
}

func mineCalls(r panelRun) []string {
	var out []string
	for _, c := range r.Calls {
		if strings.HasPrefix(c, "story ") && strings.Contains(c, "--mine") {
			out = append(out, c)
		}
	}
	return out
}

func TestPanelMineSwitchAddsMine(t *testing.T) {
	for _, c := range []struct {
		name, verb string
		pc         panelCase
		views      int
	}{
		{"board", "board", panelCase{scenario: "mine", board: phaseColumns}, 2},
		{"list", "list", panelCase{scenario: "mine", stories: spaceStories}, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := runPanel(t, c.pc)
			if len(r.Snaps) != 3 {
				t.Fatalf("driver rendered %d times, want 3", len(r.Snaps))
			}
			s := r.Snaps[0]
			if s.MineSwitches != 1 || s.Switches != 3 || s.ViewSwitches != c.views || s.Mine != "off" {
				t.Errorf("switch row: %d mine pills (%q), %d mode pills, %d view pills; want 1 (off), 3, %d", s.MineSwitches, s.Mine, s.Switches, s.ViewSwitches, c.views)
			}
			if r.Snaps[1].Mine != "on" || r.Snaps[2].Mine != "off" {
				t.Errorf("mine after clicks = %q then %q, want on then off", r.Snaps[1].Mine, r.Snaps[2].Mine)
			}
			on := callAfter(r, 0, "story "+c.verb+" --json --open --mine")
			if on < 0 {
				t.Fatalf("calls = %v, want story %s --json --open --mine once mine is on", r.Calls, c.verb)
			}
			if callAfter(r, on+1, "story "+c.verb+" --json --open") < 0 {
				t.Errorf("calls = %v, want story %s --json --open after mine is turned off", r.Calls, c.verb)
			}
		})
	}
	t.Run("all", func(t *testing.T) {
		r := runPanel(t, panelCase{scenario: "mine-all", board: phaseColumns})
		s := r.Snaps[len(r.Snaps)-1]
		if s.Mine != "on" || s.Chip != "mode-all" {
			t.Errorf("mine %q, chip %q; want on with mode-all", s.Mine, s.Chip)
		}
		if got := mineCalls(r); len(got) == 0 || got[len(got)-1] != "story board --json --mine" {
			t.Errorf("mine calls = %v, want story board --json --mine with all", got)
		}
	})
}

func TestPanelMineFollowsSpace(t *testing.T) {
	r := runPanel(t, panelCase{scenario: "restart-read", board: phaseColumns})
	if s := r.Snaps[0]; s.Mine != "off" || s.MineSwitches != 1 {
		t.Errorf("untouched: mine %q with %d pills, want off with 1", s.Mine, s.MineSwitches)
	}
	if _, ok := r.Snaps[0].Store["mine:s1"]; ok {
		t.Errorf("untouched store = %v, want no mine:s1", r.Snaps[0].Store)
	}
	if got := mineCalls(r); len(got) != 0 {
		t.Errorf("untouched calls with --mine = %v, want none", got)
	}

	r = runPanel(t, panelCase{scenario: "mine-spaces", board: phaseColumns})
	if len(r.Snaps) != 4 {
		t.Fatalf("driver rendered %d times, want 4", len(r.Snaps))
	}
	if s := r.Snaps[1]; s.Mine != "on" || s.Store["mine:s1"] != "on" {
		t.Errorf("s1 on: mine %q, store %v; want on, mine:s1=on", s.Mine, s.Store)
	}
	if s := r.Snaps[2]; s.Mine != "off" {
		t.Errorf("s2: mine %q, want off", s.Mine)
	}
	if _, ok := r.Snaps[3].Store["mine:s2"]; ok {
		t.Errorf("store = %v, want nothing written for s2", r.Snaps[3].Store)
	}
	if s := r.Snaps[3]; s.Mine != "on" {
		t.Errorf("back to s1: mine %q, want on", s.Mine)
	}
	noLocalState(t, "mine spaces", r.Snaps[3])

	file := filepath.Join(t.TempDir(), "store.json")
	runPanel(t, panelCase{scenario: "mine-set", storeFile: file, board: phaseColumns})
	r = runPanel(t, panelCase{scenario: "restart-read", storeFile: file, board: phaseColumns})
	if r.Snaps[0].Mine != "on" || len(mineCalls(r)) == 0 {
		t.Errorf("another panel on the shared state: mine %q, mine calls %v; want on with --mine", r.Snaps[0].Mine, mineCalls(r))
	}

	r = runPanel(t, panelCase{scenario: "restart-read", seed: `{"mine:s1":"bogus"}`, board: phaseColumns})
	if r.Snaps[0].Mine != "off" || len(mineCalls(r)) != 0 {
		t.Errorf("stored bogus mine: mine %q, mine calls %v; want off with no --mine", r.Snaps[0].Mine, mineCalls(r))
	}

	r = runPanel(t, panelCase{scenario: "mine-pull", board: phaseColumns})
	s := r.Snaps[len(r.Snaps)-1]
	if s.Mine != "on" || callAfter(r, 0, "story board --json --open --mine") < 0 {
		t.Errorf("live pickup: mine %q, calls %v; want on with story board --json --open --mine", s.Mine, r.Calls)
	}
	noLocalState(t, "mine pull", s)
}

func TestPanelMineRefusalShown(t *testing.T) {
	const refusal = "--mine needs a satelle login: run satelle login"
	r := runPanel(t, panelCase{scenario: "mine", board: phaseColumns, mineRefuse: true})
	if len(r.Snaps) != 3 {
		t.Fatalf("driver rendered %d times, want 3", len(r.Snaps))
	}
	if len(r.Snaps[0].Stories) == 0 {
		t.Fatalf("before mine: no stories, want the board")
	}
	on := r.Snaps[1]
	if !strings.Contains(on.List, refusal) || strings.Contains(on.List, "satelle: ") {
		t.Errorf("refused list = %q, want satelle's refusal %q without the satelle: prefix", on.List, refusal)
	}
	if len(on.Stories) != 0 || len(on.Groups) != 0 {
		t.Errorf("refused: %d stories, %d groups; want the refusal in place of the tree", len(on.Stories), len(on.Groups))
	}
	if on.Mine != "on" || on.Store["mine:s1"] != "on" {
		t.Errorf("refused: mine %q, store %v; want the switch left on", on.Mine, on.Store)
	}
	off := r.Snaps[2]
	if off.Mine != "off" || strings.Contains(off.List, refusal) || len(off.Stories) == 0 {
		t.Errorf("mine off again: mine %q, list %q, %d stories; want off with the stories back", off.Mine, off.List, len(off.Stories))
	}

	r = runPanel(t, panelCase{scenario: "restart-read", board: phaseColumns, mineRefuse: true, seed: `{"mine:s1":"on"}`})
	if s := r.Snaps[0]; s.Mine != "on" || !strings.Contains(s.List, refusal) || len(s.Stories) != 0 {
		t.Errorf("seeded on: mine %q, list %q, %d stories; want on with the refusal shown", s.Mine, s.List, len(s.Stories))
	}
}

func reqJSON(t *testing.T, rows ...map[string]any) string {
	t.Helper()
	if rows == nil {
		rows = []map[string]any{}
	}
	b, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func steps(t *testing.T, s ...[]any) string {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

const decisionBody = `{"question":"Which store?","summary":"Redis is cheaper to run here.",` +
	`"options":[{"id":"a","label":"Redis","cost":"$5/mo"},{"id":"b","label":"Postgres","cost":"$0"}],"recommended":"a","details":"tech: TTL eviction"}`

func waitingReq(id string, extra map[string]any) map[string]any {
	row := map[string]any{"id": id, "item": "sto_" + id, "item_title": "Pick for " + id, "class": "decision",
		"addressee": []string{"ada@example.com"}, "state": "in_progress", "status": "open", "body": decisionBody,
		"opened_at": "2026-12-04T03:30:00Z", "seat": map[string]any{"machine": "home", "session": "8c3d"}}
	maps.Copy(row, extra)
	return row
}

func nodeOf(s panelSnap, id string) (string, bool) {
	for _, n := range s.Nodes {
		if n.ID == id {
			return n.Text, true
		}
	}
	return "", false
}

func textViewOf(s panelSnap, id string) (panelTextView, bool) {
	for _, v := range s.TextViews {
		if v.ID == id {
			return v, true
		}
	}
	return panelTextView{}, false
}

func nodeColor(s panelSnap, id string) (string, bool) {
	for _, n := range s.Nodes {
		if n.ID == id {
			return n.Color, true
		}
	}
	return "", false
}

func nodeIDs(s panelSnap, prefix string) []string {
	var out []string
	for _, n := range s.Nodes {
		if strings.HasPrefix(n.ID, prefix) {
			out = append(out, n.ID)
		}
	}
	return out
}

func requestIDs(s panelSnap) string {
	ids := make([]string, 0, len(s.Requests))
	for _, r := range s.Requests {
		ids = append(ids, strings.TrimPrefix(r.ID, "request-"))
	}
	return strings.Join(ids, ",")
}

func callCount(r panelRun, want string) int {
	n := 0
	for _, c := range r.Calls {
		if c == want {
			n++
		}
	}
	return n
}

var openTab = []any{"click", "tab-approvals"}

const (
	mineCall     = "request list --json --mine"
	everyoneCall = "request list --json"
)

func expand(id string) []any { return []any{"click", "reqrow-" + id} }

var clockPrefix = regexp.MustCompile(`^\d\d:\d\d:\d\d `)

func TestPanelApprovalsTabListsRequests(t *testing.T) {
	x, y := waitingReq("req_x", nil), waitingReq("req_y", map[string]any{"addressee": []string{"bob@example.com"}})
	r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, x), requests: reqJSON(t, x, y),
		steps: steps(t, []any{"snap"}, openTab, []any{"snap"}, []any{"click", "asked-everyone"}, []any{"snap"})})
	before, mine, everyone := r.Snaps[1], r.Snaps[2], r.Snaps[3]
	if before.Tabs != "tab-stories" || before.Approvals != nil {
		t.Errorf("before: tabs %q, approvals %v; want the Stories tab selected and no approvals view", before.Tabs, before.Approvals)
	}
	if before.ApprovalsCount == nil || *before.ApprovalsCount != "1" {
		t.Errorf("before: count chip %v, want 1 open request waiting on the operator on the Approvals tab", before.ApprovalsCount)
	}
	if mine.Tabs != "tab-approvals" || mine.Asked != "asked-mine" || requestIDs(mine) != "req_x" || mine.Lists != 0 || mine.FilterBoxes != 0 {
		t.Errorf("approvals: tabs %q, asked %q, requests %q, lists %d, filters %d; want waiting on you with req_x only and no story list",
			mine.Tabs, mine.Asked, requestIDs(mine), mine.Lists, mine.FilterBoxes)
	}
	if everyone.Asked != "asked-everyone" || requestIDs(everyone) != "req_x,req_y" {
		t.Errorf("everyone: asked %q, requests %q; want both requests", everyone.Asked, requestIDs(everyone))
	}
	if callCount(r, mineCall) == 0 || callCount(r, everyoneCall) == 0 || callCount(r, "request list --json --open --mine") != 0 {
		t.Errorf("calls = %v, want %q and %q and no --open --mine list", r.Calls, mineCall, everyoneCall)
	}
	for label, s := range map[string]panelSnap{"mine": mine, "everyone": everyone} {
		if s.ReqScope != "reqscope-active" {
			t.Errorf("%s: active or all switch = %q, want reqscope-active by default", label, s.ReqScope)
		}
	}
	if everyone.Store["tab:s1"] != "approvals" || everyone.Store["asked:s1"] != "everyone" {
		t.Errorf("store = %v, want tab:s1=approvals and asked:s1=everyone", everyone.Store)
	}
	noLocalState(t, "approvals", everyone)

	r = runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, x), requests: reqJSON(t, x, y), seed: `{"tab:s1":"approvals","asked:s1":"everyone"}`})
	if s := r.Snaps[0]; s.Tabs != "tab-approvals" || s.Asked != "asked-everyone" || requestIDs(s) != "req_x,req_y" {
		t.Errorf("restart: tabs %q, asked %q, requests %q; want the stored tab and filter", s.Tabs, s.Asked, requestIDs(s))
	}
}

func TestPanelApprovalsRowsUseTheStoryLayout(t *testing.T) {
	opened := time.Now().Add(-2 * time.Hour).UTC().Format(time.RFC3339)
	var rows []map[string]any
	ids := []string{"req_1", "req_2", "req_3", "req_4", "req_5"}
	origins := map[string]map[string]any{"req_1": {"role": "planner", "harness": "claude"}, "req_2": {"harness": "codex"}, "req_3": {}}
	for _, id := range ids {
		extra := map[string]any{"opened_by": "cy@example.com", "opened_at": opened, "class_title": "Decision: a choice"}
		if o, ok := origins[id]; ok {
			extra["opened_origin"] = o
		}
		rows = append(rows, waitingReq(id, extra))
	}
	r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, rows...), steps: steps(t, openTab, []any{"snap"})})
	s := r.Snaps[len(r.Snaps)-1]
	if requestIDs(s) != strings.Join(ids, ",") {
		t.Fatalf("requests = %q, want the five rows", requestIDs(s))
	}
	if got := nodeIDs(s, "reqcard-"); len(got) != 0 {
		t.Errorf("cards %v, want every row collapsed", got)
	}
	want := func(id, want string) {
		t.Helper()
		if got, ok := nodeOf(s, id); !ok || got != want {
			t.Errorf("%s = %q (%v), want %q", id, got, ok, want)
		}
	}
	for _, id := range ids {
		want("question-"+id, "Which store?")
		want("reqstatus-"+id, "open")
		want("reqid-"+id, id)
		chips := []string{"reqitem-" + id, "classpill-" + id, "reqstate-" + id, "raised-" + id, "askedby-" + id, "recpill-" + id, "waits-" + id}
		want(chips[0], "story:sto_"+id)
		want(chips[1], "class:decision")
		want(chips[2], "state:in_progress")
		want(chips[3], "raised by cy@example.com · 2h")
		want(chips[4], "asked by cy@example.com")
		want(chips[5], "recommended a")
		want(chips[6], "waits on ada@example.com")
		if got, ok := nodeOf(s, "rowtitle-"+id); ok {
			t.Errorf("rowtitle-%s = %q, want the story title only as the question's fallback", id, got)
		}
		q, badge, line, rid := nodeIndex(s, "question-"+id), nodeIndex(s, "reqstatus-"+id), nodeIndex(s, "reqchips-"+id), nodeIndex(s, "reqid-"+id)
		if q < 0 || badge < 0 || line < 0 || rid < 0 || q >= badge || badge >= line {
			t.Errorf("%s: question %d, badge %d, chips %d, id %d; want the question then the badge on the first line, chips below", id, q, badge, line, rid)
		}
		text, _ := nodeOf(s, "reqchips-"+id)
		for _, c := range chips {
			ci := nodeIndex(s, c)
			if ci <= line || ci >= rid {
				t.Errorf("%s at %d, want inside the chips line (%d) and before the request id (%d) on the right", c, ci, line, rid)
			}
			if got, _ := nodeOf(s, c); !strings.Contains(text, got) {
				t.Errorf("reqchips-%s = %q, want it to hold %q", id, text, got)
			}
		}
		if c, _ := nodeOf(s, "chevron-"+id); c != "▸" {
			t.Errorf("chevron-%s = %q, want ▸ collapsed", id, c)
		}
		if strings.Contains(func() string { c, _ := nodeOf(s, "request-"+id); return c }(), "Redis is cheaper") {
			t.Errorf("row %s shows the card's summary while collapsed", id)
		}
	}
	want("origin-req_1", "planner")
	want("origin-req_2", "codex")
	for _, id := range []string{"req_3", "req_4", "req_5"} {
		if got, ok := nodeOf(s, "origin-"+id); ok {
			t.Errorf("origin-%s = %q, want absent where the record has no role or harness", id, got)
		}
	}
}

func TestPanelApprovalsRowExpandsToItsCard(t *testing.T) {
	x, y := waitingReq("req_x", nil), waitingReq("req_y", map[string]any{"body": "Ship it **plain**?\nmore"})
	r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, x, y),
		steps: steps(t, openTab, expand("req_x"), []any{"snap"}, []any{"click", "sec-req_x:details"}, []any{"snap"},
			expand("req_x"), []any{"snap"}, expand("req_x"), []any{"press", "left"}, []any{"snap"},
			[]any{"press", "right"}, []any{"snap"}, []any{"press", "space"}, []any{"snap"}, []any{"press", "space"}, []any{"snap"},
			expand("req_y"), []any{"snap"})})
	s, details, closed, left, right, spaceShut, spaceOpen, plain := r.Snaps[1], r.Snaps[2], r.Snaps[3], r.Snaps[4], r.Snaps[5], r.Snaps[6], r.Snaps[7], r.Snaps[8]
	card, ok := nodeOf(s, "reqcard-req_x")
	if !ok || !strings.Contains(card, "Redis is cheaper") {
		t.Fatalf("card = %q (%v), want the summary under the row", card, ok)
	}
	if _, ok := nodeOf(s, "reqcard-req_y"); ok {
		t.Error("req_y opened with req_x")
	}
	if c, _ := nodeOf(s, "chevron-req_x"); c != "▾" {
		t.Errorf("chevron = %q, want ▾ expanded", c)
	}
	if got := strings.Join(nodeIDs(s, "select-req_x-"), ","); got != "select-req_x-a,select-req_x-b,select-req_x-reject" {
		t.Errorf("selects = %q, want a, b and reject all last", got)
	}
	a, _ := nodeOf(s, "option-req_x-a")
	b, _ := nodeOf(s, "option-req_x-b")
	rej, _ := nodeOf(s, "option-req_x-reject")
	if !strings.Contains(a, "Redis") || !strings.Contains(a, "$5/mo") || !strings.Contains(a, "recommended") || strings.Contains(b, "recommended") {
		t.Errorf("options a %q, b %q; want a with its cost marked recommended and b unmarked", a, b)
	}
	if !strings.Contains(rej, "Reject all") {
		t.Errorf("reject option = %q, want Reject all", rej)
	}
	if got, ok := nodeOf(s, "recommended-req_x"); ok {
		t.Errorf("recommendation line = %q, want none below the options", got)
	}
	if got, _ := nodeOf(s, "recpill-req_x"); got != "recommended a" {
		t.Errorf("row header pill = %q, want recommended a", got)
	}
	if _, ok := nodeOf(s, "note-req_x"); !ok {
		t.Error("the card has no note box")
	}
	if strings.Contains(card, "TTL eviction") {
		t.Errorf("card = %q, want the details folded", card)
	}
	if c, _ := nodeOf(details, "reqcard-req_x"); !strings.Contains(c, "TTL eviction") {
		t.Errorf("opened card = %q, want the details shown", c)
	}
	for label, snap := range map[string]panelSnap{"second click": closed, "left": left, "space on an open row": spaceShut} {
		if _, ok := nodeOf(snap, "reqcard-req_x"); ok {
			t.Errorf("%s: the card is still open", label)
		}
	}
	for label, snap := range map[string]panelSnap{"right": right, "space": spaceOpen} {
		if _, ok := nodeOf(snap, "reqcard-req_x"); !ok {
			t.Errorf("%s: the selected row did not open", label)
		}
	}
	if q, _ := nodeOf(plain, "question-req_y"); q != "Ship it **plain**?" {
		t.Errorf("row question = %q, want the body's first line", q)
	}
	if c, ok := nodeColor(plain, "reqbody-req_y"); !ok || c != "muted" {
		t.Errorf("reqbody-req_y colour = %q (shown %v), want the body as plain muted text", c, ok)
	}
	for id, want := range map[string]string{"reqline-req_y-0": "Ship it **plain**?", "reqline-req_y-1": "more"} {
		if got, ok := nodeOf(plain, id); !ok || got != want {
			t.Errorf("%s = %q (shown %v), want %q verbatim, markdown unrendered", id, got, ok, want)
		}
	}
	if got := nodeIDs(plain, "option-req_y-"); !slices.Equal(got, []string{"option-req_y-ack", "option-req_y-reject"}) {
		t.Errorf("plain body options = %v, want only ack and reject all", got)
	}
}

const markdownDecisionBody = "# Decision on sto_req_m: pick a store\n\n" +
	"Question. Which store should the cache use?\n\n" +
	"Redis is cheaper to run here.\n\n" +
	"Options:\n\n" +
	"- a: Use Redis (cost: one more service)\n" +
	"- b: Keep the file store (cost: timeouts under load)\n\n" +
	"Recommended: a\n\n" +
	"Answer it with satelle request answer req_m --option <id>.\n"

func TestPanelApprovalsMarkdownBodyShowsDecisionCard(t *testing.T) {
	m := waitingReq("req_m", map[string]any{"body": markdownDecisionBody})
	r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, m), steps: steps(t, openTab, []any{"snap"}, expand("req_m"), []any{"snap"})})
	row, s := r.Snaps[len(r.Snaps)-2], r.Snaps[len(r.Snaps)-1]
	if got, _ := nodeOf(row, "question-req_m"); got != "Which store should the cache use?" {
		t.Errorf("row question = %q, want the Question paragraph, not the heading", got)
	}
	if got, _ := nodeOf(row, "recpill-req_m"); got != "recommended a" {
		t.Errorf("row pill = %q, want recommended a", got)
	}
	for id, want := range map[string]string{
		"cardq-req_m": "Which store should the cache use?", "reason-req_m": "Redis is cheaper to run here.",
		"optname-req_m-a": "Option A", "optlabel-req_m-a": "Use Redis", "optcost-req_m-a": "Cost one more service",
		"optname-req_m-b": "Option B", "optlabel-req_m-b": "Keep the file store", "optcost-req_m-b": "Cost timeouts under load",
	} {
		if got, ok := nodeOf(s, id); !ok || got != want {
			t.Errorf("%s = %q (shown %v), want %q", id, got, ok, want)
		}
	}
	if _, ok := nodeOf(s, "optrec-req_m-a"); !ok {
		t.Error("option a is not marked recommended")
	}
	if _, ok := nodeOf(s, "optrec-req_m-b"); ok {
		t.Error("option b is marked recommended")
	}
	card, _ := nodeOf(s, "reqcard-req_m")
	for _, gone := range []string{"Decision on", "Recommended:", "Answer it", "Options:"} {
		if strings.Contains(card, gone) {
			t.Errorf("card = %q, want no %q", card, gone)
		}
	}
	if _, ok := nodeOf(s, "reqbody-req_m"); ok {
		t.Error("the markdown body is also shown as text under its card")
	}
	if got := nodeIDs(s, "select-req_m-"); !slices.Equal(got, []string{"select-req_m-ack", "select-req_m-reject"}) {
		t.Errorf("selects = %v, want the listed options display only and ack and reject all selectable", got)
	}
}

func TestPanelApprovalsMarkdownOptionsAreDisplayOnly(t *testing.T) {
	m := waitingReq("req_m", map[string]any{"body": markdownDecisionBody, "status": "answered", "answer_option": "ack",
		"answered_by": "ada@example.com", "answered_at": "2026-12-04T03:45:00Z"})
	r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, m), requests: reqJSON(t, m),
		steps: steps(t, openTab, []any{"click", "reqscope-all"}, settledRowClick("req_m"), []any{"snap"})})
	s := r.Snaps[len(r.Snaps)-1]
	for _, id := range []string{"option-req_m-a", "option-req_m-b"} {
		if _, ok := nodeOf(s, id); !ok {
			t.Errorf("the card has no %s", id)
		}
	}
	if got := append(nodeIDs(s, "change-req_m-"), nodeIDs(s, "select-req_m-")...); len(got) != 0 {
		t.Errorf("markdown options offer %v, want them display only", got)
	}
}

func TestPanelApprovalsNonJSONOpenOffersAckAndRejectAll(t *testing.T) {
	m := waitingReq("req_m", map[string]any{"body": markdownDecisionBody})
	y := waitingReq("req_y", map[string]any{"body": "Ship it **plain**?\nmore"})
	r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, m, y), env: []string{"FAKE_ACT_LINE=answered req_y: ack"},
		steps: steps(t, openTab, expand("req_m"), []any{"snap"}, expand("req_y"), []any{"snap"}, []any{"click", "select-req_y-ack"}, []any{"snap"})})
	for i, id := range []string{"req_m", "req_y"} {
		s := r.Snaps[len(r.Snaps)-3+i]
		if got := nodeIDs(s, "select-"+id+"-"); !slices.Equal(got, []string{"select-" + id + "-ack", "select-" + id + "-reject"}) {
			t.Errorf("%s selects = %v, want ack and reject all", id, got)
		}
		if got, _ := nodeOf(s, "optname-"+id+"-ack"); got != "Ack" {
			t.Errorf("%s ack block = %q, want Ack", id, got)
		}
		if got, _ := nodeOf(s, "option-"+id+"-reject"); !strings.Contains(got, "Reject all") {
			t.Errorf("%s reject block = %q, want Reject all", id, got)
		}
		opts := nodeIDs(s, "option-"+id+"-")
		if len(opts) < 2 || opts[len(opts)-2] != "option-"+id+"-ack" || opts[len(opts)-1] != "option-"+id+"-reject" {
			t.Errorf("%s options = %v, want ack then reject all last", id, opts)
		}
	}
	at := slices.Index(r.Calls, "request answer req_y --option ack")
	if at < 0 || at+1 >= len(r.Calls) || r.Calls[at+1] != "as-person argc=5 SATELLE_SESSION=unset" {
		t.Fatalf("calls = %v, want request answer req_y --option ack run as the person", r.Calls)
	}
}

func TestPanelApprovalsSettledNonJSONShowsNeither(t *testing.T) {
	m := waitingReq("req_m", map[string]any{"body": markdownDecisionBody, "status": "answered", "answer_option": "ack",
		"answered_by": "ada@example.com", "answered_at": "2026-12-04T03:45:00Z"})
	y := waitingReq("req_y", map[string]any{"body": "Ship it **plain**?\nmore", "status": "answered", "answer_option": "reject",
		"answered_by": "ada@example.com", "answered_at": "2026-12-04T03:45:00Z"})
	w := waitingReq("req_w", map[string]any{"body": "Ship it?", "status": "withdrawn", "withdrawn_by": "cy@example.com",
		"withdrawn_at": "2026-12-04T03:50:00Z"})
	c := waitingReq("req_c", map[string]any{"body": "Ship it?", "status": "actioned", "answer_option": "ack",
		"answered_by": "ada@example.com", "answered_at": "2026-12-04T03:45:00Z", "actioned_by": "worker@example.com"})
	r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, m, y, w, c), requests: reqJSON(t, m, y, w, c),
		steps: steps(t, openTab, []any{"click", "reqscope-all"}, []any{"click", "asked-everyone"},
			settledRowClick("req_m"), []any{"snap"}, settledRowClick("req_y"), []any{"snap"},
			settledRowClick("req_w"), []any{"snap"}, settledRowClick("req_c"), []any{"snap"})})
	n := len(r.Snaps)
	for i, tc := range []struct{ id, decision string }{
		{"req_m", "answered Ack"}, {"req_y", "answered Reject all"}, {"req_w", "withdrawn"}, {"req_c", "answered Ack"},
	} {
		s := r.Snaps[n-4+i]
		if _, ok := nodeOf(s, "reqcard-"+tc.id); !ok {
			t.Fatalf("%s: no card opened", tc.id)
		}
		for _, id := range []string{"option-" + tc.id + "-ack", "option-" + tc.id + "-reject"} {
			if _, ok := nodeOf(s, id); ok {
				t.Errorf("settled %s shows %s, want neither ack nor reject all", tc.id, id)
			}
		}
		if got := append(nodeIDs(s, "change-"+tc.id+"-"), nodeIDs(s, "select-"+tc.id+"-")...); len(got) != 0 {
			t.Errorf("settled %s offers %v", tc.id, got)
		}
		if got, _ := nodeOf(s, "decisionopt-"+tc.id); !strings.Contains(got, tc.decision) {
			t.Errorf("decisionopt-%s = %q, want %q", tc.id, got, tc.decision)
		}
	}
	if _, ok := nodeOf(r.Snaps[n-4], "option-req_m-a"); !ok {
		t.Error("settled markdown card lost its display option a")
	}
}

func TestPanelApprovalsOptionLineNeedsACost(t *testing.T) {
	z := waitingReq("req_z", map[string]any{"body": "# Note\n- a: Use Redis"})
	r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, z), steps: steps(t, openTab, expand("req_z"), []any{"snap"})})
	s := r.Snaps[len(r.Snaps)-1]
	if _, ok := nodeOf(s, "reqbody-req_z"); !ok {
		t.Error("a list without (cost: ...) did not show as plain text")
	}
	for _, id := range []string{"option-req_z-a", "cardq-req_z"} {
		if _, ok := nodeOf(s, id); ok {
			t.Errorf("a list without (cost: ...) was read as a card: %s shown", id)
		}
	}
	if got, _ := nodeOf(s, "reqline-req_z-0"); got != "# Note" {
		t.Errorf("reqline-req_z-0 = %q, want the heading unrendered", got)
	}
}

func TestPanelApprovalsCardColoursRejectAllAndRecommendedSelect(t *testing.T) {
	plain := waitingReq("req_p", map[string]any{"body": `{"question":"Which store?","options":[{"id":"a","label":"Redis"},{"id":"b","label":"Postgres"}]}`})
	r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, waitingReq("req_x", nil), plain),
		steps: steps(t, openTab, expand("req_x"), []any{"snap"}, expand("req_p"), []any{"snap"})})
	s, p := r.Snaps[1], r.Snaps[2]
	colour := func(snap panelSnap, id, want string) {
		t.Helper()
		if got, ok := nodeColor(snap, id); !ok || got != want {
			t.Errorf("%s colour = %q (%v), want %s", id, got, ok, want)
		}
	}
	colour(s, "select-req_x-reject", "ansi1")
	colour(s, "optname-req_x-reject", "ansi1")
	colour(s, "select-req_x-a", "ansi2")
	colour(s, "select-req_x-b", "muted")
	for _, id := range []string{"optname-req_x-a", "optname-req_x-b"} {
		if got, _ := nodeColor(s, id); got == "ansi1" || got == "ansi2" {
			t.Errorf("%s colour = %q, want the default colour", id, got)
		}
	}
	colour(p, "select-req_p-a", "muted")
	colour(p, "select-req_p-b", "muted")
	colour(p, "select-req_p-reject", "ansi1")
}

type wantBlock struct {
	opt, name, label, cost string
	recommended            bool
}

func namedKids(o panelOutline) []string {
	var out []string
	for _, k := range o.Kids {
		if k.ID != "" {
			out = append(out, k.ID)
		}
	}
	return out
}

func kidOf(o panelOutline, id string) (panelOutline, bool) {
	for _, k := range o.Kids {
		if k.ID == id {
			return k, true
		}
	}
	return panelOutline{}, false
}

func holds(o panelOutline, id string) bool {
	if o.ID == id {
		return true
	}
	for _, k := range o.Kids {
		if holds(k, id) {
			return true
		}
	}
	return false
}

func walk(o panelOutline, f func(panelOutline)) {
	f(o)
	for _, k := range o.Kids {
		walk(k, f)
	}
}

func cardBlocks(t *testing.T, s panelSnap, req string, want []wantBlock) {
	t.Helper()
	col, ok := s.CardCols["cardcol-"+req]
	if !ok {
		t.Fatalf("%s: no card column in %v", req, slices.Collect(maps.Keys(s.CardCols)))
	}
	if col.Dir != "v" {
		t.Errorf("%s: card column dir = %q, want one vertical column", req, col.Dir)
	}
	var rows []string
	for _, id := range namedKids(col) {
		for _, p := range []string{"cardq-", "reason-", "options-", "recommended-", "details-"} {
			if strings.HasPrefix(id, p) {
				rows = append(rows, id)
			}
		}
	}
	if got, w := strings.Join(rows, ","), strings.Join([]string{"cardq-" + req, "reason-" + req, "options-" + req, "details-" + req}, ","); got != w {
		t.Errorf("%s: card rows = %q, want %q", req, got, w)
	}
	if q, _ := kidOf(col, "cardq-"+req); q.Text != "Which store?" {
		t.Errorf("%s: question row = %q, want Which store?", req, q.Text)
	}
	opts, _ := kidOf(col, "options-"+req)
	var seq []string
	for i, b := range want {
		if i > 0 {
			seq = append(seq, "optdiv-"+req+"-"+b.opt)
		}
		seq = append(seq, "option-"+req+"-"+b.opt)
	}
	if got := strings.Join(namedKids(opts), ","); got != strings.Join(seq, ",") {
		t.Errorf("%s: option list = %q, want %q", req, got, strings.Join(seq, ","))
	}
	for _, b := range want {
		k := req + "-" + b.opt
		block, ok := kidOf(opts, "option-"+k)
		if !ok {
			continue
		}
		rowsWant := []string{"opthead-" + k}
		if b.label != "" {
			rowsWant = append(rowsWant, "optlabel-"+k)
		}
		if b.cost != "" {
			rowsWant = append(rowsWant, "optcost-"+k)
		}
		if got := strings.Join(namedKids(block), ","); got != strings.Join(rowsWant, ",") {
			t.Errorf("%s: block rows = %q, want %q", k, got, strings.Join(rowsWant, ","))
		}
		head, _ := kidOf(block, "opthead-"+k)
		if head.Dir != "h" || !strings.Contains(head.Text, b.name) {
			t.Errorf("%s: header dir %q text %q, want one row holding %q", k, head.Dir, head.Text, b.name)
		}
		if ids := namedKids(head); len(ids) == 0 || ids[len(ids)-1] != "select-"+k {
			t.Errorf("%s: header ids %v, want select-%s right of them", k, ids, k)
		}
		if _, rec := kidOf(head, "optrec-"+k); rec != b.recommended {
			t.Errorf("%s: recommended marker %v, want %v", k, rec, b.recommended)
		}
		if b.cost != "" && strings.Contains(head.Text, b.cost) {
			t.Errorf("%s: header %q holds the cost", k, head.Text)
		}
		if b.label != "" && !strings.Contains(b.name, b.label) && strings.Contains(head.Text, b.label) {
			t.Errorf("%s: header %q holds the label", k, head.Text)
		}
		if l, _ := kidOf(block, "optlabel-"+k); l.Text != b.label {
			t.Errorf("%s: label row = %q, want %q", k, l.Text, b.label)
		}
		if c, ok := kidOf(block, "optcost-"+k); b.cost != "" && c.Text != "Cost "+b.cost || b.cost == "" && ok {
			t.Errorf("%s: cost row = %q (%v), want %q", k, c.Text, ok, b.cost)
		}
		walk(col, func(o panelOutline) {
			if o.Dir == "h" && holds(o, "optlabel-"+k) && (holds(o, "optcost-"+k) || holds(o, "select-"+k)) {
				t.Errorf("%s: row %q holds the label beside its cost or Select", k, o.ID)
			}
		})
	}
}

func TestPanelApprovalsCardOptionBlocks(t *testing.T) {
	r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, waitingReq("req_x", nil)), steps: steps(t, openTab, expand("req_x"), []any{"snap"})})
	cardBlocks(t, r.Snaps[len(r.Snaps)-1], "req_x", []wantBlock{
		{opt: "a", name: "Option A", label: "Redis", cost: "$5/mo", recommended: true},
		{opt: "b", name: "Option B", label: "Postgres", cost: "$0"},
		{opt: "reject", name: "Reject all"},
	})

	body := `{"question":"Which store?","summary":"Redis is cheaper to run here.","options":[{"id":"a","label":"Redis","cost":"$5/mo"},` +
		`{"id":"b","label":"Postgres","cost":"$0"},{"id":"c","label":"SQLite"}],"recommended":"a","details":"tech: TTL eviction"}`
	r = runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, waitingReq("req_x", map[string]any{"body": body})), steps: steps(t, openTab, expand("req_x"), []any{"snap"})})
	cardBlocks(t, r.Snaps[len(r.Snaps)-1], "req_x", []wantBlock{
		{opt: "a", name: "Option A", label: "Redis", cost: "$5/mo", recommended: true},
		{opt: "b", name: "Option B", label: "Postgres", cost: "$0"},
		{opt: "c", name: "Option C", label: "SQLite"},
		{opt: "reject", name: "Reject all"},
	})
}

func TestPanelApprovalsHeaderCounts(t *testing.T) {
	x := waitingReq("req_x", map[string]any{"class_title": "Decision: a choice"})
	y := waitingReq("req_y", map[string]any{"addressee": []string{"bob@example.com"}, "class": "approval", "class_title": "Approval"})
	w := waitingReq("req_w", map[string]any{"status": "withdrawn", "class_title": "Decision: a choice"})
	r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, x), requests: reqJSON(t, x, y, w),
		steps: steps(t, openTab, []any{"snap"}, []any{"click", "asked-everyone"}, []any{"snap"}, []any{"click", "reqscope-all"}, []any{"snap"})})
	mine, everyone, everyoneAll := r.Snaps[1], r.Snaps[2], r.Snaps[3]
	for label, s := range map[string]panelSnap{"mine": mine, "everyone": everyone, "everyone all": everyoneAll} {
		if got, _ := nodeOf(s, "asked-mine"); got != "waiting on you (1)" {
			t.Errorf("%s: asked-mine = %q, want waiting on you (1)", label, got)
		}
		if got, _ := nodeOf(s, "asked-everyone"); got != "everyone (2)" {
			t.Errorf("%s: asked-everyone = %q, want everyone (2)", label, got)
		}
		if s.ApprovalsCount == nil || *s.ApprovalsCount != "1" {
			t.Errorf("%s: tab count %v, want 1, the waiting on you count", label, s.ApprovalsCount)
		}
		if got, _ := nodeOf(s, "approvals-title"); got != "Approvals" {
			t.Errorf("%s: title = %q", label, got)
		}
		if got, _ := nodeOf(s, "approvals-refreshed"); !regexp.MustCompile(`^refreshed \d\d:\d\d:\d\d \(.+\)$`).MatchString(got) {
			t.Errorf("%s: refreshed = %q, want refreshed HH:MM:SS (duration)", label, got)
		}
		if _, ok := nodeOf(s, "approvals-badge"); !ok {
			t.Errorf("%s: no approvals-badge in the header", label)
		}
		_, active := nodeOf(s, "reqscope-active")
		_, all := nodeOf(s, "reqscope-all")
		if !active || !all {
			t.Errorf("%s: scope switch reqscope-active %v, reqscope-all %v, want both", label, active, all)
		}
		if got, ok := nodeOf(s, "approvals-subtitle"); ok {
			t.Errorf("%s: approvals-subtitle present (%q), want no class_title subtitle in the header", label, got)
		}
	}
	for id, want := range map[string]string{"classpill-req_x": "class:decision", "classpill-req_y": "class:approval"} {
		if got, _ := nodeOf(everyone, id); got != want {
			t.Errorf("everyone %s = %q, want %q, each row keeps its class chip", id, got, want)
		}
	}
	if got, _ := nodeOf(mine, "approvals-badge"); got != "1" {
		t.Errorf("mine badge = %q, want 1", got)
	}
	if got, _ := nodeOf(everyone, "approvals-badge"); got != "2" {
		t.Errorf("everyone badge = %q, want 2, the open requests under active", got)
	}
	if got, _ := nodeOf(everyoneAll, "approvals-badge"); got != "3" {
		t.Errorf("everyone all badge = %q, want 3, the open requests and the settled line", got)
	}
	if callCount(r, mineCall) == 0 || callCount(r, everyoneCall) == 0 {
		t.Errorf("calls = %v, want %q and %q", r.Calls, mineCall, everyoneCall)
	}
}

func TestPanelApprovalsSettledLines(t *testing.T) {
	x := waitingReq("req_x", nil)
	w := waitingReq("req_w", map[string]any{"status": "withdrawn", "withdrawn_by": "cy@example.com", "withdrawn_at": "2026-12-04T03:50:00Z"})
	r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, x, answeredReq("req_a")), requests: reqJSON(t, x, answeredReq("req_a"), w),
		steps: steps(t, openTab, []any{"click", "asked-everyone"}, []any{"click", "reqscope-all"}, []any{"snap"},
			[]any{"click", "asked-mine"}, []any{"snap"}, []any{"click", "reqscope-active"}, []any{"snap"})})
	everyone, mineAll, mine := r.Snaps[1], r.Snaps[2], r.Snaps[3]
	if requestIDs(everyone) != "req_x,req_a,req_w" {
		t.Errorf("everyone = %q, want the open row then the settled lines", requestIDs(everyone))
	}
	a, _ := nodeOf(everyone, "settled-req_a")
	for _, want := range []string{"answered a", "ada@example.com", "answered, waiting on its worker"} {
		if !strings.Contains(a, want) {
			t.Errorf("settled-req_a = %q, want %q", a, want)
		}
	}
	if got, _ := nodeOf(everyone, "settled-req_w"); !strings.Contains(got, "withdrawn by cy@example.com") {
		t.Errorf("settled-req_w = %q, want withdrawn and the withdrawer", got)
	}
	for _, id := range []string{"req_a", "req_w"} {
		for _, prefix := range []string{"reqrow-", "reqcard-"} {
			if _, ok := nodeOf(everyone, prefix+id); ok {
				t.Errorf("%s has %s: a collapsed settled line is not an open row and shows no card", id, prefix)
			}
		}
		for _, prefix := range []string{"select-", "change-"} {
			if got := nodeIDs(everyone, prefix+id); len(got) != 0 {
				t.Errorf("%s offers %v", id, got)
			}
		}
		for _, n := range everyone.Nodes {
			if n.ID == "request-"+id && n.Color != "dim" {
				t.Errorf("%s color = %q, want dim", id, n.Color)
			}
		}
	}
	if requestIDs(mineAll) != "req_x,req_a" || !slices.Equal(nodeIDs(mineAll, "settled-"), []string{"settled-req_a"}) {
		t.Errorf("waiting on you under all: requests %q, settled %v; want the open request and its answered line", requestIDs(mineAll), nodeIDs(mineAll, "settled-"))
	}
	if requestIDs(mine) != "req_x" || len(nodeIDs(mine, "settled-")) != 0 {
		t.Errorf("waiting on you under active: requests %q, settled %v; want only the open request", requestIDs(mine), nodeIDs(mine, "settled-"))
	}
}

func settledRowClick(id string) []any { return []any{"click", "settledrow-" + id} }

func TestPanelApprovalsSettledCardShowsDecision(t *testing.T) {
	a := answeredReq("req_a")
	maps.Copy(a, map[string]any{"answered_proof": "terminal", "answered_source": "cli", "act_identity": "ada", "act_result": "merged"})
	w := waitingReq("req_w", map[string]any{"status": "withdrawn", "withdrawn_by": "cy@example.com", "withdrawn_at": "2026-12-04T03:50:00Z"})
	r := runPanel(t, panelCase{scenario: "steps", requests: reqJSON(t, a, w),
		steps: steps(t, openTab, []any{"click", "reqscope-all"}, []any{"click", "asked-everyone"},
			settledRowClick("req_a"), []any{"snap"}, settledRowClick("req_w"), []any{"snap"})})
	s, sw := r.Snaps[len(r.Snaps)-2], r.Snaps[len(r.Snaps)-1]
	if _, ok := nodeOf(s, "reqcard-req_a"); !ok {
		t.Fatalf("clicking the settled line opened no card; nodes %v", nodeIDs(s, "req"))
	}
	if got, _ := nodeOf(s, "cardq-req_a"); got != "Which store?" {
		t.Errorf("question = %q", got)
	}
	for _, id := range []string{"reason-req_a", "option-req_a-a", "option-req_a-b", "option-req_a-reject", "details-req_a", "note-req_a", "sec-req_a:notes", "optchosen-req_a-a"} {
		if _, ok := nodeOf(s, id); !ok {
			t.Errorf("the settled card has no %s", id)
		}
	}
	for id, wants := range map[string][]string{
		"decisionopt-req_a": {"answered", "Option A", "Redis"},
		"decisionby-req_a":  {"ada@example.com"},
		"decisionhow-req_a": {"proof terminal", "via cli"},
		"decisionact-req_a": {"acted as ada", "merged"},
	} {
		got, _ := nodeOf(s, id)
		for _, want := range wants {
			if !strings.Contains(got, want) {
				t.Errorf("%s = %q, want %q", id, got, want)
			}
		}
	}
	if _, ok := nodeOf(s, "optchosen-req_a-b"); ok {
		t.Error("an option not chosen is marked chosen")
	}
	if _, ok := nodeOf(s, "actioned-req_a"); ok {
		t.Error("an answered request not yet actioned shows actioned")
	}
	if got := nodeIDs(s, "change-req_a-"); len(got) != 0 {
		t.Errorf("change = %v, want none on a request not addressed to me", got)
	}
	if _, ok := nodeOf(sw, "reqcard-req_a"); ok {
		t.Error("req_a stayed open after opening req_w; want one card open at a time")
	}
	if got, _ := nodeOf(sw, "decisionopt-req_w"); !strings.Contains(got, "withdrawn") {
		t.Errorf("decisionopt-req_w = %q, want withdrawn", got)
	}
	if got, _ := nodeOf(sw, "decisionby-req_w"); !strings.Contains(got, "cy@example.com") {
		t.Errorf("decisionby-req_w = %q, want the withdrawer", got)
	}
	if got := append(nodeIDs(sw, "change-req_w-"), nodeIDs(sw, "select-req_w-")...); len(got) != 0 {
		t.Errorf("withdrawn card offers %v", got)
	}
	if got, _ := nodeColor(sw, "request-req_w"); got != "dim" {
		t.Errorf("request-req_w color = %q, want the settled line still dim", got)
	}
}

func wantSelectable(t *testing.T, s panelSnap, want map[string]string) {
	t.Helper()
	for id, text := range want {
		v, ok := textViewOf(s, id)
		if !ok || !v.Selectable {
			t.Errorf("%s: TextView %v, selectable %v; want a selectable TextView", id, ok, v.Selectable)
		}
		if text == "" {
			continue
		}
		if got, _ := nodeOf(s, id); got != text {
			t.Errorf("%s shows %q, want %q", id, got, text)
		}
	}
}

func TestPanelApprovalsCardTextIsSelectable(t *testing.T) {
	body := `{"question":"Which store?","summary":"Redis is cheaper to run here.",` +
		`"options":[{"id":"a","label":"Redis","cost":"$5/mo","description":"One more service to run."},{"id":"b","label":"Postgres"}]}`
	r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, waitingReq("req_s", map[string]any{"body": body})),
		steps: steps(t, openTab, expand("req_s"), []any{"snap"})})
	wantSelectable(t, r.Snaps[len(r.Snaps)-1], map[string]string{
		"cardq-req_s": "Which store?", "reason-req_s": "Redis is cheaper to run here.", "optlabel-req_s-a": "Redis",
		"optcost-req_s-a": "Cost $5/mo", "optdesc-req_s-a": "One more service to run.",
	})
}

func TestPanelApprovalsPlainBodyAndDetailsAreSelectable(t *testing.T) {
	x, y := waitingReq("req_x", nil), waitingReq("req_y", map[string]any{"body": "Ship it **plain**?\nmore"})
	r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, x, y),
		steps: steps(t, openTab, expand("req_y"), []any{"snap"}, expand("req_x"), []any{"click", "sec-req_x:details"}, []any{"snap"})})
	plain, details := r.Snaps[len(r.Snaps)-2], r.Snaps[len(r.Snaps)-1]
	wantSelectable(t, plain, map[string]string{"reqline-req_y-0": "Ship it **plain**?", "reqline-req_y-1": "more"})
	wantSelectable(t, details, map[string]string{"detailstext-req_x": "tech: TTL eviction"})
}

func TestPanelApprovalsDecisionLinesAreSelectable(t *testing.T) {
	a := answeredReq("req_a")
	maps.Copy(a, map[string]any{"answered_proof": "terminal", "answered_source": "cli", "act_identity": "ada", "act_result": "merged"})
	c := answeredReq("req_c")
	maps.Copy(c, map[string]any{"status": "actioned", "actioned_by": "bo@example.com", "actioned_at": "2026-12-04T04:00:00Z"})
	r := runPanel(t, panelCase{scenario: "steps", requests: reqJSON(t, a, c),
		steps: steps(t, openTab, []any{"click", "reqscope-all"}, []any{"click", "asked-everyone"},
			settledRowClick("req_a"), []any{"snap"}, settledRowClick("req_c"), []any{"snap"})})
	s, sc := r.Snaps[len(r.Snaps)-2], r.Snaps[len(r.Snaps)-1]
	wantSelectable(t, s, map[string]string{"decisionopt-req_a": "", "decisionby-req_a": "", "decisionhow-req_a": "", "decisionact-req_a": ""})
	wantSelectable(t, sc, map[string]string{"actioned-req_c": ""})
	if got, _ := nodeColor(sc, "actioned-req_c"); got != "done" {
		t.Errorf("actioned-req_c colour = %q, want done", got)
	}
}

func TestPanelApprovalsSelectableTextIsLiteral(t *testing.T) {
	const punct = "!\"#$%&'()*+,-./:;<=>?@[\\]^_`{|}~"
	question := "Use *a* _b_ # `c`"
	body, err := json.Marshal(map[string]any{"question": question, "summary": punct, "details": "one\ntwo",
		"options": []map[string]any{{"id": "a", "label": "x"}}})
	if err != nil {
		t.Fatal(err)
	}
	r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, waitingReq("req_l", map[string]any{"body": string(body)})),
		steps: steps(t, openTab, expand("req_l"), []any{"click", "sec-req_l:details"}, []any{"snap"})})
	s := r.Snaps[len(r.Snaps)-1]
	var escaped strings.Builder
	for _, ch := range punct {
		escaped.WriteString("\\" + string(ch))
	}
	for id, want := range map[string][2]string{
		"cardq-req_l":       {"Use \\*a\\* \\_b\\_ \\# \\`c\\`", question},
		"reason-req_l":      {escaped.String(), punct},
		"detailstext-req_l": {"one  \ntwo", "one\ntwo"},
	} {
		v, ok := textViewOf(s, id)
		if !ok || v.MD != want[0] {
			t.Errorf("%s markdown = %q (built %v), want %q", id, v.MD, ok, want[0])
		}
		if got, _ := nodeOf(s, id); got != want[1] {
			t.Errorf("%s shows %q, want the source text %q", id, got, want[1])
		}
	}
}
func TestPanelApprovalsChangeAnswer(t *testing.T) {
	a := answeredReq("req_a")
	a["body_version"] = 2
	changed := answeredReq("req_a")
	maps.Copy(changed, map[string]any{"body_version": 2, "answer_option": "b"})
	r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, a), requests: reqJSON(t, a),
		reqMineAnswered: reqJSON(t, changed), requestsAnswered: reqJSON(t, changed),
		steps: steps(t, openTab, []any{"click", "reqscope-all"}, settledRowClick("req_a"), []any{"snap"},
			[]any{"click", "change-req_a-b"}, []any{"snap"})})
	before, after := r.Snaps[len(r.Snaps)-2], r.Snaps[len(r.Snaps)-1]
	if got := nodeIDs(before, "change-req_a-"); !slices.Equal(got, []string{"change-req_a-a", "change-req_a-b", "change-req_a-reject"}) {
		t.Errorf("change = %v, want a change button on each option", got)
	}
	if got := nodeIDs(before, "select-req_a-"); len(got) != 0 {
		t.Errorf("select = %v, want none on an answered request", got)
	}
	at := slices.Index(r.Calls, "request answer req_a --option b --version 2")
	if at < 0 || at+1 >= len(r.Calls) || r.Calls[at+1] != "as-person argc=7 SATELLE_SESSION=unset" {
		t.Fatalf("calls = %v, want request answer req_a --option b --version 2 run as the person", r.Calls)
	}
	if callAfter(r, at+1, mineCall) < 0 {
		t.Errorf("calls = %v, want the list re-read after the change", r.Calls)
	}
	if _, ok := nodeOf(after, "reqcard-req_a"); !ok {
		t.Fatal("the card closed across the refresh after the change")
	}
	if got, _ := nodeOf(after, "decisionopt-req_a"); !strings.Contains(got, "Option B") {
		t.Errorf("decisionopt-req_a = %q, want the new answer Option B", got)
	}
	if _, ok := nodeOf(after, "optchosen-req_a-b"); !ok {
		t.Error("option b is not marked chosen after the change")
	}
	if got, _ := nodeOf(after, "approvals-banner"); !strings.Contains(got, "answered req_a: b") {
		t.Errorf("banner = %q, want satelle's answer", got)
	}
}

func TestPanelApprovalsChangeNeedsMine(t *testing.T) {
	r := runPanel(t, panelCase{scenario: "steps", requests: reqJSON(t, answeredReq("req_a")),
		steps: steps(t, openTab, []any{"click", "asked-everyone"}, []any{"click", "reqscope-all"}, settledRowClick("req_a"), []any{"snap"})})
	s := r.Snaps[len(r.Snaps)-1]
	if _, ok := nodeOf(s, "reqcard-req_a"); !ok {
		t.Fatal("no card for the answered request")
	}
	if got := nodeIDs(s, "change-req_a-"); len(got) != 0 {
		t.Errorf("change = %v, want none on a request not addressed to me", got)
	}
}

func TestPanelApprovalsActionedCardOffersNoChange(t *testing.T) {
	c := answeredReq("req_c")
	maps.Copy(c, map[string]any{"status": "actioned", "actioned_by": "worker@example.com", "actioned_at": "2026-12-04T04:00:00Z"})
	r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, c), requests: reqJSON(t, c),
		steps: steps(t, openTab, []any{"click", "reqscope-all"}, settledRowClick("req_c"), []any{"snap"})})
	s := r.Snaps[len(r.Snaps)-1]
	got, ok := nodeOf(s, "actioned-req_c")
	if !ok || !strings.Contains(got, "actioned by worker@example.com") || !strings.Contains(got, " · ") {
		t.Errorf("actioned-req_c = %q (%v), want actioned, by whom and when", got, ok)
	}
	if got, _ := nodeOf(s, "decisionopt-req_c"); !strings.Contains(got, "Option A") {
		t.Errorf("decisionopt-req_c = %q, want the answer kept", got)
	}
	if got := append(nodeIDs(s, "change-req_c-"), nodeIDs(s, "select-req_c-")...); len(got) != 0 {
		t.Errorf("actioned card offers %v, want no change", got)
	}
}

func TestPanelApprovalsActiveOrAll(t *testing.T) {
	x := waitingReq("req_x", nil)
	y := waitingReq("req_y", map[string]any{"addressee": []string{"bob@example.com"}})
	a := answeredReq("req_a")
	w := waitingReq("req_w", map[string]any{"status": "withdrawn", "withdrawn_by": "cy@example.com", "withdrawn_at": "2026-12-04T03:50:00Z"})
	r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, x, a), requests: reqJSON(t, x, y, a, w),
		steps: steps(t, openTab, []any{"snap"}, []any{"click", "asked-everyone"}, []any{"snap"}, []any{"click", "reqscope-all"}, []any{"snap"},
			[]any{"click", "asked-mine"}, []any{"snap"}, []any{"click", "reqscope-active"}, []any{"snap"})})
	cases := []struct {
		label, asked, scope, ids string
		settled                  []string
	}{
		{"active mine", "asked-mine", "reqscope-active", "req_x", nil},
		{"active everyone", "asked-everyone", "reqscope-active", "req_x,req_y", nil},
		{"all everyone", "asked-everyone", "reqscope-all", "req_x,req_y,req_a,req_w", []string{"settled-req_a", "settled-req_w"}},
		{"all mine", "asked-mine", "reqscope-all", "req_x,req_a", []string{"settled-req_a"}},
		{"back to active mine", "asked-mine", "reqscope-active", "req_x", nil},
	}
	for i, c := range cases {
		s := r.Snaps[1+i]
		if s.Asked != c.asked || s.ReqScope != c.scope || requestIDs(s) != c.ids || !slices.Equal(nodeIDs(s, "settled-"), c.settled) {
			t.Errorf("%s: asked %q, scope %q, requests %q, settled %v; want %q, %q, %q, %v",
				c.label, s.Asked, s.ReqScope, requestIDs(s), nodeIDs(s, "settled-"), c.asked, c.scope, c.ids, c.settled)
		}
		if _, ok := nodeOf(s, "reqscope-active"); !ok {
			t.Errorf("%s: no active pill beside waiting on you and everyone", c.label)
		}
		if _, ok := nodeOf(s, "reqscope-all"); !ok {
			t.Errorf("%s: no all pill beside waiting on you and everyone", c.label)
		}
		if got, _ := nodeOf(s, "asked-mine"); got != "waiting on you (1)" {
			t.Errorf("%s: asked-mine = %q, want waiting on you (1), open requests only", c.label, got)
		}
		if s.ApprovalsCount == nil || *s.ApprovalsCount != "1" {
			t.Errorf("%s: tab count %v, want 1, open requests only", c.label, s.ApprovalsCount)
		}
		for _, id := range c.settled {
			for _, n := range s.Nodes {
				if n.ID == "request-"+strings.TrimPrefix(id, "settled-") && n.Color != "dim" {
					t.Errorf("%s: %s color = %q, want dim", c.label, id, n.Color)
				}
			}
		}
	}
	for _, i := range []int{3, 4} {
		line, _ := nodeOf(r.Snaps[i], "settled-req_a")
		if !regexp.MustCompile(`answered a · by ada@example\.com · \S`).MatchString(line) {
			t.Errorf("%s: settled-req_a = %q, want answered a, by whom and when", cases[i-1].label, line)
		}
	}
	if line, _ := nodeOf(r.Snaps[3], "settled-req_w"); !regexp.MustCompile(`withdrawn by cy@example\.com · \S`).MatchString(line) {
		t.Errorf("settled-req_w = %q, want withdrawn, by whom and when", line)
	}
	if callCount(r, "request list --json --open --mine") != 0 {
		t.Errorf("calls = %v, want waiting on you read with satelle request list --mine", r.Calls)
	}
	noLocalState(t, "active or all", r.Snaps[len(r.Snaps)-1])
}

func TestPanelApprovalsActiveOrAllPerSpace(t *testing.T) {
	x, a := waitingReq("req_x", nil), answeredReq("req_a")
	r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, x, a), requests: reqJSON(t, x, a),
		seed:  `{"tab:s1":"approvals","tab:s2":"approvals"}`,
		steps: steps(t, []any{"click", "reqscope-all"}, []any{"snap"}, []any{"enter", "s2"}, []any{"snap"}, []any{"enter", "s1"}, []any{"snap"})})
	for i, want := range []struct{ label, scope, ids string }{
		{"s1 set all", "reqscope-all", "req_x,req_a"},
		{"s2", "reqscope-active", "req_x"},
		{"back to s1", "reqscope-all", "req_x,req_a"},
	} {
		if s := r.Snaps[1+i]; s.ReqScope != want.scope || requestIDs(s) != want.ids {
			t.Errorf("%s: scope %q, requests %q; want %q, %q", want.label, s.ReqScope, requestIDs(s), want.scope, want.ids)
		}
	}
	last := r.Snaps[len(r.Snaps)-1]
	if last.Store["reqscope:s1"] != "all" || last.Store["reqscope:s2"] == "all" {
		t.Errorf("store = %v, want reqscope:s1=all and s2 left active", last.Store)
	}
	noLocalState(t, "active or all spaces", last)

	r = runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, x, a), requests: reqJSON(t, x, a), seed: `{"tab:s1":"approvals","reqscope:s1":"all"}`})
	if s := r.Snaps[0]; s.ReqScope != "reqscope-all" || requestIDs(s) != "req_x,req_a" {
		t.Errorf("reopen: scope %q, requests %q; want the stored all with the settled line", s.ReqScope, requestIDs(s))
	}
	r = runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, x, a), requests: reqJSON(t, x, a), seed: `{"tab:s1":"approvals","reqscope:s1":"bogus"}`})
	if s := r.Snaps[0]; s.ReqScope != "reqscope-active" || requestIDs(s) != "req_x" {
		t.Errorf("bogus stored scope: scope %q, requests %q; want active", s.ReqScope, requestIDs(s))
	}
}

func nodeIndex(s panelSnap, id string) int {
	return slices.IndexFunc(s.Nodes, func(n panelText) bool { return n.ID == id })
}

func approvalsFilterFixture(t *testing.T) (mine, everyone string) {
	t.Helper()
	x := waitingReq("req_x", nil)
	y := waitingReq("req_y", map[string]any{"class": "approval", "addressee": []string{"bob@example.com"},
		"body": `{"question":"Merge the pull request?","options":[{"id":"a","label":"Yes"}]}`})
	a := answeredReq("req_a")
	w := waitingReq("req_w", map[string]any{"status": "withdrawn", "withdrawn_by": "cy@example.com", "withdrawn_at": "2026-12-04T03:50:00Z"})
	return reqJSON(t, x, a), reqJSON(t, x, y, a, w)
}

func TestPanelApprovalsFilter(t *testing.T) {
	mine, everyone := approvalsFilterFixture(t)
	views := []struct{ label, asked, scope string }{
		{"mine active", "asked-mine", "reqscope-active"},
		{"everyone active", "asked-everyone", "reqscope-active"},
		{"everyone all", "asked-everyone", "reqscope-all"},
		{"mine all", "asked-mine", "reqscope-all"},
	}
	viewSteps := [][]any{{"snap"}, {"click", "asked-everyone"}, {"snap"}, {"click", "reqscope-all"}, {"snap"}, {"click", "asked-mine"}, {"snap"}}
	cases := []struct {
		field, filter string
		ids           [4]string
		mineN, allN   int
	}{
		{"request id", "req_y", [4]string{"", "req_y", "req_y", ""}, 0, 1},
		{"story id", "sto_req_x", [4]string{"req_x", "req_x", "req_x", "req_x"}, 1, 1},
		{"story title", "pick for req_a", [4]string{"", "", "req_a", "req_a"}, 0, 0},
		{"class", "approval", [4]string{"", "req_y", "req_y", ""}, 0, 1},
		{"question", "MERGE", [4]string{"", "req_y", "req_y", ""}, 0, 1},
	}
	for _, c := range cases {
		st := append([][]any{openTab, {"filter", c.filter}}, viewSteps...)
		r := runPanel(t, panelCase{scenario: "steps", reqMine: mine, requests: everyone, steps: steps(t, st...)})
		for i, v := range views {
			s := r.Snaps[1+i]
			label := c.field + " " + c.filter + " / " + v.label
			if s.Asked != v.asked || s.ReqScope != v.scope {
				t.Fatalf("%s: asked %q scope %q, want %q %q", label, s.Asked, s.ReqScope, v.asked, v.scope)
			}
			if s.ReqFilter != c.filter {
				t.Errorf("%s: filter box = %q, want %q", label, s.ReqFilter, c.filter)
			}
			if requestIDs(s) != c.ids[i] {
				t.Errorf("%s: requests %q, want %q", label, requestIDs(s), c.ids[i])
			}
			if got, _ := nodeOf(s, "approvals-badge"); got != strconv.Itoa(len(s.Requests)) {
				t.Errorf("%s: badge %q, want %d, the filtered shown count", label, got, len(s.Requests))
			}
			if got, want := func() string { g, _ := nodeOf(s, "asked-mine"); return g }(), "waiting on you ("+strconv.Itoa(c.mineN)+")"; got != want {
				t.Errorf("%s: asked-mine = %q, want %q", label, got, want)
			}
			if got, want := func() string { g, _ := nodeOf(s, "asked-everyone"); return g }(), "everyone ("+strconv.Itoa(c.allN)+")"; got != want {
				t.Errorf("%s: asked-everyone = %q, want %q", label, got, want)
			}
			if s.ApprovalsCount == nil || *s.ApprovalsCount != "1" {
				t.Errorf("%s: tab count %v, want 1, the unfiltered open requests waiting on you", label, s.ApprovalsCount)
			}
			if c.ids[i] == "" {
				if got := *s.Approvals; !strings.Contains(got, "No requests match") {
					t.Errorf("%s: empty list = %q, want No requests match", label, got)
				}
			}
		}
	}

	r := runPanel(t, panelCase{scenario: "steps", reqMine: mine, requests: everyone,
		steps: steps(t, openTab, []any{"click", "asked-everyone"}, []any{"snap"}, []any{"filter", "zzz"}, []any{"snap"},
			[]any{"click", "approvals-filter-clear"}, []any{"snap"})})
	empty, none, cleared := r.Snaps[1], r.Snaps[2], r.Snaps[3]
	if fi, ai := nodeIndex(empty, "approvals-filter"), nodeIndex(empty, "asked-mine"); fi < 0 || ai < 0 || fi > ai {
		t.Errorf("approvals-filter at %d, asked-mine at %d; want the filter box above the toggles", fi, ai)
	}
	if _, ok := nodeOf(empty, "approvals-filter-clear"); ok {
		t.Error("clear all shows with an empty filter")
	}
	if _, ok := nodeOf(none, "approvals-filter-clear"); !ok {
		t.Error("no clear all with filter text")
	}
	if requestIDs(none) != "" || !strings.Contains(*none.Approvals, "No requests match") {
		t.Errorf("zzz: requests %q, list %q; want none and No requests match", requestIDs(none), *none.Approvals)
	}
	if got, _ := nodeOf(none, "asked-everyone"); got != "everyone (0)" {
		t.Errorf("zzz: asked-everyone = %q, want everyone (0)", got)
	}
	if cleared.ReqFilter != "" || requestIDs(cleared) != "req_x,req_y" {
		t.Errorf("cleared: filter %q, requests %q; want empty and req_x,req_y", cleared.ReqFilter, requestIDs(cleared))
	}
	if got, _ := nodeOf(cleared, "asked-everyone"); got != "everyone (2)" {
		t.Errorf("cleared: asked-everyone = %q, want everyone (2)", got)
	}
	if cleared.Filter != "" {
		t.Errorf("stories filter = %q, want untouched", cleared.Filter)
	}
}

func TestPanelApprovalsFilterKept(t *testing.T) {
	mine, everyone := approvalsFilterFixture(t)
	z := waitingReq("req_z", nil)
	x, y := waitingReq("req_x", nil), waitingReq("req_y", map[string]any{"class": "approval", "addressee": []string{"bob@example.com"}})
	r := runPanel(t, panelCase{scenario: "steps", reqMine: mine, requests: everyone,
		steps: steps(t, openTab, []any{"filter", "req_x"}, []any{"snap", "typed"},
			[]any{"click", "asked-everyone"}, []any{"snap", "everyone"},
			[]any{"click", "reqscope-all"}, []any{"snap", "all"},
			[]any{"write", "FAKE_REQUESTS", reqJSON(t, x, y, z)}, []any{"press", "r"}, []any{"snap", "r"},
			[]any{"tick", 60000}, []any{"snap", "timer"},
			[]any{"click", "tab-stories"}, []any{"click", "tab-approvals"}, []any{"snap", "tabs"},
			[]any{"enter", "s2"}, []any{"snap", "s2"}, []any{"enter", "s1"}, []any{"snap", "back"})})
	for _, s := range r.Snaps[1:] {
		if s.View == "s2" {
			if s.ReqFilter != "" || requestIDs(s) == "req_x" {
				t.Errorf("s2: filter %q, requests %q; want an empty filter and its unfiltered rows", s.ReqFilter, requestIDs(s))
			}
			continue
		}
		if s.ReqFilter != "req_x" || requestIDs(s) != "req_x" {
			t.Errorf("%s: filter %q, requests %q; want req_x kept and only req_x listed", s.View, s.ReqFilter, requestIDs(s))
		}
	}
	if got := requestIDs(r.Snaps[4]); strings.Contains(got, "req_z") {
		t.Errorf("after refresh: requests %q, want req_z filtered out", got)
	}
	last := r.Snaps[len(r.Snaps)-1]
	if last.Store["reqfilter:s1"] != "req_x" || last.Store["filter:s1"] != "" {
		t.Errorf("store = %v, want reqfilter:s1=req_x and the stories filter untouched", last.Store)
	}
	noLocalState(t, "approvals filter", last)
}

func TestPanelApprovalsRowShowsNoGuess(t *testing.T) {
	n := waitingReq("req_n", map[string]any{"body": `{"question":"Go?","options":["a"]}`, "addressee": []string{}})
	p := waitingReq("req_p", map[string]any{"body": "plain words", "opened_at": "not a time"})
	q := waitingReq("req_s", map[string]any{"body": "", "status": "", "state": "", "class": ""})
	r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, n, p, q), steps: steps(t, openTab, []any{"snap"})})
	s := r.Snaps[len(r.Snaps)-1]
	for _, id := range []string{"recpill-req_n", "waits-req_n", "askedby-req_p", "origin-req_p", "recpill-req_p", "raised-req_p",
		"reqstatus-req_s", "reqstate-req_s", "classpill-req_s"} {
		if got, ok := nodeOf(s, id); ok {
			t.Errorf("%s = %q, want absent rather than a guess", id, got)
		}
	}
	for _, id := range []string{"req_n", "req_p"} {
		if got, _ := nodeOf(s, "classpill-"+id); got != "class:decision" {
			t.Errorf("classpill-%s = %q, want class:decision", id, got)
		}
	}
	if got, _ := nodeOf(s, "question-req_s"); got != "Pick for req_s" {
		t.Errorf("question-req_s = %q, want the story title when the request has no question", got)
	}
}

func TestPanelApprovalsKeys(t *testing.T) {
	a, b, c := waitingReq("req_a", nil), waitingReq("req_b", nil), waitingReq("req_c", nil)
	press := func(k string) []any { return []any{"press", k} }
	r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, a, b, c), requests: reqJSON(t, a, b, c),
		steps: steps(t, openTab, []any{"snap", "open"},
			press("j"), []any{"snap", "j"}, press("j"), []any{"snap", "j"}, press("j"), []any{"snap", "j clamps"},
			press("k"), []any{"snap", "k"}, press("up"), []any{"snap", "up"}, press("up"), []any{"snap", "up clamps"},
			press("down"), []any{"snap", "down"},
			press("space"), []any{"snap", "space"}, press("left"), []any{"snap", "left"}, press("right"), []any{"snap", "right"},
			press("r"), []any{"snap", "r"}, press("e"), []any{"snap", "e"}, press("e"), []any{"snap", "e again"})})
	type want struct{ selected, expanded, asked string }
	wants := []want{{"req_a", "", "asked-mine"}, {"req_b", "", "asked-mine"}, {"req_c", "", "asked-mine"}, {"req_c", "", "asked-mine"},
		{"req_b", "", "asked-mine"}, {"req_a", "", "asked-mine"}, {"req_a", "", "asked-mine"}, {"req_b", "", "asked-mine"},
		{"req_b", "req_b", "asked-mine"}, {"req_b", "", "asked-mine"}, {"req_b", "req_b", "asked-mine"},
		{"req_b", "req_b", "asked-mine"}, {"req_b", "req_b", "asked-everyone"}, {"req_b", "req_b", "asked-mine"}}
	snaps := r.Snaps[1:]
	if len(snaps) != len(wants) {
		t.Fatalf("%d snaps, want %d", len(snaps), len(wants))
	}
	str := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}
	for i, w := range wants {
		s := snaps[i]
		if str(s.Selected) != w.selected || str(s.Expanded) != w.expanded || s.Asked != w.asked {
			t.Errorf("%s: selected %q, expanded %q, asked %q; want %q, %q, %q", s.View, str(s.Selected), str(s.Expanded), s.Asked, w.selected, w.expanded, w.asked)
		}
	}
	if callAfter(r, slices.Index(r.Calls, "request list --json")+1, mineCall) < 0 {
		t.Errorf("calls = %v, want r to refresh the list", r.Calls)
	}
	if snaps[len(snaps)-2].Store["asked:s1"] != "everyone" || snaps[len(snaps)-1].Store["asked:s1"] != "mine" {
		t.Errorf("e did not store the toggle: %v then %v", snaps[len(snaps)-2].Store, snaps[len(snaps)-1].Store)
	}
}

func TestPanelApprovalsOneRowOpen(t *testing.T) {
	x, y := waitingReq("req_x", nil), waitingReq("req_y", nil)
	r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, x, y),
		steps: steps(t, openTab, expand("req_x"), expand("req_y"), []any{"snap", "click"},
			expand("req_y"), []any{"press", "k"}, []any{"press", "space"}, []any{"press", "j"}, []any{"press", "space"}, []any{"snap", "keys"})})
	for _, s := range r.Snaps[1:] {
		if got := nodeIDs(s, "reqcard-"); !slices.Equal(got, []string{"reqcard-req_y"}) {
			t.Errorf("%s: cards %v, want req_y open alone", s.View, got)
		}
	}
}

func TestPanelApprovalsKeysLine(t *testing.T) {
	r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, waitingReq("req_x", nil)),
		steps: steps(t, []any{"snap"}, openTab, []any{"snap"}, []any{"click", "asked-everyone"}, []any{"snap"})})
	for _, s := range r.Snaps[2:] {
		got, ok := nodeOf(s, "approvals-keys")
		for _, want := range []string{"j/k", "↑/↓", "space", "→/←", "r refresh", "e "} {
			if !ok || !strings.Contains(got, want) {
				t.Errorf("%s: keys line = %q (%v), want %q", s.Asked, got, ok, want)
			}
		}
	}
	if r.Snaps[1].Approvals != nil {
		t.Error("the Stories tab shows the approvals keys line")
	}
}

func TestPanelApprovalsTypingSurvivesRefresh(t *testing.T) {
	x, y := waitingReq("req_x", nil), waitingReq("req_y", nil)
	r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, x, y), requests: reqJSON(t, x, y),
		steps: steps(t, openTab, expand("req_x"), []any{"type", "req_x", "hello"}, []any{"focus", "req_x"},
			[]any{"tick", 60000}, []any{"tick", 60000}, []any{"press", "j"}, []any{"press", "e"}, []any{"snap"})})
	s := r.Snaps[len(r.Snaps)-1]
	if s.NoteBoxes["req_x"] != "hello" || !s.Typing {
		t.Errorf("box %q, typing %v; want the text and the focus kept", s.NoteBoxes["req_x"], s.Typing)
	}
	if s.Expanded == nil || *s.Expanded != "req_x" || s.Selected == nil || *s.Selected != "req_x" || s.Asked != "asked-mine" {
		t.Errorf("expanded %v, selected %v, asked %q; want req_x kept and j and e ignored while typing", s.Expanded, s.Selected, s.Asked)
	}
	if _, ok := nodeOf(s, "note-req_x"); !ok {
		t.Error("the note box left the card")
	}
	if callCount(r, mineCall) < 3 {
		t.Errorf("calls = %v, want the two ticks to refresh", r.Calls)
	}
}

func TestPanelApprovalsRefreshes(t *testing.T) {
	x := waitingReq("req_x", nil)
	r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, x),
		steps: steps(t, openTab, []any{"snap", "tab"}, []any{"press", "r"}, []any{"snap", "r"}, []any{"tick", 60000}, []any{"snap", "tick"})})
	if !slices.Contains(r.Intervals, 60000) {
		t.Errorf("intervals = %v, want a 60s requests refresh", r.Intervals)
	}
	if callCount(r, mineCall) < 3 {
		t.Errorf("calls = %v, want %s on init or the tab, on r and on the 60s tick", r.Calls, mineCall)
	}

	r = runPanel(t, panelCase{scenario: "steps", stories: spaceStories, steps: steps(t, []any{"press", "r"})})
	if callCount(r, "story list --json --open") < 2 {
		t.Errorf("stories tab: calls = %v, want r to refresh the story list", r.Calls)
	}
}

func TestPanelApprovalsMineRefusal(t *testing.T) {
	const refusal = "--mine needs a satelle login: run satelle login"
	r := runPanel(t, panelCase{scenario: "steps", mineRefuse: true, steps: steps(t, openTab, []any{"snap"})})
	s := r.Snaps[len(r.Snaps)-1]
	if s.Approvals == nil || !strings.Contains(*s.Approvals, refusal) || strings.Contains(*s.Approvals, "satelle: ") {
		t.Errorf("approvals = %v, want satelle's refusal %q without the prefix", s.Approvals, refusal)
	}
	if s.ApprovalsCount != nil || len(s.Requests) != 0 {
		t.Errorf("refused: count %v, requests %v; want no count chip and no rows", s.ApprovalsCount, s.Requests)
	}
	if got, _ := nodeOf(s, "asked-mine"); got != "waiting on you" {
		t.Errorf("asked-mine = %q, want no count while it is unknown", got)
	}
}

func TestPanelApprovalsAnswerRunsSatelle(t *testing.T) {
	x := waitingReq("req_x", map[string]any{"body_version": 2})
	r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, x), steps: steps(t, openTab, expand("req_x"), []any{"click", "select-req_x-b"}, []any{"snap"})})
	at := slices.Index(r.Calls, "request answer req_x --option b --version 2")
	if at < 0 || at+1 >= len(r.Calls) || r.Calls[at+1] != "as-person argc=7 SATELLE_SESSION=unset" {
		t.Fatalf("calls = %v, want request answer req_x --option b --version 2 run with SATELLE_SESSION unset", r.Calls)
	}
	if callAfter(r, at+1, mineCall) < 0 {
		t.Errorf("calls = %v, want the list refreshed after the answer", r.Calls)
	}
	s := r.Snaps[len(r.Snaps)-1]
	if got, _ := nodeOf(s, "approvals-banner"); !clockPrefix.MatchString(got) || !strings.Contains(got, "answered req_x: b") {
		t.Errorf("banner = %q, want the time and satelle's answer", got)
	}
}

func TestPanelApprovalsAnswerOmitsVersionWithoutBodyVersion(t *testing.T) {
	x := waitingReq("req_x", nil)
	r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, x), steps: steps(t, openTab, expand("req_x"), []any{"click", "select-req_x-b"}, []any{"snap"})})
	at := slices.Index(r.Calls, "request answer req_x --option b")
	if at < 0 || at+1 >= len(r.Calls) || r.Calls[at+1] != "as-person argc=5 SATELLE_SESSION=unset" {
		t.Fatalf("calls = %v, want request answer req_x --option b with no --version for a row without body_version", r.Calls)
	}
}

func TestPanelApprovalsAnswerRefusal(t *testing.T) {
	const reason = "req_x is addressed to bob@example.com, not you"
	x := waitingReq("req_x", nil)
	r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, x), env: []string{"FAKE_ANSWER_REFUSE=" + reason},
		steps: steps(t, openTab, expand("req_x"), []any{"click", "select-req_x-a"}, []any{"snap"})})
	s := r.Snaps[len(r.Snaps)-1]
	if got, ok := nodeOf(s, "refusal-req_x"); !ok || got != reason {
		t.Errorf("refusal = %q (%v), want %q without the satelle: prefix", got, ok, reason)
	}
	if _, ok := nodeOf(s, "approvals-banner"); ok {
		t.Error("a refused answer set a banner")
	}
	if len(nodeIDs(s, "select-req_x-")) != 3 || requestIDs(s) != "req_x" {
		t.Errorf("requests %q, selects %v; want the request still open with its selects", requestIDs(s), nodeIDs(s, "select-req_x-"))
	}
	if _, ok := nodeOf(s, "reworded-refusal-req_x"); ok {
		t.Error("a refusal that is not about the version says the request was reworded")
	}
}

var rewordedBody = strings.Replace(decisionBody, "Which store?", "Which store now?", 1)

func TestPanelApprovalsMarksReworded(t *testing.T) {
	x, y := waitingReq("req_x", map[string]any{"body_version": 0}), waitingReq("req_y", map[string]any{"body_version": 0})
	x1 := waitingReq("req_x", map[string]any{"body_version": 1, "body": rewordedBody})
	r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, x, y),
		steps: steps(t, openTab, expand("req_x"), []any{"snap", "before"}, []any{"write", "FAKE_REQ_MINE", reqJSON(t, x1, y)},
			[]any{"tick", 60000}, []any{"snap", "after"}, []any{"click", "select-req_x-a"})})
	before, after := r.Snaps[1], r.Snaps[2]
	for _, id := range []string{"rewordpill-req_x", "reworded-req_x"} {
		if _, ok := nodeOf(before, id); ok {
			t.Errorf("%s shows before the request was reworded", id)
		}
	}
	if got, _ := nodeOf(after, "rewordpill-req_x"); got != "reworded" {
		t.Errorf("row pill = %q, want reworded", got)
	}
	if got, _ := nodeOf(after, "reworded-req_x"); !strings.Contains(got, "version 0 → 1") || !strings.Contains(got, "read it again before choosing") {
		t.Errorf("card mark = %q, want the old and new version and a call to read it again before choosing", got)
	}
	if got, _ := nodeOf(after, "cardq-req_x"); got != "Which store now?" {
		t.Errorf("card question = %q, want the new wording", got)
	}
	if _, ok := nodeOf(after, "rewordpill-req_y"); ok {
		t.Error("an unchanged request is marked reworded")
	}
	if !slices.Contains(r.Calls, "request answer req_x --option a --version 1") {
		t.Errorf("calls = %v, want the choice sent against version 1", r.Calls)
	}
	t.Run("no body_version", func(t *testing.T) {
		n := waitingReq("req_n", nil)
		r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, n),
			steps: steps(t, openTab, expand("req_n"), []any{"tick", 60000}, []any{"tick", 60000}, []any{"snap"})})
		s := r.Snaps[len(r.Snaps)-1]
		if ids := append(nodeIDs(s, "rewordpill-"), nodeIDs(s, "reworded-")...); len(ids) != 0 {
			t.Errorf("a row without body_version shows %v", ids)
		}
	})
}

func TestPanelApprovalsStaleVersionRefusal(t *testing.T) {
	const reason = "request req_x was amended at 2026-12-05T10:00:00Z to body version 1; you answered version 0: read it again and answer the current version"
	x := waitingReq("req_x", map[string]any{"body_version": 0})
	x1 := waitingReq("req_x", map[string]any{"body_version": 1, "body": rewordedBody})
	r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, x), env: []string{"FAKE_ANSWER_REFUSE=" + reason},
		steps: steps(t, openTab, expand("req_x"), []any{"write", "FAKE_REQ_MINE", reqJSON(t, x1)},
			[]any{"click", "select-req_x-a"}, []any{"snap"}, []any{"click", "select-req_x-b"})})
	s := r.Snaps[len(r.Snaps)-1]
	if !slices.Contains(r.Calls, "request answer req_x --option a --version 0") {
		t.Errorf("calls = %v, want the first answer sent against version 0", r.Calls)
	}
	if got, _ := nodeOf(s, "reworded-refusal-req_x"); !strings.Contains(got, "reworded to version 1 after you read version 0") || !strings.Contains(got, "choose again") {
		t.Errorf("reworded refusal = %q, want it to say the request was reworded and to choose again", got)
	}
	if got, _ := nodeOf(s, "refusal-req_x"); got != reason {
		t.Errorf("refusal = %q, want satelle's text %q", got, reason)
	}
	if got, _ := nodeOf(s, "cardq-req_x"); got != "Which store now?" {
		t.Errorf("card question = %q, want the new wording", got)
	}
	selects := nodeIDs(s, "select-req_x-")
	if len(selects) != 3 {
		t.Errorf("selects = %v, want the three options still offered", selects)
	}
	for _, id := range selects {
		if got, _ := nodeOf(s, id); got == "…" {
			t.Errorf("%s reads %q, want it enabled", id, got)
		}
	}
	if _, ok := nodeOf(s, "reworded-req_x"); !ok {
		t.Error("the card does not mark the request reworded after the refresh saw version 1")
	}
	if !slices.Contains(r.Calls, "request answer req_x --option b --version 1") {
		t.Errorf("calls = %v, want a new choice sent against version 1", r.Calls)
	}
}

func TestPanelApprovalsActBanner(t *testing.T) {
	const url, act = "https://example.test/pr/3", "approved #3392 as ada; re-queued its build policies"
	x := waitingReq("req_x", map[string]any{"link": url, "shown": map[string]any{"build": "#3392"}})
	for _, opener := range []bool{true, false} {
		t.Run(fmt.Sprintf("open_url=%v", opener), func(t *testing.T) {
			env := []string{"FAKE_ACT_LINE=" + act}
			if opener {
				env = append(env, "PANEL_OPEN_URL=1")
			}
			r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, x), env: env,
				steps: steps(t, openTab, expand("req_x"), []any{"snap"}, []any{"click", "link-req_x"}, []any{"click", "select-req_x-a"}, []any{"snap"})})
			s, after := r.Snaps[1], r.Snaps[2]
			if got, _ := nodeOf(s, "link-req_x"); got != "Open in browser" {
				t.Errorf("link = %q, want Open in browser", got)
			}
			if got, _ := nodeOf(s, "shown-req_x"); got != "build: #3392" {
				t.Errorf("shown = %q, want build: #3392", got)
			}
			if opener && !slices.Equal(after.Opened, []string{url}) {
				t.Errorf("opened = %v, want %s", after.Opened, url)
			}
			if !opener && (len(after.Opened) != 0 || !slices.Contains(after.Clipboard, url)) {
				t.Errorf("opened %v, clipboard %v; want the link copied when herdr opens no URL", after.Opened, after.Clipboard)
			}
			if got, _ := nodeOf(after, "approvals-banner"); !clockPrefix.MatchString(got) || !strings.Contains(got, act) {
				t.Errorf("banner = %q, want the time and the act result line %q", got, act)
			}
		})
	}
	t.Run("act refused", func(t *testing.T) {
		const reason = "act: build policy requeue failed"
		r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, x), env: []string{"FAKE_ANSWER_REFUSE=" + reason},
			steps: steps(t, openTab, expand("req_x"), []any{"click", "select-req_x-a"}, []any{"snap"})})
		s := r.Snaps[len(r.Snaps)-1]
		if _, ok := nodeOf(s, "approvals-banner"); ok {
			t.Error("a refused act set a banner")
		}
		if got, _ := nodeOf(s, "refusal-req_x"); got != reason || len(nodeIDs(s, "select-req_x-")) != 3 {
			t.Errorf("refusal %q, selects %v; want the refusal on the card and the request still open", got, nodeIDs(s, "select-req_x-"))
		}
	})
}

func TestPanelApprovalsLinkOpensOnlyHTTP(t *testing.T) {
	links := map[string]string{"req_f": "file:///etc/passwd", "req_j": "javascript:alert(1)", "req_s": "smb://host/share"}
	var rows []map[string]any
	all := [][]any{openTab}
	ids := slices.Sorted(maps.Keys(links))
	for _, id := range ids {
		rows = append(rows, waitingReq(id, map[string]any{"link": links[id]}))
		all = append(all, expand(id), []any{"snap", id}, []any{"click", "link-text-" + id})
	}
	r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, rows...), env: []string{"PANEL_OPEN_URL=1"},
		steps: steps(t, append(all, []any{"snap"})...)})
	after := r.Snaps[len(r.Snaps)-1]
	for i, id := range ids {
		s, link := r.Snaps[1+i], links[id]
		if _, ok := nodeOf(s, "link-"+id); ok {
			t.Errorf("%s: %s is offered as Open in browser", id, link)
		}
		if got, _ := nodeOf(s, "link-text-"+id); got != link {
			t.Errorf("%s: link text = %q, want %q", id, got, link)
		}
		if c, _ := nodeOf(s, "reqcard-"+id); strings.Contains(c, "Open in browser") {
			t.Errorf("%s: card = %q, offers Open in browser", id, c)
		}
		if !slices.Contains(after.Clipboard, link) {
			t.Errorf("%s: clipboard %v, want %q copied", id, after.Clipboard, link)
		}
	}
	if len(after.Opened) != 0 {
		t.Errorf("opened = %v, want no link that is not http or https opened", after.Opened)
	}
}

func TestPanelApprovalsCardWithoutOptionsOffersAck(t *testing.T) {
	const bodyURL, classURL, smb = "https://example.test/pr/7", "https://example.test/class", "smb://host/share"
	body := func(link string) string {
		v := map[string]any{"question": "Approve PR 7?", "summary": "Voted outside satelle.", "details": "Pipeline green."}
		if link != "" {
			v["link"] = link
		}
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	h := waitingReq("req_h", map[string]any{"body": body(bodyURL), "link": classURL})
	tx := waitingReq("req_t", map[string]any{"body": body(smb)})
	n := waitingReq("req_n", map[string]any{"body": body("")})
	r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, h, tx, n), env: []string{"PANEL_OPEN_URL=1"},
		steps: steps(t, openTab,
			expand("req_h"), []any{"snap"}, []any{"click", "sec-req_h:details"}, []any{"snap"}, []any{"click", "bodylink-req_h"},
			expand("req_t"), []any{"snap"}, []any{"click", "bodylink-text-req_t"},
			expand("req_n"), []any{"snap"}, []any{"snap"})})
	folded, unfolded, ts, ns, after := r.Snaps[1], r.Snaps[2], r.Snaps[3], r.Snaps[4], r.Snaps[5]
	if got, _ := nodeOf(folded, "question-req_h"); got != "Approve PR 7?" {
		t.Errorf("question = %q, want Approve PR 7?", got)
	}
	if got, _ := nodeOf(folded, "reason-req_h"); got != "Voted outside satelle." {
		t.Errorf("summary = %q, want Voted outside satelle.", got)
	}
	if c, _ := nodeOf(folded, "reqcard-req_h"); strings.Contains(c, "Pipeline green.") {
		t.Errorf("card = %q, shows the details before they are opened", c)
	}
	if c, _ := nodeOf(unfolded, "reqcard-req_h"); !strings.Contains(c, "Pipeline green.") {
		t.Errorf("card = %q, want the details once opened", c)
	}
	if got, _ := nodeOf(folded, "bodylink-req_h"); got != "Open in browser" {
		t.Errorf("body link = %q, want Open in browser", got)
	}
	if got, _ := nodeOf(folded, "link-req_h"); got != "Open in browser" {
		t.Errorf("row link = %q, want the class's link still shown as its own Open in browser", got)
	}
	for id, s := range map[string]panelSnap{"req_h": folded, "req_t": ts, "req_n": ns} {
		if sel, want := strings.Join(nodeIDs(s, "select-"+id+"-"), ","), "select-"+id+"-ack,select-"+id+"-reject"; sel != want {
			t.Errorf("%s: selects %q, want %q on a request without options", id, sel, want)
		}
		if got, _ := nodeOf(s, "optname-"+id+"-ack"); got != "Ack" {
			t.Errorf("%s: ack block header = %q, want Ack", id, got)
		}
		if got, _ := nodeOf(s, "select-"+id+"-ack"); got != "Ack" {
			t.Errorf("%s: ack button = %q, want Ack", id, got)
		}
		if _, ok := nodeOf(s, "optdiv-"+id+"-reject"); !ok {
			t.Errorf("%s: no divider before reject all", id)
		}
		c, ok := nodeOf(s, "reqcard-"+id)
		if !ok || !strings.Contains(c, "Reject all") {
			t.Errorf("%s: card = %q (shown %v), want it shown with Reject all", id, c, ok)
		}
	}
	if got, _ := nodeOf(ts, "bodylink-text-req_t"); got != smb {
		t.Errorf("body link text = %q, want %q", got, smb)
	}
	if _, ok := nodeOf(ts, "bodylink-req_t"); ok {
		t.Errorf("%s is offered as Open in browser", smb)
	}
	if !slices.Contains(after.Clipboard, smb) {
		t.Errorf("clipboard %v, want %q copied", after.Clipboard, smb)
	}
	if ids := nodeIDs(ns, "bodylink"); len(ids) != 0 {
		t.Errorf("a body without a link shows %v", ids)
	}
	if _, ok := nodeOf(ns, "note-req_n"); !ok {
		t.Error("the card without options has no note box")
	}
	if !slices.Equal(after.Opened, []string{bodyURL}) {
		t.Errorf("opened = %v, want only %s", after.Opened, bodyURL)
	}
}

func noOptionsBody(t *testing.T, extra map[string]any) string {
	t.Helper()
	v := map[string]any{"question": "Run the break-glass script?", "summary": "Performed outside satelle."}
	maps.Copy(v, extra)
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestPanelApprovalsAckSettles(t *testing.T) {
	n := waitingReq("req_n", map[string]any{"body": noOptionsBody(t, nil)})
	done := waitingReq("req_n", map[string]any{"body": noOptionsBody(t, nil), "status": "answered", "answer_option": "ack",
		"answered_by": "ada@example.com", "answered_at": time.Now().UTC().Format(time.RFC3339)})
	r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, n), reqMineAnswered: reqJSON(t, done),
		env:   []string{"FAKE_ACT_LINE=answered req_n: ack"},
		steps: steps(t, openTab, expand("req_n"), []any{"click", "select-req_n-ack"}, []any{"snap"}, []any{"click", "reqscope-all"}, []any{"snap"})})
	at := slices.Index(r.Calls, "request answer req_n --option ack")
	if at < 0 || at+1 >= len(r.Calls) || r.Calls[at+1] != "as-person argc=5 SATELLE_SESSION=unset" {
		t.Fatalf("calls = %v, want request answer req_n --option ack run with SATELLE_SESSION unset", r.Calls)
	}
	if callAfter(r, at+1, mineCall) < 0 {
		t.Errorf("calls = %v, want the list re-read after the ack", r.Calls)
	}
	active, all := r.Snaps[len(r.Snaps)-2], r.Snaps[len(r.Snaps)-1]
	if got := requestIDs(active); got != "" {
		t.Errorf("active after ack: requests %q, want the request gone from the open list", got)
	}
	if got, _ := nodeOf(active, "approvals-banner"); !strings.Contains(got, "answered req_n: ack") {
		t.Errorf("banner = %q, want satelle's answer line", got)
	}
	if got, ok := nodeOf(all, "settled-req_n"); !ok || !strings.HasPrefix(got, "req_n") || !strings.Contains(got, "answered ack") {
		t.Errorf("all after ack: settled line = %q (shown %v), want it to read answered ack", got, ok)
	}
	if c, _ := nodeColor(all, "request-req_n"); c != "dim" {
		t.Errorf("all after ack: settled line colour = %q, want dim", c)
	}
}

func TestPanelApprovalsCardCopiesCommand(t *testing.T) {
	const command = "  ./scripts/break-glass.sh --env stg 'a b'"
	c := waitingReq("req_c", map[string]any{"body": noOptionsBody(t, map[string]any{"command": command})})
	o := waitingReq("req_o", map[string]any{"body": noOptionsBody(t, nil)})
	five := waitingReq("req_5", map[string]any{"body": noOptionsBody(t, map[string]any{"command": 5})})
	r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, c, o, five),
		steps: steps(t, openTab, expand("req_c"), []any{"snap"}, []any{"click", "copycmd-req_c"}, []any{"snap"},
			expand("req_o"), []any{"snap"}, expand("req_5"), []any{"snap"})})
	before, after, os, fs := r.Snaps[1], r.Snaps[2], r.Snaps[3], r.Snaps[4]
	col, ok := before.CardCols["cardcol-req_c"]
	if !ok {
		t.Fatalf("no card column for req_c in %v", slices.Collect(maps.Keys(before.CardCols)))
	}
	kids := namedKids(col)
	if !slices.Contains(kids, "command-req_c") || !slices.Contains(kids, "options-req_c") {
		t.Errorf("card rows = %v, want command-req_c as its own row beside options-req_c", kids)
	}
	if got, _ := nodeOf(before, "cmdtext-req_c"); got != command {
		t.Errorf("command text = %q, want %q exactly", got, command)
	}
	if got, _ := nodeOf(before, "copycmd-req_c"); got != "Copy command" {
		t.Errorf("copy control = %q, want Copy command", got)
	}
	if !slices.Equal(after.Clipboard, []string{command}) {
		t.Errorf("clipboard = %q, want exactly %q", after.Clipboard, command)
	}
	if got, _ := nodeOf(after, "copycmd-req_c"); got != "copied" {
		t.Errorf("copy control after click = %q, want copied", got)
	}
	for id, s := range map[string]panelSnap{"req_o": os, "req_5": fs} {
		if ids := nodeIDs(s, "command-"+id); len(ids) != 0 {
			t.Errorf("%s: shows a command row %v for a body without a string command", id, ids)
		}
	}
}

func TestPanelApprovalsAckRefusal(t *testing.T) {
	const reason = "request req_n class approval takes its answer by the terminal proof, not --option"
	n := waitingReq("req_n", map[string]any{"body": noOptionsBody(t, nil)})
	r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, n), env: []string{"FAKE_ANSWER_REFUSE=" + reason},
		steps: steps(t, openTab, expand("req_n"), []any{"click", "select-req_n-ack"}, []any{"snap"})})
	s := r.Snaps[len(r.Snaps)-1]
	if got, ok := nodeOf(s, "refusal-req_n"); !ok || got != reason {
		t.Errorf("refusal = %q (%v), want %q without the satelle: prefix", got, ok, reason)
	}
	if got, _ := nodeOf(s, "refusedopt-req_n"); got != "answer ack refused:" {
		t.Errorf("refused option = %q, want answer ack refused:", got)
	}
	if _, ok := nodeOf(s, "approvals-banner"); ok {
		t.Error("a refused ack set a banner")
	}
	if sel := strings.Join(nodeIDs(s, "select-req_n-"), ","); sel != "select-req_n-ack,select-req_n-reject" || requestIDs(s) != "req_n" {
		t.Errorf("requests %q, selects %q; want the request still open with ack and reject all", requestIDs(s), sel)
	}
}

func TestPanelApprovalsMarksStale(t *testing.T) {
	ago := func(d time.Duration) string { return time.Now().Add(-d).UTC().Format(time.RFC3339) }
	answered := func(id, item, state, at string) map[string]any {
		return waitingReq(id, map[string]any{"item": item, "status": "answered", "state": state, "answered_at": at,
			"answered_by": "ada@example.com", "answer_option": "a"})
	}
	rows := reqJSON(t, answered("req_1", "sto_req_1", "in_progress", ago(2*time.Hour)), answered("req_2", "sto_req_1", "in_progress", ago(5*time.Minute)),
		answered("req_3", "sto_req_3", "in_review", ago(2*time.Hour)))
	r := runPanel(t, panelCase{scenario: "steps", requests: rows, seed: `{"asked:s1":"everyone","reqscope:s1":"all"}`, storyJSON: `{"id":"sto_req_1","status":"in_progress"}`,
		steps: steps(t, openTab, []any{"snap"})})
	s := r.Snaps[len(r.Snaps)-1]
	line, _ := nodeOf(s, "settled-req_1")
	for _, want := range []string{"answered, waiting on its worker", "home", "8c3d", "answered a", "ada@example.com"} {
		if !strings.Contains(line, want) {
			t.Errorf("settled line = %q, want %q", line, want)
		}
	}
	if _, ok := nodeOf(s, "stale-req_1"); !ok {
		t.Error("req_1, answered 2h ago with its item unmoved, is not marked stale")
	}
	if len(nodeIDs(s, "select-")) != 0 {
		t.Errorf("selects = %v, want none on answered requests", nodeIDs(s, "select-"))
	}
	for _, id := range []string{"req_2", "req_3"} {
		if _, ok := nodeOf(s, "stale-"+id); ok {
			t.Errorf("%s is marked stale", id)
		}
	}
	refreshes := callCount(r, everyoneCall)
	if callCount(r, "story get sto_req_1 --json") != refreshes || callCount(r, "story get sto_req_3 --json") != refreshes {
		t.Errorf("calls = %v, want each old answer's item read once per refresh", r.Calls)
	}
}

func TestPanelApprovalsActionedIsSettledAndNeverStale(t *testing.T) {
	ago := time.Now().Add(-2 * time.Hour).UTC().Format(time.RFC3339)
	actioned := waitingReq("req_1", map[string]any{"item": "sto_req_1", "status": "actioned", "state": "in_progress", "answered_at": ago,
		"answered_by": "ada@example.com", "answer_option": "a", "actioned_at": ago, "actioned_by": "cy@example.com"})
	open := waitingReq("req_x", nil)
	rows := reqJSON(t, actioned, open)
	r := runPanel(t, panelCase{scenario: "steps", requests: rows, seed: `{"asked:s1":"everyone","reqscope:s1":"all"}`, storyJSON: `{"id":"sto_req_1","status":"in_progress"}`,
		steps: steps(t, openTab, []any{"snap"}, []any{"click", "reqscope-active"}, []any{"snap"})})
	all, active := r.Snaps[len(r.Snaps)-2], r.Snaps[len(r.Snaps)-1]
	line, ok := nodeOf(all, "settled-req_1")
	if !ok {
		t.Fatalf("no settled line for the actioned request; requests %q", requestIDs(all))
	}
	for _, want := range []string{"answered a", "ada@example.com", "actioned by cy@example.com"} {
		if !strings.Contains(line, want) {
			t.Errorf("settled line = %q, want %q", line, want)
		}
	}
	if strings.Contains(line, "waiting on its worker") || strings.Count(line, " · ") < 6 {
		t.Errorf("settled line = %q, want actioned by whom and when, not waiting on its worker", line)
	}
	if _, ok := nodeOf(all, "stale-req_1"); ok {
		t.Error("an actioned request answered 2h ago with its item unmoved is marked stale")
	}
	if len(nodeIDs(all, "select-req_1")) != 0 {
		t.Errorf("selects = %v, want none on an actioned request", nodeIDs(all, "select-req_1"))
	}
	if requestIDs(active) != "req_x" || len(nodeIDs(active, "settled-")) != 0 {
		t.Errorf("under active: requests %q, settled %v; want only the open request", requestIDs(active), nodeIDs(active, "settled-"))
	}
	if got, _ := nodeOf(active, "approvals-badge"); got != "1" {
		t.Errorf("badge under active = %q, want 1, the actioned request not counted open", got)
	}
}

func TestPanelApprovalsCardShowsIdAndNotes(t *testing.T) {
	x := waitingReq("req_x", map[string]any{"notes": 2, "last_note_by": "ada@example.com", "last_note_at": "2026-12-04T04:00:00Z"})
	y := waitingReq("req_y", nil)
	got := `{"id":"req_x","notes":[{"body":"first thought","origin":{"identity":"ada@example.com"},"at":"2026-12-04T03:40:00Z"},` +
		`{"body":"second thought","by":"bob@example.com","at":"2026-12-04T04:00:00Z"}]}`
	r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, x, y), reqGet: got,
		steps: steps(t, openTab, expand("req_x"), []any{"snap"}, []any{"click", "reqid-req_x"}, []any{"snap"}, []any{"fire"},
			[]any{"click", "sec-req_x:notes"}, []any{"snap"}, expand("req_y"), []any{"snap"},
			[]any{"click", "reqitem-req_x"}, []any{"snap"})})
	s, copied, opened, other, story := r.Snaps[1], r.Snaps[2], r.Snaps[3], r.Snaps[4], r.Snaps[5]
	if chip, _ := nodeOf(story, "reqitem-req_x"); chip != "story:copied" || !slices.Contains(story.Clipboard, "sto_req_x") {
		t.Errorf("after clicking the story chip: chip %q, clipboard %v; want sto_req_x copied", chip, story.Clipboard)
	}
	if id, _ := nodeOf(s, "reqid-req_x"); id != "req_x" {
		t.Errorf("request id = %q, want req_x", id)
	}
	if id, _ := nodeOf(copied, "reqid-req_x"); id != "copied" || !slices.Contains(copied.Clipboard, "req_x") {
		t.Errorf("after click: id %q, clipboard %v; want req_x copied", id, copied.Clipboard)
	}
	if copied.Expanded == nil || *copied.Expanded != "req_x" {
		t.Errorf("copying the id toggled the row: expanded %v", copied.Expanded)
	}
	if n, _ := nodeOf(s, "notes-count-req_x"); !strings.Contains(n, "2 notes") || !strings.Contains(n, "ada@example.com") {
		t.Errorf("notes line = %q, want 2 notes and the last author", n)
	}
	if _, ok := nodeOf(other, "notes-count-req_y"); ok {
		t.Error("a request without notes fields shows a notes line")
	}
	if c, _ := nodeOf(s, "reqcard-req_x"); strings.Contains(c, "first thought") {
		t.Errorf("card = %q, want the notes folded until opened", c)
	}
	if callCount(r, "request get req_x --json") == 0 {
		t.Errorf("calls = %v, want request get req_x --json on opening the notes", r.Calls)
	}
	c, _ := nodeOf(opened, "reqcard-req_x")
	for _, want := range []string{"first thought", "second thought", "bob@example.com"} {
		if !strings.Contains(c, want) {
			t.Errorf("opened card = %q, want %q", c, want)
		}
	}
}

func TestPanelApprovalsNoteRunsSatelle(t *testing.T) {
	x := waitingReq("req_x", nil)
	r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, x), env: []string{"FAKE_NOTE_LINE=req_x noted"},
		steps: steps(t, openTab, expand("req_x"), []any{"type", "req_x", "hello there"}, []any{"click", "note-send-req_x"}, []any{"snap"})})
	at := slices.Index(r.Calls, "request note req_x --body hello there --person")
	if at < 0 || r.Calls[at+1] != "as-person argc=6 SATELLE_SESSION=unset" {
		t.Fatalf("calls = %v, want request note req_x --body with the text as one argument, --person and SATELLE_SESSION unset", r.Calls)
	}
	if callAfter(r, at+1, mineCall) < 0 {
		t.Errorf("calls = %v, want the list refreshed after the note", r.Calls)
	}
	for _, c := range r.Calls {
		if strings.HasPrefix(c, "request answer") || strings.HasPrefix(c, "request withdraw") {
			t.Errorf("a note ran %q", c)
		}
	}
	s := r.Snaps[len(r.Snaps)-1]
	if s.NoteBoxes["req_x"] != "" {
		t.Errorf("note box = %q, want it cleared after the note", s.NoteBoxes["req_x"])
	}
	if got, _ := nodeOf(s, "approvals-banner"); !clockPrefix.MatchString(got) || !strings.HasSuffix(got, " req_x noted") {
		t.Errorf("banner = %q, want the time and satelle's outcome line", got)
	}
	if b := strings.Index(*s.Approvals, "req_x noted"); b < 0 || b > strings.Index(*s.Approvals, "Which store?") {
		t.Errorf("approvals = %q, want the banner above the list", *s.Approvals)
	}

	r = runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, x), steps: steps(t, openTab, expand("req_x"), []any{"type", "req_x", "hi"}, []any{"click", "note-send-req_x"}, []any{"snap"})})
	if got, _ := nodeOf(r.Snaps[len(r.Snaps)-1], "approvals-banner"); !strings.HasSuffix(got, " noted req_x") {
		t.Errorf("banner = %q, want noted req_x when satelle prints nothing", got)
	}

	r = runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, x), steps: steps(t, openTab, expand("req_x"), []any{"click", "note-send-req_x"})})
	for _, c := range r.Calls {
		if strings.HasPrefix(c, "request note") {
			t.Errorf("an empty note box ran %q", c)
		}
	}

	const reason = "notes are closed on req_x"
	r = runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, x), env: []string{"FAKE_NOTE_REFUSE=" + reason},
		steps: steps(t, openTab, expand("req_x"), []any{"type", "req_x", "hello there"}, []any{"click", "note-send-req_x"}, []any{"snap"})})
	s = r.Snaps[len(r.Snaps)-1]
	if got, _ := nodeOf(s, "note-refusal-req_x"); got != reason {
		t.Errorf("note refusal = %q, want %q without the prefix", got, reason)
	}
	if _, ok := nodeOf(s, "approvals-banner"); ok {
		t.Error("a refused note set a banner")
	}
	if s.NoteBoxes["req_x"] != "hello there" || len(nodeIDs(s, "select-req_x-")) != 3 {
		t.Errorf("box %q, selects %v; want the text kept and the selects unchanged", s.NoteBoxes["req_x"], nodeIDs(s, "select-req_x-"))
	}
}

func answeredReq(id string) map[string]any {
	return waitingReq(id, map[string]any{"status": "answered", "answered_at": "2026-12-04T03:45:00Z", "answered_by": "ada@example.com", "answer_option": "a"})
}

func noteBoxIDs(s panelSnap) []string {
	ids := make([]string, 0, len(s.NoteBoxes))
	for id := range s.NoteBoxes {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

func TestPanelApprovalsEveryCardHasNoteBox(t *testing.T) {
	x, y := waitingReq("req_x", nil), waitingReq("req_y", nil)
	r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, x, y), steps: steps(t, openTab, expand("req_x"), []any{"snap"}, expand("req_y"), []any{"snap"})})
	for i, id := range []string{"req_x", "req_y"} {
		if _, ok := nodeOf(r.Snaps[1+i], "note-"+id); !ok {
			t.Errorf("card %s has no note box; nodes %v", id, nodeIDs(r.Snaps[1+i], "note"))
		}
	}
	if got := noteBoxIDs(r.Snaps[1]); !slices.Equal(got, []string{"req_x", "req_y"}) {
		t.Errorf("note boxes = %v, want req_x and req_y", got)
	}
}

func TestPanelApprovalsCreatesNoStateInRender(t *testing.T) {
	t.Run("guard", func(t *testing.T) {
		r := runPanel(t, panelCase{scenario: "render-guard"})
		if !strings.Contains(r.Guard, "cannot run during render") {
			t.Fatalf("guard = %q, want InputState.new refused during render", r.Guard)
		}
	})
	x, y := waitingReq("req_x", nil), waitingReq("req_y", nil)
	for name, c := range map[string]panelCase{
		"tab click":  {scenario: "steps", reqMine: reqJSON(t, x, y), steps: steps(t, openTab, expand("req_x"), []any{"snap"}, expand("req_y"), []any{"snap"})},
		"stored tab": {scenario: "steps", reqMine: reqJSON(t, x, y), seed: `{"tab:s1":"approvals"}`, steps: steps(t, expand("req_x"), []any{"snap"}, expand("req_y"), []any{"snap"})},
	} {
		t.Run(name, func(t *testing.T) {
			s := runPanel(t, c).Snaps
			for i, id := range []string{"req_x", "req_y"} {
				if _, ok := nodeOf(s[len(s)-2+i], "note-"+id); !ok {
					t.Errorf("card %s has no note box", id)
				}
			}
		})
	}
	t.Run("checking", func(t *testing.T) {
		for _, asked := range []string{"mine", "everyone"} {
			r := runPanel(t, panelCase{checking: "true", scenario: "steps", seed: `{"tab:s1":"approvals","asked:s1":"` + asked + `"}`})
			s := r.Snaps[0]
			if _, ok := nodeOf(s, "note-req_sample"); !ok {
				t.Errorf("%s: the sample card has no note box", asked)
			}
			if got := noteBoxIDs(s); !slices.Equal(got, []string{"req_answered", "req_external", "req_sample"}) {
				t.Errorf("%s: note boxes = %v, want req_answered, req_external and req_sample", asked, got)
			}
		}
	})
}

func TestPanelApprovalsRefreshDropsGoneNoteBoxes(t *testing.T) {
	x, y := waitingReq("req_x", nil), waitingReq("req_y", nil)
	r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, x, y),
		steps: steps(t, openTab, expand("req_y"), []any{"type", "req_y", "keep me"}, []any{"write", "FAKE_REQ_MINE", reqJSON(t, y)}, []any{"tick", 60000}, []any{"snap"})})
	s := r.Snaps[len(r.Snaps)-1]
	if requestIDs(s) != "req_y" {
		t.Fatalf("requests = %q, want req_y only after the refresh", requestIDs(s))
	}
	if !maps.Equal(s.NoteBoxes, map[string]string{"req_y": "keep me"}) {
		t.Errorf("note boxes = %v, want req_y with its text only", s.NoteBoxes)
	}
	if _, ok := nodeOf(s, "note-req_x"); ok {
		t.Error("the dropped request still shows its note box")
	}
	if _, ok := nodeOf(s, "note-req_y"); !ok {
		t.Error("the kept request lost its note box")
	}
}

const panelFixedInputs = 2

func liveMatchesRows(t *testing.T, label string, s panelSnap) {
	t.Helper()
	if want := 2*s.Rows + panelFixedInputs; s.Inputs.Live != want {
		t.Errorf("%s: live inputs = %d (made %d, released %d) for %d rows %q, want %d", label, s.Inputs.Live, s.Inputs.Made, s.Inputs.Released, s.Rows, s.RowIDs, want)
	}
	if s.Inputs.Misuse != 0 {
		t.Errorf("%s: %d handles were released twice or written after release", label, s.Inputs.Misuse)
	}
}

func TestPanelApprovalsReleasesGoneRequestInputs(t *testing.T) {
	x, y := waitingReq("req_x", nil), waitingReq("req_y", nil)
	t.Run("refresh", func(t *testing.T) {
		r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, x, y),
			steps: steps(t, openTab, expand("req_y"), []any{"type", "req_y", "keep me"}, []any{"typecomment", "req_y", "why"},
				[]any{"hold", "req_x"}, []any{"hold", "req_y"}, []any{"write", "FAKE_REQ_MINE", reqJSON(t, y)}, []any{"tick", 60000}, []any{"snap"})})
		s := r.Snaps[len(r.Snaps)-1]
		if got := s.Held["req_x"]; !got.Note || !got.Comment {
			t.Errorf("req_x left the rows: released %+v, want its note and comment released", got)
		}
		if got := s.Held["req_y"]; got.Note || got.Comment {
			t.Errorf("req_y stayed: released %+v, want neither released", got)
		}
		if !maps.Equal(s.NoteBoxes, map[string]string{"req_y": "keep me"}) || !maps.Equal(s.CommentBoxes, map[string]string{"req_y": "why"}) {
			t.Errorf("note boxes %v, comment boxes %v; want req_y's typed text only", s.NoteBoxes, s.CommentBoxes)
		}
		liveMatchesRows(t, "refresh", s)
	})
	t.Run("project switch", func(t *testing.T) {
		r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, x, y),
			steps: steps(t, openTab, []any{"hold", "req_x"}, []any{"hold", "req_y"}, []any{"cd", "PANEL_ELSEWHERE"}, []any{"snap"})})
		s := r.Snaps[len(r.Snaps)-1]
		for _, id := range []string{"req_x", "req_y"} {
			if got := s.Held[id]; !got.Note || !got.Comment {
				t.Errorf("%s left with the project: released %+v, want its note and comment released", id, got)
			}
		}
		if s.Rows != 0 {
			t.Errorf("rows = %q in an ungoverned folder, want none", s.RowIDs)
		}
		liveMatchesRows(t, "project switch", s)
	})
}

func TestPanelApprovalsInputsStayFlatOverChurn(t *testing.T) {
	const switches = 500
	w, x, y, z := waitingReq("req_w", nil), waitingReq("req_x", nil), waitingReq("req_y", nil), waitingReq("req_z", nil)
	type set struct {
		Mine     string `json:"mine"`
		Everyone string `json:"everyone"`
	}
	sets := []set{
		{reqJSON(t, x, y), reqJSON(t, y)},
		{reqJSON(t, z), reqJSON(t, x, z)},
		{reqJSON(t), reqJSON(t, y, w)},
	}
	wantIDs := []string{"req_x,req_y", "req_x,req_z", "req_w,req_y"}
	b, err := json.Marshal(sets)
	if err != nil {
		t.Fatal(err)
	}
	r := runPanel(t, panelCase{scenario: "churn", env: []string{"CHURN=" + strconv.Itoa(switches), "CHURN_SETS=" + string(b)}})
	if len(r.Churn) != switches {
		t.Fatalf("churn ran %d switches, want %d", len(r.Churn), switches)
	}
	for i, c := range r.Churn {
		if c.AwayRows != 0 || c.IDs != wantIDs[i%len(sets)] {
			t.Fatalf("switch %d: %d rows away, %q back; want none away and %q back", i, c.AwayRows, c.IDs, wantIDs[i%len(sets)])
		}
	}
	first, last := r.Churn[0], r.Churn[switches-1]
	if first.Rows != 2 || last.Rows != 2 {
		t.Fatalf("rows first %d, last %d; want 2 each so the counts compare", first.Rows, last.Rows)
	}
	if last.Live > first.Live {
		t.Errorf("live inputs after the last switch = %d, after the first = %d; want no growth", last.Live, first.Live)
	}
	for i, c := range r.Churn {
		if c.Misuse != 0 || c.Live != 2*c.Rows+panelFixedInputs {
			t.Errorf("switch %d: live %d for %d rows, misuse %d; want %d and none", i, c.Live, c.Rows, c.Misuse, 2*c.Rows+panelFixedInputs)
			break
		}
	}
}

func TestPanelApprovalsLiveInputsMatchRows(t *testing.T) {
	x, y, z := waitingReq("req_x", nil), waitingReq("req_y", nil), waitingReq("req_z", nil)
	r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, x, y),
		steps: steps(t, openTab, []any{"snap", "first load"},
			[]any{"write", "FAKE_REQ_MINE", reqJSON(t, y)}, []any{"tick", 60000}, []any{"snap", "refresh"},
			[]any{"cd", "PANEL_ELSEWHERE"}, []any{"snap", "ungoverned"},
			[]any{"write", "FAKE_REQ_MINE", reqJSON(t, x, z)}, []any{"cd", "PANEL_REPO"}, []any{"snap", "back"},
			[]any{"write", "FAKE_REQ_MINE", "not json"}, []any{"write", "FAKE_REQUESTS", "not json"}, []any{"tick", 60000}, []any{"snap", "refused"})})
	want := map[string]string{"first load": "req_x,req_y", "refresh": "req_y", "ungoverned": "", "back": "req_x,req_z", "refused": ""}
	seen := 0
	for _, s := range r.Snaps {
		ids, ok := want[s.View]
		if !ok {
			continue
		}
		seen++
		if s.RowIDs != ids {
			t.Errorf("%s: rows %q, want %q", s.View, s.RowIDs, ids)
		}
		liveMatchesRows(t, s.View, s)
	}
	if seen != len(want) {
		t.Fatalf("saw %d of the %d labelled snaps", seen, len(want))
	}
}

func TestPanelApprovalsScopeAndFilterKeepInputs(t *testing.T) {
	x, y, z := waitingReq("req_x", nil), waitingReq("req_y", nil), waitingReq("req_z", nil)
	r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, x, y), requests: reqJSON(t, y, z),
		steps: steps(t, openTab, expand("req_x"), []any{"type", "req_x", "keep me"}, []any{"typecomment", "req_x", "why"}, []any{"snap", "before"},
			[]any{"asked", "everyone"}, []any{"scope", "all"}, []any{"filter", "req_z"}, []any{"scope", "active"}, []any{"asked", "mine"}, []any{"filter", ""},
			[]any{"snap", "after"})})
	before, after := r.Snaps[len(r.Snaps)-2], r.Snaps[len(r.Snaps)-1]
	if before.View != "before" || after.View != "after" {
		t.Fatalf("snaps %q and %q, want before and after", before.View, after.View)
	}
	if after.Inputs.Made != before.Inputs.Made || after.Inputs.Released != before.Inputs.Released {
		t.Errorf("inputs made %d -> %d, released %d -> %d; want scope, asked and filter to create and release none",
			before.Inputs.Made, after.Inputs.Made, before.Inputs.Released, after.Inputs.Released)
	}
	if after.NoteBoxes["req_x"] != "keep me" || after.CommentBoxes["req_x"] != "why" {
		t.Errorf("req_x note %q, comment %q; want the typed text kept", after.NoteBoxes["req_x"], after.CommentBoxes["req_x"])
	}
	if after.Inputs.Misuse != 0 {
		t.Errorf("%d handles were released twice or written after release", after.Inputs.Misuse)
	}
	liveMatchesRows(t, "after", after)
}

func TestPanelCheckingShowsSampleRequests(t *testing.T) {
	r := runPanel(t, panelCase{checking: "true", scenario: "steps", seed: `{"tab:s1":"approvals"}`})
	s := r.Snaps[0]
	if requestIDs(s) != "req_sample" || s.ApprovalsCount == nil || *s.ApprovalsCount != "1" {
		t.Errorf("checking: requests %q, count %v; want the sample row and a count of 1", requestIDs(s), s.ApprovalsCount)
	}
	if _, ok := nodeOf(s, "reqcard-req_sample"); !ok {
		t.Error("checking: the sample row is not expanded to its card")
	}
	cardBlocks(t, s, "req_sample", []wantBlock{
		{opt: "a", name: "Option A", label: "A", cost: "low", recommended: true},
		{opt: "b", name: "Option B", label: "B", cost: "high"},
		{opt: "reject", name: "Reject all"},
	})
	r = runPanel(t, panelCase{checking: "true", scenario: "steps", seed: `{"tab:s1":"approvals","asked:s1":"everyone","reqscope:s1":"all"}`})
	if s := r.Snaps[0]; requestIDs(s) != "req_sample,req_external,req_answered" || len(nodeIDs(s, "settled-req_answered")) != 1 {
		t.Errorf("checking everyone all: requests %q, want the sample rows and the settled sample line", requestIDs(s))
	}
	r = runPanel(t, panelCase{checking: "true", scenario: "steps", seed: `{"tab:s1":"approvals","asked:s1":"everyone"}`})
	if s := r.Snaps[0]; requestIDs(s) != "req_sample,req_external" {
		t.Errorf("checking everyone active: requests %q, want the open sample rows only", requestIDs(s))
	}
	r = runPanel(t, panelCase{checking: "true", scenario: "steps", seed: `{"tab:s1":"approvals","reqscope:s1":"all"}`})
	if s := r.Snaps[0]; requestIDs(s) != "req_sample,req_answered" || s.ApprovalsCount == nil || *s.ApprovalsCount != "1" {
		t.Errorf("checking waiting on you all: requests %q, count %v; want the sample row, its answered line and a count of 1", requestIDs(s), s.ApprovalsCount)
	}
	r = runPanel(t, panelCase{checking: "true", scenario: "steps", seed: `{"tab:s1":"approvals","asked:s1":"everyone"}`,
		steps: steps(t, expand("req_external"), []any{"snap"})})
	s = r.Snaps[len(r.Snaps)-1]
	if got, _ := nodeOf(s, "question-req_external"); got != "Approve the sample pull request?" {
		t.Errorf("checking no-options sample: question = %q", got)
	}
	if got, _ := nodeOf(s, "bodylink-req_external"); got != "Open in browser" {
		t.Errorf("checking no-options sample: body link = %q, want Open in browser", got)
	}
	if sel := strings.Join(nodeIDs(s, "select-req_external-"), ","); sel != "select-req_external-ack,select-req_external-reject" {
		t.Errorf("checking no-options sample: selects %q, want ack and reject all", sel)
	}
	if c, ok := nodeOf(s, "reqcard-req_external"); !ok || !strings.Contains(c, "Reject all") {
		t.Errorf("checking no-options sample: card = %q (shown %v), want it shown with Reject all", c, ok)
	}
	if got, _ := nodeOf(s, "cmdtext-req_external"); got != "echo sample" {
		t.Errorf("checking no-options sample: command = %q, want echo sample", got)
	}
	if got, _ := nodeOf(s, "copycmd-req_external"); got != "Copy command" {
		t.Errorf("checking no-options sample: copy control = %q, want Copy command", got)
	}
}

func TestPanelApprovalsShowsTheActBeforeAnswering(t *testing.T) {
	x := waitingReq("req_x", map[string]any{"act": map[string]any{"script": ".satelle/scripts/pr-vote.sh", "params": map[string]any{"pr": "3392", "vote": "approve"}}})
	y := waitingReq("req_y", nil)
	a := waitingReq("req_a", map[string]any{"status": "answered", "answered_at": "2026-12-04T03:45:00Z", "answered_by": "ada@example.com", "answer_option": "a",
		"act_identity": "ada@contoso.com", "act_result": "voted approve on 3392"})
	r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, x, y), requests: reqJSON(t, x, y, a),
		steps: steps(t, openTab, expand("req_x"), []any{"snap"}, expand("req_y"), []any{"snap"},
			[]any{"click", "asked-everyone"}, []any{"click", "reqscope-all"}, []any{"snap"})})
	s, plain, all := r.Snaps[1], r.Snaps[2], r.Snaps[3]
	if got, _ := nodeOf(s, "act-req_x"); !strings.Contains(got, ".satelle/scripts/pr-vote.sh") {
		t.Errorf("act row = %q, want the script path", got)
	}
	if got, _ := nodeOf(s, "actparams-req_x"); !strings.Contains(got, "pr=3392") || !strings.Contains(got, "vote=approve") {
		t.Errorf("act params row = %q, want pr=3392 and vote=approve", got)
	}
	if len(nodeIDs(s, "select-req_x-")) == 0 {
		t.Error("the act card offers no select")
	}
	for _, c := range r.Calls {
		if strings.HasPrefix(c, "request answer") {
			t.Errorf("calls = %v, want no answer before a click", r.Calls)
		}
	}
	for _, prefix := range []string{"act-req_y", "actparams-req_y"} {
		if _, ok := nodeOf(plain, prefix); ok {
			t.Errorf("a row with no act shows %s", prefix)
		}
	}
	if got, _ := nodeOf(all, "settled-req_a"); !strings.Contains(got, "acted as ada@contoso.com") || !strings.Contains(got, "voted approve on 3392") {
		t.Errorf("settled-req_a = %q, want the acted-as identity and the result", got)
	}
}

func TestPanelApprovalsAnswerCarriesAComment(t *testing.T) {
	for _, option := range []string{"b", "reject"} {
		x := waitingReq("req_x", map[string]any{"body_version": 2})
		r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, x),
			steps: steps(t, openTab, expand("req_x"), []any{"typecomment", "req_x", "labs runs anywhere"}, []any{"click", "select-req_x-" + option}, []any{"snap"})})
		want := "request answer req_x --option " + option + " --version 2 --comment labs runs anywhere"
		at := slices.Index(r.Calls, want)
		if at < 0 || at+1 >= len(r.Calls) || r.Calls[at+1] != "as-person argc=9 SATELLE_SESSION=unset" {
			t.Fatalf("calls = %v, want %q with the comment as one argument", r.Calls, want)
		}
		if got := r.Snaps[len(r.Snaps)-1].CommentBoxes["req_x"]; got != "" {
			t.Errorf("%s: comment box = %q, want it cleared after the answer", option, got)
		}
	}
}

func TestPanelApprovalsAnswerWithBlankCommentAddsNoFlag(t *testing.T) {
	x := waitingReq("req_x", map[string]any{"body_version": 2})
	r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, x),
		steps: steps(t, openTab, expand("req_x"), []any{"typecomment", "req_x", "   "}, []any{"click", "select-req_x-b"}, []any{"snap"})})
	at := slices.Index(r.Calls, "request answer req_x --option b --version 2")
	if at < 0 || at+1 >= len(r.Calls) || r.Calls[at+1] != "as-person argc=7 SATELLE_SESSION=unset" {
		t.Fatalf("calls = %v, want request answer req_x --option b --version 2 with no --comment", r.Calls)
	}
}

func TestPanelApprovalsCommentKeptOnRefusal(t *testing.T) {
	const reason = "req_x is addressed to bob@example.com, not you"
	x := waitingReq("req_x", nil)
	r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, x), env: []string{"FAKE_ANSWER_REFUSE=" + reason},
		steps: steps(t, openTab, expand("req_x"), []any{"typecomment", "req_x", "why"}, []any{"click", "select-req_x-a"}, []any{"snap"})})
	s := r.Snaps[len(r.Snaps)-1]
	if s.CommentBoxes["req_x"] != "why" {
		t.Errorf("comment box = %q, want its text kept on a refusal", s.CommentBoxes["req_x"])
	}
	if got, _ := nodeOf(s, "refusal-req_x"); got != reason {
		t.Errorf("refusal = %q, want %q", got, reason)
	}
}

func TestPanelApprovalsDecisionShowsTheComment(t *testing.T) {
	a, b := answeredReq("req_a"), answeredReq("req_b")
	a["answer_comment"] = "labs runs anywhere"
	r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, a, b), requests: reqJSON(t, a, b),
		steps: steps(t, openTab, []any{"click", "reqscope-all"}, settledRowClick("req_a"), []any{"snap"}, settledRowClick("req_b"), []any{"snap"})})
	sa, sb := r.Snaps[len(r.Snaps)-2], r.Snaps[len(r.Snaps)-1]
	if got, _ := nodeOf(sa, "decisioncomment-req_a"); got != "comment: labs runs anywhere" {
		t.Errorf("decisioncomment-req_a = %q, want the comment", got)
	}
	if _, ok := nodeOf(sb, "decisioncomment-req_b"); ok {
		t.Error("an answer with no comment shows a comment line")
	}
}

func TestPanelApprovalsCommentBoxOnlyWhereAnswerable(t *testing.T) {
	x := waitingReq("req_x", nil)
	open := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, x), steps: steps(t, openTab, expand("req_x"), []any{"snap"})})
	if _, ok := nodeOf(open.Snaps[len(open.Snaps)-1], "comment-req_x"); !ok {
		t.Error("an open card has no comment box")
	}
	a := answeredReq("req_a")
	change := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, a), requests: reqJSON(t, a),
		steps: steps(t, openTab, []any{"click", "reqscope-all"}, settledRowClick("req_a"), []any{"snap"})})
	if _, ok := nodeOf(change.Snaps[len(change.Snaps)-1], "comment-req_a"); !ok {
		t.Error("a change-mode card has no comment box")
	}
	c := answeredReq("req_c")
	maps.Copy(c, map[string]any{"status": "actioned", "actioned_by": "worker@example.com", "actioned_at": "2026-12-04T04:00:00Z"})
	m := waitingReq("req_m", map[string]any{"body": markdownDecisionBody, "status": "answered", "answer_option": "ack",
		"answered_by": "ada@example.com", "answered_at": "2026-12-04T03:45:00Z"})
	for _, row := range []map[string]any{c, m} {
		id := row["id"].(string)
		r := runPanel(t, panelCase{scenario: "steps", reqMine: reqJSON(t, row), requests: reqJSON(t, row),
			steps: steps(t, openTab, []any{"click", "reqscope-all"}, settledRowClick(id), []any{"snap"})})
		s := r.Snaps[len(r.Snaps)-1]
		if _, ok := nodeOf(s, "reqcard-"+id); !ok {
			t.Fatalf("no card for %s", id)
		}
		if _, ok := nodeOf(s, "comment-"+id); ok {
			t.Errorf("%s offers a comment box with nothing to press", id)
		}
	}
}

func markedBoard(columns, mark string) string {
	return strings.TrimSuffix(columns, "}") + `,"mark":"` + mark + `"}`
}

func callsMatching(calls []string, prefix string) []string {
	var out []string
	for _, c := range calls {
		if strings.HasPrefix(c, prefix) {
			out = append(out, c)
		}
	}
	return out
}

func TestPanelStoriesWaitOnOneProcess(t *testing.T) {
	ten := [][]any{}
	for range 30 {
		ten = append(ten, []any{"tick", 20000})
	}
	r := runPanel(t, panelCase{scenario: "steps", version: "satelle 1.2.3", board: markedBoard(switchColumns, "m1"),
		steps: steps(t, append(ten, []any{"snap"})...)})
	if n := callCount(r, "story board --json --open"); n != 1 {
		t.Errorf("story board --json --open ran %d times over ten idle minutes, want once (the initial read); calls = %v", n, r.Calls)
	}
	if waits := callsMatching(r.Calls, "story board --json --open --wait"); len(waits) != 1 || waits[0] != "story board --json --open --wait m1" {
		t.Errorf("waiting processes = %v, want exactly one story board --json --open --wait m1", waits)
	}
	if boards := callsMatching(r.Calls, "story board"); len(boards) != 2 {
		t.Errorf("story board calls = %v, want the initial read and one waiting process", boards)
	}
	if lists := callsMatching(r.Calls, "story list"); len(lists) != 0 {
		t.Errorf("story list calls = %v, want none", lists)
	}
	timed := false
	for _, ms := range r.Intervals {
		timed = timed || ms == 20000
	}
	if !timed {
		t.Errorf("no 20s timer registered; intervals = %v", r.Intervals)
	}
	if n := callCount(r, "version"); n < 31 {
		t.Errorf("satelle version ran %d times, want the footer to keep its 20s refresh (at least 31)", n)
	}
	if s := r.Snaps[len(r.Snaps)-1]; sortedIDs(s) != "sto_mid,sto_sw" || footerOf(t, s) != "satelle 1.2.3" {
		t.Errorf("after ten minutes: stories %q, footer %q", sortedIDs(s), footerOf(t, s))
	}
}

func TestPanelShowsRowsTheWaitPrints(t *testing.T) {
	next := markedBoard(strings.Replace(switchColumns, `{"name":"plan","stories":[`,
		`{"name":"plan","stories":[{"id":"sto_new","title":"Fresh one","status":"plan","updated_at":"2026-01-06T00:00:00Z"},`, 1), "m2")
	c := panelCase{scenario: "steps", board: markedBoard(switchColumns, "m1"),
		steps: steps(t, []any{"click", "story-sto_mid"}, []any{"snap"}, []any{"write", "FAKE_BOARD", next}, []any{"wake"}, []any{"snap"})}
	r := runPanel(t, c)
	before, after := r.Snaps[1], r.Snaps[2]
	if strings.Contains(storyIDs(before), "sto_new") {
		t.Fatalf("sto_new shown before the waiting process printed: %q", storyIDs(before))
	}
	c.steps = steps(t, []any{"write", "FAKE_BOARD", next}, []any{"wake"}, []any{"snap"})
	if s := runPanel(t, c).Snaps[1]; !strings.Contains(storyIDs(s), "sto_new") {
		t.Errorf("after the waiting process printed: stories %q, want sto_new with no timed refresh", storyIDs(s))
	}
	got := r.Calls[before.CallsAt:after.CallsAt]
	if waits := callsMatching(got, "story board"); len(waits) != 1 || waits[0] != "story board --json --open --wait m2" {
		t.Errorf("calls after the wake = %v, want exactly one new story board --json --open --wait m2 and no board read", got)
	}
	if callCount(panelRun{Calls: got}, "story get sto_mid --json") != 1 {
		t.Errorf("calls after the wake = %v, want the open story's detail reloaded once", got)
	}
}

func TestPanelSwitchWaitsWithTheNewFilter(t *testing.T) {
	all := markedBoard(switchColumns, "m1")
	stale := `{"columns":[{"name":"plan","stories":[{"id":"sto_mid","title":"In flight","status":"plan","updated_at":"2026-01-03T00:00:00Z"}]}],"mark":"m9"}`
	r := runPanel(t, panelCase{scenario: "steps", board: all,
		steps: steps(t, []any{"click", "mode-all"}, []any{"snap"}, []any{"write", "FAKE_BOARD", stale}, []any{"wake"}, []any{"write", "FAKE_BOARD", all}, []any{"snap"},
			[]any{"click", "mode-open"}, []any{"click", "mode-active"}, []any{"snap"})})
	start, switched, woke, back := r.Snaps[0], r.Snaps[1], r.Snaps[2], r.Snaps[3]
	got := r.Calls[start.CallsAt:switched.CallsAt]
	if boards := callsMatching(got, "story board"); len(boards) != 1 || boards[0] != "story board --json" {
		t.Errorf("calls for the switch to all = %v, want one story board --json and no second waiting process", got)
	}
	if waits := callsMatching(r.Calls[:switched.CallsAt], "story board --json --open --wait"); len(waits) != 1 {
		t.Errorf("waiting processes before the wake = %v, want only the first --open one", waits)
	}
	if sortedIDs(switched) != "sto_cx,sto_dn,sto_mid,sto_st,sto_sw" || sortedIDs(woke) != sortedIDs(switched) {
		t.Errorf("all: stories %q, after the stale --open wait returned %q; want every story both times", sortedIDs(switched), sortedIDs(woke))
	}
	got = r.Calls[switched.CallsAt:woke.CallsAt]
	if boards := callsMatching(got, "story board"); len(boards) != 1 || boards[0] != "story board --json --wait m1" {
		t.Errorf("calls after the stale wait returned = %v, want one story board --json --wait m1 without --open", got)
	}
	if boards := callsMatching(r.Calls[woke.CallsAt:back.CallsAt], "story board"); len(boards) != 1 || boards[0] != "story board --json --open" {
		t.Errorf("calls for all, then open, then active = %v, want the one read for leaving all only", r.Calls[woke.CallsAt:back.CallsAt])
	}
	if back.Chip != "mode-active" || sortedIDs(back) != "sto_mid,sto_sw" {
		t.Errorf("active again: chip %q, stories %q", back.Chip, sortedIDs(back))
	}
	openActive := runPanel(t, panelCase{scenario: "steps", board: all,
		steps: steps(t, []any{"click", "mode-open"}, []any{"snap"}, []any{"click", "mode-active"}, []any{"snap"})})
	if boards := callsMatching(openActive.Calls[openActive.Snaps[0].CallsAt:], "story board"); len(boards) != 0 {
		t.Errorf("active to open to active ran %v, want no board read", boards)
	}
	if s := openActive.Snaps[1]; sortedIDs(s) != "sto_mid,sto_st,sto_sw" {
		t.Errorf("open: stories %q, filtered in the panel from the active read", sortedIDs(s))
	}
}

func TestPanelRestartsAFailedWait(t *testing.T) {
	r := runPanel(t, panelCase{scenario: "steps", board: markedBoard(switchColumns, "m1"),
		steps: steps(t, []any{"failwait"}, []any{"snap"}, []any{"tick", 20000}, []any{"snap"})})
	start, failed, ticked := r.Snaps[0], r.Snaps[1], r.Snaps[2]
	if boards := callsMatching(r.Calls[start.CallsAt:failed.CallsAt], "story board"); len(boards) != 0 {
		t.Errorf("calls after the wait failed = %v, want no board read and no new waiting process", boards)
	}
	if sortedIDs(failed) != "sto_mid,sto_sw" {
		t.Errorf("after the wait failed: stories %q, want the rows kept", sortedIDs(failed))
	}
	boards := callsMatching(r.Calls[failed.CallsAt:ticked.CallsAt], "story board")
	if !slices.Equal(boards, []string{"story board --json --open", "story board --json --open --wait m1"}) {
		t.Errorf("calls at the next refresh = %v, want one story board --json --open and a new waiting process", boards)
	}
}

func syncStatus(t *testing.T, sync map[string]any) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{"control": "repo", "sync": sync})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func textOf(p *string) string {
	if p == nil {
		return "<none>"
	}
	return *p
}

func TestPanelHeaderShowsLastSync(t *testing.T) {
	at := time.Now().Add(-5*time.Minute - 10*time.Second).UTC().Format(time.RFC3339)
	for _, c := range []panelCase{{}, {board: markedBoard(switchColumns, "m1")}} {
		c.statusJSON = syncStatus(t, map[string]any{"store": "satelle.dev project p", "last_success": at})
		s := runPanel(t, c).Snaps[0]
		if textOf(s.Synced) != "synced 5m ago" || s.Stale != nil {
			t.Errorf("board %v: synced %q, stale %q; want synced 5m ago and no stale mark", c.board != "", textOf(s.Synced), textOf(s.Stale))
		}
	}
	if s := runPanel(t, panelCase{statusJSON: `{"control":"repo"}`}).Snaps[0]; s.Synced != nil || s.Stale != nil {
		t.Errorf("no sync block: synced %q, stale %q; want neither", textOf(s.Synced), textOf(s.Stale))
	}
	if s := runPanel(t, panelCase{elsewhere: true, statusJSON: syncStatus(t, map[string]any{"last_success": at})}).Snaps[0]; s.Synced != nil {
		t.Errorf("a folder that is not a project shows synced %q", textOf(s.Synced))
	}
}

func TestPanelHeaderMarksStaleSync(t *testing.T) {
	const reason = "rpc error: code = Unavailable"
	ok := time.Now().Add(-30 * time.Minute).UTC().Format(time.RFC3339)
	until := time.Now().Add(3 * time.Minute).UTC().Truncate(time.Second)
	clock := until.Format("15:04:05")
	backoff := map[string]any{"server": "https://satelle.dev", "since": ok, "until": until.Format(time.RFC3339)}
	for name, tc := range map[string]struct {
		sync map[string]any
		want string
	}{
		"failing": {map[string]any{"last_success": ok, "reason": reason}, "possibly stale: sync failing: " + reason},
		"backoff": {map[string]any{"last_success": ok, "backoff": backoff}, "possibly stale: satelle.dev backing off until " + clock},
		"both":    {map[string]any{"last_success": ok, "reason": reason, "backoff": backoff}, "possibly stale: sync failing: " + reason + " · satelle.dev backing off until " + clock},
	} {
		s := runPanel(t, panelCase{statusJSON: syncStatus(t, tc.sync)}).Snaps[0]
		if textOf(s.Stale) != tc.want {
			t.Errorf("%s: stale %q, want %q", name, textOf(s.Stale), tc.want)
		}
		if textOf(s.Synced) != "synced 30m ago" {
			t.Errorf("%s: synced %q, want synced 30m ago beside the mark", name, textOf(s.Synced))
		}
	}
}

func TestPanelHeaderClearsStaleAfterSync(t *testing.T) {
	stale := map[string]any{"last_success": time.Now().Add(-time.Hour).UTC().Format(time.RFC3339), "reason": "rpc error: code = Unavailable",
		"backoff": map[string]any{"server": "https://satelle.dev", "until": time.Now().Add(time.Minute).UTC().Format(time.RFC3339)}}
	fresh := syncStatus(t, map[string]any{"last_success": time.Now().UTC().Format(time.RFC3339)})
	for _, c := range []panelCase{{}, {board: markedBoard(switchColumns, "m1")}} {
		c.scenario, c.statusJSON = "steps", syncStatus(t, stale)
		c.steps = steps(t, []any{"snap"}, []any{"write", "FAKE_STATUS", fresh}, []any{"tick", 20000}, []any{"snap"})
		r := runPanel(t, c)
		before, after := r.Snaps[1], r.Snaps[2]
		if before.Stale == nil {
			t.Fatalf("board %v: no stale mark before the sync succeeded", c.board != "")
		}
		if after.Stale != nil || textOf(after.Synced) != "synced <1m ago" {
			t.Errorf("board %v: after the next sync and a 20s tick: stale %q, synced %q; want no mark and synced <1m ago", c.board != "", textOf(after.Stale), textOf(after.Synced))
		}
		if c.board != "" {
			if waits := callsMatching(r.Calls, "story board --json --open --wait"); len(waits) != 1 {
				t.Errorf("waiting processes = %v, want the one --wait left running across the tick", waits)
			}
		}
	}
}
