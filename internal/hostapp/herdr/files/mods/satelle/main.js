import { View, div } from "gpui-kit";
import { v_flex, h_flex, InputState, Input, Scrollbar, TextView } from "gpui-base";
import * as herdr from "herdr";

const { spaces, panes, focused, exec, run, watchFolder, theme, props } = herdr;
const checking = () => typeof herdr.checking === "function" && Boolean(herdr.checking());
const memory = {};
const shared = (k) => typeof herdr.shared === "function" ? herdr.shared(k) : memory[k];
const setShared = (k, v) => { if (typeof herdr.setShared === "function") herdr.setShared(k, v); else memory[k] = v; };

const STORY_MODES = ["active", "open", "all"], REQ_SCOPES = ["active", "all"];
const fetchesOpen = (mode) => mode !== "all";
const boardFlags = (onlyOpen, mine) => [...(onlyOpen ? ["--open"] : []), ...(mine ? ["--mine"] : [])];
const GROUPED = "grouped", VIEWS = [GROUPED, "working"];
const MAX_ROWS = 200;
const board = () => Boolean(props()?.board);
const newest = (list) => [...list].sort((a, b) => (a.updated_at < b.updated_at ? 1 : -1));
const foldKey = (set) => JSON.stringify([...set].sort());
function foldedOf(value) {
  try { const names = JSON.parse(value ?? "[]"); return new Set(Array.isArray(names) ? names.filter((n) => typeof n === "string") : []); }
  catch { return new Set(); }
}

const activeSpace = () => spaces().find((s) => s.active) ?? null;
const spaceId = () => activeSpace()?.id ?? "";

function location() {
  const fixed = props()?.folder;
  const space = activeSpace(), f = focused(), all = panes();
  const pane = f?.pane ? all.find((p) => p.pane === f.pane) : null;
  let cwd = fixed || pane?.cwd || f?.cwd;
  if (!cwd && f?.tab) cwd = all.find((p) => p.tab === f.tab && p.cwd)?.cwd;
  if (!cwd && space) { const tabs = space.tabs.map((tab) => tab.id); cwd = all.find((p) => tabs.includes(p.tab) && p.cwd)?.cwd; }
  return { cwd: cwd || space?.folder || null, on: space?.machine ?? null };
}
const key = () => JSON.stringify({ ...location(), space: spaceId() });

async function projectOf(loc) {
  if (!loc.cwd) return null;
  const r = await exec("satelle", ["runtime", "path"], { cwd: loc.cwd, on: loc.on });
  if (r.code === 127) throw new Error(refusalOf(r));
  if (r.code !== 0) return null;
  const slot = "shown:" + spaceId();
  if (shared(slot) !== "on") setShared(slot, "on");
  return { cwd: loc.cwd, on: loc.on ?? null };
}
const repoOf = (s) => s.repo || "self";
const took = (ms) => !ms ? null : ms < 1000 ? ms + "ms" : ms < 60000 ? Math.round(ms / 1000) + "s" : Math.floor(ms / 60000) + "m " + Math.round((ms % 60000) / 1000) + "s";
const two = (n) => String(n).padStart(2, "0");
const clock = (d) => two(d.getHours()) + ":" + two(d.getMinutes()) + ":" + two(d.getSeconds());
function age(at, now) {
  const ms = now - Date.parse(at ?? "");
  if (!(ms >= 0)) return "";
  const m = Math.floor(ms / 60000);
  return m < 60 ? m + "m" : m < 1440 ? Math.floor(m / 60) + "h" : Math.floor(m / 1440) + "d";
}
function syncedText(sync, now) {
  if (!sync) return null;
  if (!sync.last_success) return "never synced";
  const a = age(sync.last_success, now);
  return "synced " + (!a || a === "0m" ? "<1m" : a) + " ago";
}
function staleText(sync) {
  if (!sync) return null;
  const parts = [];
  if (sync.reason) parts.push("sync failing: " + sync.reason);
  if (sync.backoff?.until) parts.push("satelle.dev backing off until " + clock(new Date(sync.backoff.until)));
  return parts.length ? "possibly stale: " + parts.join(" · ") : null;
}

function readLedger(events) {
  const runs = {}, performers = {}, visited = new Set(), rejected = {};
  let round = null;
  const close = () => {
    if (round?.reject) { const from = String(round.transition ?? "").split("->")[0]; rejected[from] = (rejected[from] ?? 0) + 1; }
    round = null;
  };
  for (const e of events) {
    const p = e.payload ?? {};
    if (e.kind === "gate.run") {
      (runs[p.transition + " " + p.gate] ??= []).push(p);
      const attempt = p.attempt ?? "";
      if (!round || round.transition !== p.transition || ((attempt || round.attempt) ? attempt !== round.attempt : round.gates.has(p.gate))) {
        close(); round = { transition: p.transition, attempt, gates: new Set(), reject: false };
      }
      round.gates.add(p.gate);
      if (p.result === "reject") round.reject = true;
    }
    else if (e.kind === "performer.run") performers[p.state] = p;
    else if (e.kind === "item.transitioned") { close(); visited.add(p.from); visited.add(p.to); }
    else if (e.kind === "item.created" && p.status) visited.add(p.status);
  }
  close();
  return { runs, performers, visited, rejected };
}

function mainPath(route) {
  const states = route.states ?? [], byName = Object.fromEntries(states.map((s) => [s.name, s]));
  let at = states.find((s) => s.start)?.name;
  const path = [];
  while (at && !path.includes(at)) {
    path.push(at);
    if (byName[at]?.terminal) break;
    const next = (route.transitions ?? []).find((tr) => tr.from.includes(at) && byName[tr.to] && !byName[tr.to].park && !path.includes(tr.to));
    at = next?.to;
  }
  return path;
}

const RECENT_EVENTS = 10;
const when = (at) => { const d = new Date(at); return isNaN(d) ? String(at) : d.toLocaleString(); };
function summary(e) {
  const p = e.payload ?? {};
  switch (e.kind) {
    case "item.transitioned": return (p.from ?? "") + " → " + (p.to ?? "");
    case "gate.run": return [p.transition, p.gate, p.result].filter(Boolean).join(" ");
    case "performer.run": return [p.state, p.binding].filter(Boolean).join(" ");
    case "attachment.added": return p.name ?? "";
  }
  const json = JSON.stringify(e.payload ?? {});
  return json.length > 120 ? json.slice(0, 120) + "…" : json;
}

const SAMPLE = {
  id: "sto_sample", title: "A sample story", status: "middle", repo: "self", workflow: "delivery", category: "feature", tags: ["sample"],
  body: "## Feature\n\nA **sample** body.", criteria: ["Given a thing, when it runs, then it works"], assignees: ["someone"], working: ["someone"], updated_at: "2026-01-01T00:00:00Z",
};
const SAMPLE_PHASE = "sample";
const SAMPLE_ROUTE = {
  status: "middle", states: [{ name: "first", start: true }, { name: "middle", current: true }, { name: "last", terminal: true }],
  transitions: [{ from: ["first"], to: "middle" }, { from: ["middle"], to: "last", gates: [{ gate: "a", result: "accept" }, { gate: "b", result: "error", notes: "why" }, { gate: "c" }] }],
};

const SAMPLE_VERSION = "satelle 0.0.0 (sample)";
const SAMPLE_SYNC = { store: "satelle.dev project sample", last_success: "2026-01-01T00:00:00Z" };

const REQ_LIST = ["request", "list", "--json"];
const REQ_ANSWER = ["request", "answer"], ANSWER_OPTION_FLAG = "--option", ANSWER_VERSION_FLAG = "--version", ANSWER_COMMENT_FLAG = "--comment";
const REQ_NOTE = ["request", "note"], NOTE_TEXT_FLAG = "--body", PERSON_NOTE_FLAG = "--person";
const REQ_GET = ["request", "get"], REQ_GET_JSON = "--json";
const REJECT_ALL = "reject", REJECT_ALL_LABEL = "Reject all", ACK = "ack", ACK_LABEL = "Ack";
const NO_SESSION = ["-u", "SATELLE_SESSION"];
const NOT_PROJECT = "This folder is not a satelle project";
const ROW_LINK = "link", ROW_SHOWN = "shown";
const STALE_MS = 30 * 60 * 1000, REQUESTS_EVERY = 60000;
const ANSWERED = "answered", WITHDRAWN = "withdrawn", ACTIONED = "actioned";
const settledStatus = (row) => row.status === ANSWERED || row.status === WITHDRAWN || row.status === ACTIONED;
const changeable = (row, mineIds) => row.status === ANSWERED && mineIds.has(row.id);
const STORIES = "stories", APPROVALS = "approvals", TABS = [STORIES, APPROVALS];
const ASKED_MINE = "mine", ASKED_EVERYONE = "everyone", ASKED = [ASKED_MINE, ASKED_EVERYONE];
const APPROVALS_KEYS = "j/k or ↑/↓ select · space or →/← expand and collapse · r refresh · e waiting on you / everyone";

const refusalOf = (r) => (r.stderr || r.stdout || "").trim().replace(/^satelle: /, "");
const firstLine = (text) => String(text ?? "").split("\n").map((l) => l.trim()).find(Boolean) ?? "";
function rowsOf(stdout) {
  const rows = JSON.parse(stdout || "[]");
  return Array.isArray(rows) ? rows.filter((r) => r && typeof r.id === "string") : [];
}

function withRejectAll(options) {
  const list = (Array.isArray(options) ? options : [])
    .map((o) => (typeof o === "string" ? { id: o } : o))
    .filter((o) => o && o.id !== undefined && o.id !== null)
    .map((o) => ({ ...o, id: String(o.id) }));
  const own = list.find((o) => o.id === REJECT_ALL);
  return [...list.filter((o) => o.id !== REJECT_ALL), { label: REJECT_ALL_LABEL, ...(own ?? {}), id: REJECT_ALL }];
}

function literalMarkdown(text) {
  return String(text ?? "").replace(/[!-\/:-@\[-\x60{-~]/g, "\\$&").replace(/\r?\n/g, "  \n");
}

function selectableText(id, text) {
  return TextView.markdown(id, literalMarkdown(text)).selectable(true);
}

function optionBlocks(card) {
  const present = (v) => v !== undefined && v !== null && v !== "";
  const text = !card || Boolean(card.text), ackable = text || Boolean(card.noOptions);
  const list = text ? [...(card?.options ?? []), { id: ACK }] : ackable ? [{ id: ACK }] : card.options;
  return withRejectAll(list).map((o) => {
    const reject = o.id === REJECT_ALL, ack = ackable && o.id === ACK;
    const label = reject ? (present(o.label) && o.label !== REJECT_ALL_LABEL ? String(o.label) : null) : ack ? null : String(o.label ?? o.id);
    return { id: o.id, name: reject ? REJECT_ALL_LABEL : ack ? ACK_LABEL : "Option " + o.id.toUpperCase(), label, button: ack ? ACK_LABEL : "Select",
      cost: present(o.cost) ? String(o.cost) : null, description: present(o.description) ? String(o.description) : null,
      recommended: Boolean(card) && o.id === card.recommended, display: Boolean(card?.text) && !reject && !ack };
  });
}

function decisionCard(body) {
  let v;
  try { v = JSON.parse(body); } catch { return null; }
  if (!v || typeof v !== "object" || Array.isArray(v) || typeof v.question !== "string") return null;
  const text = (x) => (x === undefined || x === null ? "" : typeof x === "string" ? x : JSON.stringify(x, null, 2));
  return { question: v.question, summary: text(v.summary), options: Array.isArray(v.options) ? v.options : [],
    recommended: v.recommended === undefined || v.recommended === null ? null : String(v.recommended), details: text(v.details),
    noOptions: !Object.prototype.hasOwnProperty.call(v, "options"), link: typeof v.link === "string" ? v.link.trim() : "",
    command: typeof v.command === "string" ? v.command : "" };
}

const MD_OPTION = /^\s*[-*]\s+([A-Za-z0-9][A-Za-z0-9_.-]*):\s+(.*?\S)\s+\(cost:\s*(.*?)\)\s*$/;
const MD_HEADING = /^\s*#{1,6}\s/, MD_OPTIONS_HEAD = /^\s*[*_]*Options[*_]*\s*:?[*_]*\s*$/i, MD_ANSWER_IT = /^\s*Answer it\b/i;
const MD_RECOMMENDED = /^\s*[*_]*Recommended[*_]*\s*:[*_]*\s*([A-Za-z0-9][A-Za-z0-9_.-]*)/i;
const mdLabel = (word) => new RegExp("^\\s*[*_]*" + word + "[*_]*\\s*[.:][*_]*\\s*", "i");

function markdownCard(body) {
  if (typeof body !== "string" || !body.trim()) return null;
  try { JSON.parse(body); return null; } catch {}
  const lines = body.split(/\r?\n/), start = lines.findIndex((l) => MD_OPTION.test(l));
  if (start < 0) return null;
  let end = start;
  while (end < lines.length && MD_OPTION.test(lines[end])) end++;
  const options = lines.slice(start, end).map((l) => l.match(MD_OPTION)).map(([, id, label, cost]) => ({ id, label, cost: cost.trim() }))
    .filter((o) => o.id.toLowerCase() !== ACK && o.id.toLowerCase() !== REJECT_ALL);
  if (!options.length) return null;
  let head = start - 1;
  while (head >= 0 && !lines[head].trim()) head--;
  if (head >= 0 && !MD_OPTIONS_HEAD.test(lines[head])) head = -1;
  let recommended = null, answerIt = false;
  const kept = lines.map((l, i) => {
    if (!l.trim()) { answerIt = false; return ""; }
    if (answerIt || (i >= start && i < end) || i === head || MD_HEADING.test(l)) return "";
    if (MD_ANSWER_IT.test(l)) { answerIt = true; return ""; }
    const rec = l.match(MD_RECOMMENDED);
    if (rec) { if (options.some((o) => o.id === rec[1])) recommended = rec[1]; return ""; }
    return l.trim();
  });
  const paras = kept.join("\n").split(/\n\s*\n/).map((p) => p.trim()).filter(Boolean);
  const question = (paras.shift() ?? "").replace(mdLabel("Question"), "").replace(/\s*\n\s*/g, " ");
  const summary = paras.join("\n\n").replace(mdLabel("Reason"), "");
  return { question, summary, options, recommended, details: "", noOptions: false, link: "", command: "", text: true };
}

const cardOf = (body) => decisionCard(body) ?? markdownCard(body);

const answeredAt = (row) => (row.status === ANSWERED ? Date.parse(row.answered_at ?? "") : NaN);
const answeredLongAgo = (row, now) => now - answeredAt(row) > STALE_MS;

function settledLine(row) {
  return ["answered " + (row.answer_option ?? ""), row.answered_by ? "by " + row.answered_by : null,
    row.answered_at ? when(row.answered_at) : null, row.act_identity ? "acted as " + row.act_identity : null, row.act_result || null].filter(Boolean).join(" · ");
}

function staleness(row, currentState, now) {
  return row.status !== ACTIONED && answeredLongAgo(row, now) && typeof currentState === "string" && currentState === row.state;
}

const filterWords = (text) => String(text ?? "").toLowerCase().split(/\s+/).filter(Boolean);
const questionOf = (row) => { const card = cardOf(row.body); return card ? card.question : firstLine(row.body); };

function requestMatches(row, words) {
  if (!words.length) return true;
  const text = [row.id, row.item, row.item_title, row.class, questionOf(row)].filter((x) => typeof x === "string" && x).join(" ").toLowerCase();
  return words.every((w) => text.includes(w));
}

function listModel(mine, everyone, asked, scope, words = []) {
  const src = (asked === ASKED_MINE ? mine : everyone).filter((r) => requestMatches(r, words));
  return { open: src.filter((r) => !settledStatus(r)), settled: scope === "all" ? src.filter(settledStatus) : [] };
}

const addresseeOf = (row) => Array.isArray(row.addressee) ? row.addressee.filter(Boolean).join(", ") : typeof row.addressee === "string" ? row.addressee : "";

function browserLink(value) {
  if (typeof value !== "string") return null;
  const v = value.trim();
  if (!v || /[\s\u0000-\u001f\u007f]/.test(v)) return null;
  try {
    if (typeof URL === "function") return ["http:", "https:"].includes(new URL(v).protocol) ? v : null;
  } catch { return null; }
  return /^https?:\/\/[^\s]+$/i.test(v) ? v : null;
}

const SAMPLE_REQUESTS = [
  { id: "req_sample", item: SAMPLE.id, item_title: SAMPLE.title, class: "decision", class_title: "Decision", addressee: ["someone"], state: "middle",
    opened_by: "someone", opened_origin: { role: "planner", harness: "claude" },
    body: JSON.stringify({ question: "Which store?", summary: "A sample reason.", options: [{ id: "a", label: "A", cost: "low" }, { id: "b", label: "B", cost: "high" }], recommended: "a", details: "Sample details." }),
    opened_at: "2026-01-01T00:00:00Z", seat: { machine: "home", session: "sample" }, notes: 1, last_note_by: "someone", last_note_at: "2026-01-01T00:00:00Z" },
  { id: "req_external", item: SAMPLE.id, item_title: SAMPLE.title, class: "approval", class_title: "Approval", addressee: ["another"], state: "middle",
    opened_by: "someone",
    body: JSON.stringify({ question: "Approve the sample pull request?", summary: "Voted on outside satelle.", details: "Sample details.", link: "https://example.test/pr/1", command: "echo sample" }),
    opened_at: "2026-01-01T00:00:00Z", seat: { machine: "home", session: "sample" } },
  { id: "req_answered", item: SAMPLE.id, item_title: SAMPLE.title, class: "decision", addressee: ["someone"], state: "middle", status: ANSWERED,
    body: "A **sample** request.", opened_at: "2026-01-01T00:00:00Z", answered_at: "2026-01-01T00:00:00Z", answered_by: "someone", answer_option: "a",
    seat: { machine: "home", session: "sample" } },
];

const SAMPLE_LEDGER = [
  { kind: "item.transitioned", payload: { from: "first", to: "middle" } },
  { kind: "performer.run", payload: { state: "middle", binding: "planner", model: "m", duration_ms: 61000 } },
  { kind: "gate.run", payload: { transition: "middle->last", gate: "b", attempt: "r1", binding: "reviewer", model: "m", result: "reject", notes: "not yet", duration_ms: 4000 } },
  { kind: "gate.run", payload: { transition: "middle->last", gate: "a", attempt: "r2", result: "accept", notes: "fine", duration_ms: 40 } },
  { kind: "gate.run", payload: { transition: "middle->last", gate: "b", attempt: "r2", binding: "reviewer", model: "m", result: "error", notes: "why", duration_ms: 5000 } },
];

export default class Satelle extends View {
  init(_props, cx) {
    const watch = props()?.watch;
    this.watcher = watch ? [].concat(watch) : null;
    if (this.watcher) {
      if (checking()) return;
      this.detect(cx);
      cx.timer.every(5000, (cx) => this.detect(cx));
      return;
    }
    this.stories = []; this.phases = []; this.phaseOf = {};
    this.open = null; this.details = {}; this.events = {};
    this.sections = {}; this.routes = {}; this.ledgers = {}; this.children = {}; this.step = {}; this.gateOpen = {};
    this.mineRows = []; this.everyoneRows = []; this.waitingCount = null; this.itemState = {}; this.requestNotes = {};
    this.refusals = {}; this.noteRefusals = {}; this.noteInputs = {}; this.commentInputs = {}; this.answering = {}; this.banner = null;
    this.loadedVersion = {}; this.reworded = {}; this.waiters = {}; this.mark = null;
    this.handle = cx.focus_handle();
    this.input = InputState.new({ placeholder: "Filter: id, title, status, tag" });
    this.input.on("change", (_e, cx) => this.setFilter(this.input.value(), cx));
    this.typed(this.input);
    this.reqInput = InputState.new({ placeholder: "Filter: request id, story id, title, class, question" });
    this.reqInput.on("change", (_e, cx) => this.setReqFilter(this.reqInput.value(), cx));
    this.typed(this.reqInput);
    this.enterSpace(spaceId());
    if (checking()) {
      this.requestsContext = key(); this.mineRows = [SAMPLE_REQUESTS[0], SAMPLE_REQUESTS[2]]; this.everyoneRows = SAMPLE_REQUESTS; this.keepNoteInputs(SAMPLE_REQUESTS); this.waitingCount = 1;
      this.requestsAt = new Date(0); this.requestsTook = 0; this.selected = this.expanded = SAMPLE_REQUESTS[0].id;
      this.context = key(); this.version = SAMPLE_VERSION; this.sync = { context: this.context, value: SAMPLE_SYNC }; this.stories = [SAMPLE];
      if (board()) { this.phases = [SAMPLE_PHASE]; this.phaseOf = { [SAMPLE.id]: SAMPLE_PHASE }; }
      this.open = SAMPLE.id; this.details[SAMPLE.id] = { ...SAMPLE, attachments: [{ name: "sample.md", media_type: "text/markdown" }] }; this.events[SAMPLE.id] = SAMPLE_LEDGER;
      this.routes[SAMPLE.id] = SAMPLE_ROUTE; this.ledgers[SAMPLE.id] = readLedger(SAMPLE_LEDGER); this.gateOpen[SAMPLE.id + ":middle>last:b"] = true;
      return;
    }
    if (props()?.story) this.open = props().story;
    this.refresh(cx);
    cx.timer.every(20000, (cx) => this.tick(cx));
    this.refreshRequests(cx);
    cx.timer.every(REQUESTS_EVERY, (cx) => this.refreshRequests(cx));
  }

  typed(state) {
    state.on("focus", (_e, cx) => { this.typing = true; cx.notify(); });
    state.on("blur", (_e, cx) => { this.typing = false; cx.notify(); });
  }

  detect(cx) {
    const { cwd, on } = location(), context = key();
    if (context === this.context || this.detecting) return;
    this.detecting = true;
    cx.spawn(async (cx) => {
      let found = false;
      try { found = Boolean(await projectOf({ cwd, on })); } catch {}
      found = found || shared("shown:" + spaceId()) === "on";
      this.detecting = false; this.context = context;
      if (found !== this.found) { this.found = found; for (const id of this.watcher) run(found ? "layout.show" : "layout.hide", { id }); }
      if (key() !== context) this.detect(cx);
    });
  }

  refresh(cx) {
    if (this.loading) { this.again = true; return; }
    const focus = location(), context = key(), onlyOpen = fetchesOpen(this.mode), mine = this.mine;
    this.context = context; this.loadedOpen = onlyOpen; this.loadedMine = mine;
    this.loadVersion(focus.cwd, focus.on, cx);
    this.loading = true;
    cx.spawn(async (cx) => {
      try {
        const where = await projectOf(focus);
        if (!where) {
          if (key() === context) {
            this.sync = null;
            this.error = focus.cwd ? NOT_PROJECT : "No folder"; this.stories = []; this.phases = []; this.phaseOf = {};
            this.cwd = null; this.on = null; this.watching = null; this.watchedFor = null;
          }
          return;
        }
        const { cwd, on } = where;
        this.loadSync(cwd, on, context, cx);
        const r = await exec("satelle", ["story", board() ? "board" : "list", "--json", ...boardFlags(onlyOpen, mine)], { cwd, on });
        if (r.code !== 0) throw new Error(refusalOf(r));
        const out = JSON.parse(r.stdout || "[]") ?? [];
        if (key() !== context) return;
        if (board()) this.showBoard(out); else { this.stories = out; this.mark = null; }
        this.cwd = cwd; this.on = on; this.error = null;
        if (board() && this.mark) { this.watching = null; this.watchedFor = null; this.waitBoard(context, cx); }
        else this.watch(cwd, on, cx);
        if (this.open) this.loadDetail(this.open, cx);
      } catch (e) {
        if (key() === context) { this.error = String(e.message ?? e); this.stories = []; this.phases = []; this.phaseOf = {}; }
      } finally {
        this.loading = false; cx.notify();
        if (this.again || key() !== context) { this.again = false; this.refresh(cx); }
      }
    });
  }

  tick(cx) {
    if (board() && this.waiters[key()]) {
      const focus = location(); this.loadVersion(focus.cwd, focus.on, cx);
      if (this.cwd) this.loadSync(this.cwd, this.on, key(), cx);
      cx.notify(); return;
    }
    this.refresh(cx);
  }

  showBoard(out) {
    const columns = out.columns ?? [], phaseOf = {};
    this.stories = columns.flatMap((c) => (c.stories ?? []).map((s) => { phaseOf[s.id] = c.name; return s; }));
    this.phases = columns.map((c) => c.name); this.phaseOf = phaseOf;
    this.mark = typeof out.mark === "string" && out.mark ? out.mark : null;
  }

  loadVersion(cwd, on, cx) {
    cx.spawn(async (cx) => {
      let version = null;
      try {
        const r = await exec("satelle", ["version"], cwd ? { cwd, on } : { on });
        const line = r.code === 0 ? (r.stdout ?? "").trim().split("\n")[0].trim() : "";
        version = line || null;
      } catch {}
      this.version = version; cx.notify();
    });
  }

  loadSync(cwd, on, context, cx) {
    cx.spawn(async (cx) => {
      let value = null;
      try {
        const r = await exec("satelle", ["status", "--json"], { cwd, on });
        if (r.code === 0) value = JSON.parse(r.stdout || "{}")?.sync ?? null;
      } catch {}
      if (key() !== context) return;
      this.sync = { context, value }; cx.notify();
    });
  }

  watch(cwd, on, cx) {
    if (on || this.watchedFor === cwd) return;
    this.watchedFor = cwd;
    cx.spawn(async (cx) => {
      try {
        const r = await exec("satelle", ["runtime", "path"], { cwd });
        if (r.code !== 0) throw new Error(r.stderr);
        const dir = r.stdout.trim() + "/ledger";
        if (this.watching === dir) return;
        this.watching = dir;
        while (this.watching === dir) {
          await watchFolder(dir);
          if (this.watching === dir) this.refresh(cx);
        }
      } catch { this.watching = null; this.watchedFor = null; }
    });
  }

  waitBoard(context, cx) {
    if (this.waiters[context] || !this.mark || !this.cwd) return;
    const want = { onlyOpen: this.loadedOpen, mine: this.loadedMine }, since = this.mark, cwd = this.cwd, on = this.on;
    this.waiters[context] = want;
    cx.spawn(async (cx) => {
      let out = null;
      try {
        const r = await exec("satelle", ["story", "board", "--json", ...boardFlags(want.onlyOpen, want.mine), "--wait", since], { cwd, on });
        const v = r.code === 0 ? JSON.parse(r.stdout || "null") : null;
        if (v && typeof v.mark === "string" && v.mark) out = v;
      } catch {}
      delete this.waiters[context];
      if (!out || key() !== context) return;
      if (want.onlyOpen === this.loadedOpen && want.mine === this.loadedMine && !this.loading) {
        this.showBoard(out);
        if (this.open) this.loadDetail(this.open, cx);
        cx.notify();
      }
      this.waitBoard(context, cx);
    });
  }

  loadDetail(id, cx) {
    const cwd = this.cwd, on = this.on;
    if (!cwd) return;
    cx.spawn(async (cx) => {
      try {
        const g = await exec("satelle", ["story", "get", id, "--json"], { cwd, on });
        if (g.code === 0) { this.details[id] = JSON.parse(g.stdout); cx.notify(); }
        const r = await exec("satelle", ["story", "route", id, "--json"], { cwd, on });
        if (r.code === 0) { this.routes[id] = JSON.parse(r.stdout); cx.notify(); }
        const l = await exec("satelle", ["ledger", "list", id, "--json"], { cwd, on });
        if (l.code === 0) { const events = JSON.parse(l.stdout || "[]") ?? []; this.events[id] = events; this.ledgers[id] = readLedger(events); cx.notify(); }
        const c = await exec("satelle", ["story", "list", "--json", "--parent", id], { cwd, on });
        if (c.code === 0) { this.children[id] = JSON.parse(c.stdout || "[]") ?? []; cx.notify(); }
      } catch {}
    });
  }

  refreshRequests(cx) {
    if (this.loadingRequests) { this.againRequests = true; return; }
    const focus = location(), context = key(), started = Date.now();
    if (context !== this.requestsContext) { this.itemState = {}; this.requestNotes = {}; this.loadedVersion = {}; this.reworded = {}; this.banner = null; this.selected = null; this.expanded = null; }
    this.requestsContext = context;
    this.loadingRequests = true;
    cx.spawn(async (cx) => {
      try {
        const where = await projectOf(focus);
        if (key() === context) this.where = where;
        if (!where) { if (key() === context) { this.mineRows = []; this.everyoneRows = []; this.keepNoteInputs([]); this.waitingCount = null; this.mineError = this.everyoneError = focus.cwd ? NOT_PROJECT : "No folder"; } return; }
        const { cwd, on } = where;
        const m = await exec("satelle", [...REQ_LIST, "--mine"], { cwd, on });
        const r = await exec("satelle", REQ_LIST, { cwd, on });
        if (key() !== context) return;
        const read = (res) => { if (res.code !== 0) throw new Error(refusalOf(res)); return rowsOf(res.stdout); };
        const take = (res) => { try { return { rows: read(res), error: null }; } catch (e) { return { rows: [], error: String(e.message ?? e) }; } };
        const mine = take(m), everyone = take(r), now = Date.now();
        this.mineRows = mine.rows; this.mineError = mine.error; this.waitingCount = mine.error ? null : mine.rows.filter((r) => !settledStatus(r)).length;
        this.everyoneRows = everyone.rows; this.everyoneError = everyone.error;
        const all = [...new Map([...mine.rows, ...everyone.rows].map((row) => [row.id, row])).values()];
        this.keepNoteInputs(all); this.noteVersions(all); this.keepSelection();
        if (!mine.error || !everyone.error) { this.requestsAt = new Date(); this.requestsTook = Date.now() - started; }
        for (const item of new Set(all.filter((row) => answeredLongAgo(row, now)).map((row) => row.item))) {
          const g = await exec("satelle", ["story", "get", item, "--json"], { cwd, on });
          try { if (g.code === 0) this.itemState[item] = JSON.parse(g.stdout).status; } catch {}
        }
        for (const row of all) if (this.sections[row.id + ":notes"]) await this.readNotes(row.id, cwd, on);
      } catch (e) {
        if (key() === context) { this.mineRows = []; this.everyoneRows = []; this.keepNoteInputs([]); this.waitingCount = null; this.mineError = this.everyoneError = String(e.message ?? e); }
      } finally {
        this.loadingRequests = false; cx.notify();
        if (this.againRequests || key() !== context) { this.againRequests = false; this.refreshRequests(cx); }
      }
    });
  }

  requestModel(asked = this.asked) { return listModel(this.mineRows, this.everyoneRows, asked, this.reqScope, filterWords(this.reqFilter)); }

  viewRows() { const { open, settled } = this.requestModel(); return [...open, ...settled]; }

  keepSelection() {
    const ids = this.viewRows().map((row) => row.id);
    if (!ids.includes(this.expanded)) this.expanded = null;
    if (!ids.includes(this.selected)) this.selected = ids[0] ?? null;
  }

  toggleRow(id, cx) {
    this.selected = id; this.expanded = this.expanded === id ? null : id; cx.notify();
  }

  approvalsKey(k, cx) {
    const ids = this.viewRows().map((row) => row.id), at = ids.indexOf(this.selected);
    if (k === "j" || k === "down") this.selected = ids[at < 0 ? 0 : Math.min(at + 1, ids.length - 1)] ?? null;
    else if (k === "k" || k === "up") this.selected = ids[at < 0 ? 0 : Math.max(at - 1, 0)] ?? null;
    else if (k === "right") { if (at >= 0) this.expanded = this.selected; }
    else if (k === "space") { if (at >= 0) this.expanded = this.expanded === this.selected ? null : this.selected; }
    else if (k === "left") this.expanded = null;
    else if (k === "e") this.setAsked(this.asked === ASKED_MINE ? ASKED_EVERYONE : ASKED_MINE, cx);
    else return false;
    return true;
  }

  setBanner(text) { this.banner = clock(new Date()) + " " + text; }

  async readNotes(id, cwd, on) {
    try {
      const r = await exec("satelle", [...REQ_GET, id, REQ_GET_JSON], { cwd, on });
      if (r.code !== 0) { this.requestNotes[id] = { refusal: refusalOf(r) }; return; }
      let got = null;
      try { got = JSON.parse(r.stdout); } catch {}
      this.requestNotes[id] = got && Array.isArray(got.notes) ? { notes: got.notes } : { text: r.stdout };
    } catch (e) { this.requestNotes[id] = { refusal: String(e.message ?? e) }; }
  }

  loadNotes(id, cx) {
    if (!this.where) return;
    const { cwd, on } = this.where;
    cx.spawn(async (cx) => { await this.readNotes(id, cwd, on); cx.notify(); });
  }

  asPerson(args, cx, done) {
    if (!this.where) return false;
    const { cwd, on } = this.where;
    cx.spawn(async (cx) => {
      let r;
      try { r = await exec("env", [...NO_SESSION, "satelle", ...args], { cwd, on }); }
      catch (e) { r = { code: 1, stdout: "", stderr: String(e.message ?? e) }; }
      done(r);
      cx.notify();
      this.refreshRequests(cx);
    });
    return true;
  }

  answer(row, option, cx) {
    const id = row.id;
    if (this.answering[id]) return;
    const seen = typeof row.body_version === "number" ? [ANSWER_VERSION_FLAG, String(row.body_version)] : [];
    const box = this.commentInputs[id], comment = box ? box.value().trim() : "";
    const why = comment ? [ANSWER_COMMENT_FLAG, comment] : [];
    this.answering[id] = this.asPerson([...REQ_ANSWER, id, ANSWER_OPTION_FLAG, option, ...seen, ...why], cx, (r) => {
      this.answering[id] = false;
      if (r.code === 0) { if (box && this.commentInputs[id] === box) box.set_value(""); this.setBanner(firstLine(r.stdout) || "answered " + id + ": " + option); delete this.refusals[id]; }
      else this.refusals[id] = { option, text: refusalOf(r), version: typeof row.body_version === "number" ? row.body_version : null };
    });
    cx.notify();
  }

  keepNoteInputs(rows) {
    const ids = new Set(rows.map((row) => row.id));
    for (const [boxes, placeholder] of [[this.noteInputs, "Add a note"], [this.commentInputs, "Comment on your answer (optional)"]]) {
      for (const id of ids) if (!boxes[id]) { boxes[id] = InputState.new({ placeholder }); this.typed(boxes[id]); }
      for (const id of Object.keys(boxes)) if (!ids.has(id)) { boxes[id].release?.(); delete boxes[id]; }
    }
  }

  noteVersions(rows) {
    const ids = new Set(rows.map((row) => row.id));
    for (const row of rows) {
      const id = row.id, v = row.body_version;
      if (typeof v !== "number") continue;
      if (typeof this.loadedVersion[id] !== "number") { this.loadedVersion[id] = v; continue; }
      if (v > this.loadedVersion[id]) this.reworded[id] = { from: this.loadedVersion[id], to: v };
    }
    for (const id of Object.keys(this.loadedVersion)) if (!ids.has(id)) delete this.loadedVersion[id];
    for (const id of Object.keys(this.reworded)) if (!ids.has(id)) delete this.reworded[id];
  }

  noteInput(id) {
    return this.noteInputs[id];
  }

  note(row, cx) {
    const id = row.id, box = this.noteInput(id), text = box.value().trim();
    if (!text || this.noting?.[id]) return;
    (this.noting ??= {})[id] = this.asPerson([...REQ_NOTE, id, NOTE_TEXT_FLAG, text, PERSON_NOTE_FLAG], cx, (r) => {
      this.noting[id] = false;
      if (r.code === 0) { if (this.noteInputs[id] === box) box.set_value(""); delete this.noteRefusals[id]; this.setBanner(firstLine(r.stdout) || "noted " + id); }
      else this.noteRefusals[id] = refusalOf(r);
    });
  }

  setTab(tab, cx) {
    this.tab = tab; setShared("tab:" + this.space, tab);
    if (tab === APPROVALS) this.refreshRequests(cx);
    cx.notify();
  }

  setAsked(asked, cx) {
    this.asked = asked; setShared("asked:" + this.space, asked);
    this.keepSelection();
    cx.notify();
  }

  setReqScope(scope, cx) {
    this.reqScope = scope; setShared("reqscope:" + this.space, scope);
    this.keepSelection();
    cx.notify();
  }

  stored(id) {
    const mode = shared("mode:" + id), view = shared("view:" + id), tab = shared("tab:" + id), asked = shared("asked:" + id), reqScope = shared("reqscope:" + id);
    return { mode: STORY_MODES.includes(mode) ? mode : "active", filter: shared("filter:" + id) ?? "", view: VIEWS.includes(view) ? view : GROUPED, mine: shared("mine:" + id) === "on", showEmpty: shared("empty:" + id) === "on", byRepo: shared("byrepo:" + id) === "on", folded: foldedOf(shared("folded:" + id)),
      tab: TABS.includes(tab) ? tab : STORIES, asked: ASKED.includes(asked) ? asked : ASKED_MINE,
      reqScope: REQ_SCOPES.includes(reqScope) ? reqScope : "active", reqFilter: shared("reqfilter:" + id) ?? "" };
  }

  enterSpace(id) {
    this.space = id; this.open = null; this.selected = null; this.expanded = null;
    Object.assign(this, this.stored(id));
    this.input.set_value(this.filter);
    this.reqInput.set_value(this.reqFilter);
  }

  pull() {
    const now = this.stored(this.space);
    if (now.mode === this.mode && now.mine === this.mine && now.showEmpty === this.showEmpty && now.byRepo === this.byRepo && now.filter === this.filter && now.view === this.view && foldKey(now.folded) === foldKey(this.folded)
      && now.tab === this.tab && now.asked === this.asked && now.reqScope === this.reqScope && now.reqFilter === this.reqFilter) return false;
    Object.assign(this, now);
    if (!this.typing && this.input.value() !== this.filter) this.input.set_value(this.filter);
    if (!this.typing && this.reqInput.value() !== this.reqFilter) this.reqInput.set_value(this.reqFilter);
    return true;
  }

  setMode(mode, cx) {
    this.mode = mode; setShared("mode:" + this.space, mode);
    if (fetchesOpen(mode) !== this.loadedOpen) this.refresh(cx);
    cx.notify();
  }

  setMine(on, cx) {
    this.mine = on; setShared("mine:" + this.space, on ? "on" : "off");
    if (on !== this.loadedMine) this.refresh(cx);
    cx.notify();
  }

  setShowEmpty(on, cx) {
    this.showEmpty = on; setShared("empty:" + this.space, on ? "on" : "off");
    cx.notify();
  }

  setByRepo(on, cx) {
    this.byRepo = on; setShared("byrepo:" + this.space, on ? "on" : "off");
    cx.notify();
  }

  setFilter(value, cx) {
    this.filter = value; setShared("filter:" + this.space, value);
    cx.notify();
  }

  setReqFilter(value, cx) {
    this.reqFilter = value; setShared("reqfilter:" + this.space, value);
    this.keepSelection();
    cx.notify();
  }

  setView(view, cx) {
    this.view = view; setShared("view:" + this.space, view);
    cx.notify();
  }

  toggleGroup(name, cx) {
    const folded = new Set(this.folded);
    if (folded.has(name)) folded.delete(name); else folded.add(name);
    this.folded = folded; setShared("folded:" + this.space, foldKey(folded));
    cx.notify();
  }

  openStory(id, cx) {
    this.open = id; this.loadDetail(id, cx); cx.notify();
  }

  closeStory(cx) {
    this.open = null; cx.notify();
  }

  words() { return filterWords(this.filter); }

  shown(s) {
    if (this.mode === "all") return true;
    if (s.unresolved) return false;
    if (this.mode === "open") return !s.terminal;
    return !s.terminal && (!s.start || (s.working ?? []).length > 0);
  }

  matches(s, words) {
    if (!words.length) return true;
    const text = [s.id, s.title, s.status, "repo:" + repoOf(s), s.parent && "parent:" + s.parent, s.category && "category:" + s.category, s.workflow && "workflow:" + s.workflow,
      ...(s.assignees ?? []).map((a) => "assignee:" + a), ...(s.tags ?? [])].filter(Boolean).join(" ").toLowerCase();
    return words.every((w) => text.includes(w));
  }

  visible() {
    const words = this.words();
    return this.stories.filter((s) => this.shown(s) && this.matches(s, words));
  }

  grouped() { return board() && this.view === GROUPED; }

  tree(rows) {
    const ids = new Set(rows.map((s) => s.id)), kids = {}, placed = new Set();
    for (const s of rows) if (s.parent && s.parent !== s.id && ids.has(s.parent)) (kids[s.parent] ??= []).push(s);
    const place = (s) => {
      placed.add(s.id);
      const node = { s, kids: [] };
      for (const c of kids[s.id] ?? []) if (!placed.has(c.id)) node.kids.push(place(c));
      return node;
    };
    const roots = [];
    for (const s of rows) if (!placed.has(s.id) && !(s.parent && ids.has(s.parent) && s.parent !== s.id)) roots.push(place(s));
    for (const s of rows) if (!placed.has(s.id)) roots.push(place(s));
    return roots;
  }

  statusColor(s, t) {
    if (s.park) return t.blocked;
    if (s.terminal) return t.done;
    if (s.start) return t.muted;
    return (s.working ?? []).length ? t.ansi2 : t.working;
  }

  progress(s, t) {
    const route = this.routes[s.id];
    if (!route) return div().text_color(t.dim).child("Loading progress…");
    const history = this.ledgers[s.id];
    const path = mainPath(route), at = path.indexOf(route.status), live = (s.working ?? []).length > 0;
    const now = live ? t.ansi2 : t.working;
    const names = at < 0 ? [...path, route.status] : path;
    const picked = names.includes(this.step[s.id]) ? this.step[s.id] : route.status;
    const past = (name, i) => name !== route.status && (history ? history.visited.has(name) : at >= 0 && i < at);
    const steps = names.map((name, i) => {
      const current = name === route.status, done = past(name, i), on = name === picked, rej = history?.rejected[name] ?? 0;
      return h_flex().gap(3).id("step-" + s.id + "-" + name).px(6).py(1).rounded(4).border_1().text_size(11).cursor_pointer()
        .border_color(current ? now : on ? t.foreground : t.border)
        .text_color(current ? now : done ? t.muted : t.dim)
        .when(current, (e) => e.font_semibold())
        .when(on, (e) => e.bg(t.selected))
        .hover((st) => st.bg(t.hover))
        .on_click((_e, cx) => { this.step[s.id] = name; cx.notify(); })
        .child(div().child(done ? "✓ " + name : name))
        .when(rej > 0, (e) => e.child(div().text_color(t.ansi1).child("(" + rej + ")")));
    });
    const exits = (route.transitions ?? []).filter((tr) => tr.from.includes(picked) && (tr.gates ?? []).length);
    const mark = { accept: ["✓", t.ansi2], reject: ["✕", t.ansi1], error: ["!", t.blocked] };
    const performer = history?.performers[picked];
    return v_flex().gap(6)
      .child(h_flex().flex_wrap().gap(4).children(steps))
      .when(Boolean(performer), (e) => e.child(h_flex().flex_wrap().gap(6).text_size(11).text_color(t.dim)
        .child(div().child("performed by"))
        .child(div().text_color(t.muted).child([performer.binding, performer.model, took(performer.duration_ms)].filter(Boolean).join(" · ")))))
      .when(!exits.length, (e) => e.child(div().text_size(11).text_color(t.dim).child("No gates leave " + picked)))
      .children(exits.map((tr) => v_flex().gap(2)
        .child(div().text_size(11).text_color(t.dim).child(picked + " → " + tr.to))
        .children(tr.gates.map((g) => {
          const [glyph, color] = mark[g.result] ?? ["○", t.dim];
          const runs = history?.runs[picked + "->" + tr.to + " " + g.gate] ?? [], last = g.result ? runs[runs.length - 1] : null;
          const rej = runs.filter((r) => r.result === "reject").length;
          const k = s.id + ":" + picked + ">" + tr.to + ":" + g.gate, open = Boolean(this.gateOpen[k]);
          const notes = last?.notes ?? g.notes ?? "", failed = Boolean(g.result) && g.result !== "accept";
          const who = last ? [last.binding ?? "check", last.binding && last.model && !last.binding.includes(last.model) ? last.model : null, took(last.duration_ms), runs.length > 1 ? "run " + runs.length : null].filter(Boolean).join(" · ") : "";
          const shown = open ? notes : failed ? (notes.length > 240 ? notes.slice(0, 240) + "…" : notes) : "";
          return v_flex()
            .child(h_flex().id("gate-" + k).gap(6).rounded(4).when(Boolean(notes), (e) => e.cursor_pointer().hover((st) => st.bg(t.hover)))
              .on_click((_e, cx) => { if (notes) { this.gateOpen[k] = !open; cx.notify(); } })
              .child(div().w(12).flex_none().text_color(color).child(glyph))
              .child(div().flex_none().text_color(g.result ? t.foreground : t.muted).child(g.gate))
              .when(rej > 0, (e) => e.child(div().flex_none().text_color(t.ansi1).child("(" + rej + ")")))
              .when(failed, (e) => e.child(div().flex_none().text_size(11).text_color(color).child(g.result)))
              .when(Boolean(who), (e) => e.child(div().flex_1().min_w(0).truncate().text_size(11).text_color(t.dim).child(who))))
            .when(Boolean(shown), (e) => e.child(div().pl(18).pb(2).text_size(11).text_color(t.muted).child(shown)));
        }))));
  }

  section(s, name, title, open, t, body, opened) {
    const k = s.id + ":" + name, shown = this.sections[k] ?? open;
    return v_flex().gap(4)
      .child(h_flex().id("sec-" + k).gap(6).cursor_pointer().text_size(11).text_color(t.muted).hover((st) => st.text_color(t.foreground))
        .on_click((_e, cx) => { this.sections[k] = !shown; if (!shown && opened) opened(cx); cx.notify(); })
        .child(div().w(10).child(shown ? "▾" : "▸")).child(div().font_semibold().child(title)))
      .when(shown, (e) => e.child(div().pl(16).child(body())));
  }

  detailView(id, t) {
    const s = { id, ...(this.stories.find((r) => r.id === id) ?? {}), ...(this.details[id] ?? {}) };
    const criteria = s.criteria ?? [], kids = newest(this.children[id] ?? []);
    const names = [...new Map((s.attachments ?? []).map((a) => [a.name, a])).values()];
    const events = (this.events[id] ?? []).slice(-RECENT_EVENTS).reverse(), color = this.statusColor(s, t);
    let root = v_flex().id("satelle-detail").absolute().inset_0().bg(t.background)
      .on_mouse_down("left", (_e, cx) => cx.stop_propagation())
      .child(h_flex().flex_none().px(10).py(8).gap(8).items_start().border_b(1).border_color(t.border)
        .child(div().id("detail-back").flex_none().px(6).py(1).rounded(5).text_size(11).text_color(t.muted).cursor_pointer()
          .hover((st) => st.bg(t.hover).text_color(t.foreground))
          .on_click((_e, cx) => { cx.stop_propagation(); this.closeStory(cx); }).child("← Back"))
        .child(div().flex_1().min_w(0).font_semibold().child(s.title ?? id))
        .child(this.badge("detail-state", s.status ?? "", color)))
      .child(div().flex_1().min_h(0).relative()
        .child(v_flex().id("satelle-detail-body").absolute().inset_0().overflow_y_scroll().px(12).py(10).gap(10)
          .child(h_flex().flex_wrap().gap(4).items_center().text_size(10)
            .child(div().pr(4).child(this.idLink("detail-id", id, t)))
            .children(this.chips(s, t, true)))
          .child(this.section(s, "progress", "Progress", true, t, () => this.progress(s, t)))
          .child(this.section(s, "criteria", "Criteria (" + criteria.length + ")", true, t, () =>
            v_flex().gap(4).children(criteria.length ? criteria.map((c, i) =>
              h_flex().items_start().gap(6).child(div().w(18).flex_none().text_color(t.dim).child(String(i + 1) + "."))
                .child(div().flex_1().min_w(0).child(c))) : [div().text_color(t.dim).child("None")])))
          .child(this.section(s, "body", "Description", true, t, () =>
            s.body ? TextView.markdown("body-" + id, s.body).selectable(true) : div().text_color(t.dim).child("None")))
          .child(this.section(s, "attachments", "Attachments (" + names.length + ")", true, t, () =>
            v_flex().gap(2).children(names.length ? names.map((a) => h_flex().id("attachment-" + id + "-" + a.name).gap(6)
              .child(div().flex_none().child(a.name))
              .child(div().min_w(0).truncate().text_size(11).text_color(t.dim).child(a.media_type ?? ""))) : [div().text_color(t.dim).child("None")])))
          .child(this.section(s, "events", "Recent events", true, t, () =>
            v_flex().gap(2).children(events.length ? events.map((e, i) => h_flex().id("event-" + id + "-" + i).gap(6).text_size(11)
              .when(Boolean(e.at), (r) => r.child(div().flex_none().text_color(t.dim).child(when(e.at))))
              .child(div().flex_none().text_color(t.foreground).child(e.kind ?? ""))
              .when(Boolean(e.actor), (r) => r.child(div().flex_none().text_color(t.muted).child(e.actor)))
              .child(div().flex_1().min_w(0).truncate().text_color(t.dim).child(summary(e)))) : [div().text_color(t.dim).child("None")])))
          .when(kids.length > 0, (e) => e.child(this.kidsSection(s, kids, t))))
        .child(Scrollbar.vertical("satelle-detail-body").absolute().inset_0()));
    if (typeof root.occlude === "function") root = root.occlude();
    return root;
  }

  kidsSection(s, kids, t) {
    return this.section(s, "children", "Children (" + kids.length + ")", true, t, () =>
      v_flex().id("kids-" + s.id).gap(4).children(kids.map((c) => {
        const color = this.statusColor(c, t);
        return h_flex().id("kid-" + s.id + "-" + c.id).items_center().gap(6)
          .child(div().flex_1().min_w(0).truncate().child(c.title))
          .child(div().px(5).flex_none().rounded(3).text_size(10).bg(t.ansi2 + "22").text_color(t.ansi2).child("repo:" + repoOf(c)))
          .child(div().px(5).py(1).flex_none().rounded(4).border_1().border_color(color).text_size(10).text_color(color).child(c.status))
          .child(div().flex_none().text_size(10).text_color(t.dim).child(c.id));
      })));
  }

  chips(s, t, root) {
    const working = s.working ?? [];
    const pick = (el, token) => el.id("chip-" + s.id + "-" + token).cursor_pointer().hover((st) => st.opacity(0.75))
      .on_mouse_down("left", (_e, cx) => cx.stop_propagation())
      .on_click((_e, cx) => {
        cx.stop_propagation();
        const words = this.filter.split(/\s+/).filter(Boolean), had = words.some((w) => w.toLowerCase() === token.toLowerCase());
        const next = (had ? words.filter((w) => w.toLowerCase() !== token.toLowerCase()) : [...words, token]).join(" ");
        this.input.set_value(next); this.setFilter(next, cx);
      });
    const kv = (k, v, color, extra) => pick(this.chip(k, v, color, extra), k + ":" + v);
    const out = [kv("repo", repoOf(s), t.ansi2)];
    if (root && s.parent) out.push(kv("parent", s.parent, t.muted));
    if (s.category) out.push(kv("category", s.category, t.ansi3));
    if (s.workflow) out.push(kv("workflow", s.workflow, t.ansi4));
    for (const a of s.assignees ?? []) out.push(kv("assignee", a, t.ansi5, working.includes(a) ? "working" : null));
    for (const tag of s.tags ?? []) {
      const i = tag.indexOf(":");
      out.push(i > 0 ? kv(tag.slice(0, i), tag.slice(i + 1), t.ansi6) : pick(div().px(5).rounded(3).bg(t.raised).text_color(t.muted), tag).child(tag));
    }
    return out;
  }

  copy(id, cx) {
    cx.write_to_clipboard(id); this.copied = id; cx.notify();
    cx.timer.after(1500, (cx) => { if (this.copied === id) { this.copied = null; cx.notify(); } });
  }

  chip(k, v, color, extra) {
    return h_flex().px(5).rounded(3).bg(color + "22").text_color(color)
      .child(div().font_semibold().child(k)).child(div().opacity(0.55).child(":")).child(div().child(v))
      .when(Boolean(extra), (e) => e.child(div().opacity(0.55).px(3).child("·")).child(div().font_semibold().child(extra)));
  }

  badge(elId, text, color) {
    return div().id(elId).px(5).py(1).flex_none().rounded(4).border_1().border_color(color).text_size(10).text_color(color).child(text);
  }

  idLink(elId, story, t) {
    const done = this.copied === story;
    return div().id(elId).flex_none().py(1).text_size(10).cursor_pointer().text_color(done ? t.ansi2 : t.dim)
      .hover((st) => (typeof st.underline === "function" ? st.underline() : st).text_color(t.foreground))
      .on_mouse_down("left", (_e, cx) => cx.stop_propagation())
      .on_click((_e, cx) => { cx.stop_propagation(); this.copy(story, cx); })
      .child(done ? "copied" : story);
  }

  row(s, t, kids, root, group) {
    const color = this.statusColor(s, t), busy = (s.working ?? []).length > 0, phase = group === undefined ? this.phaseOf[s.id] : null;
    return v_flex().flex_none().rounded(7)
      .child(h_flex().id("story-" + s.id).flex_none().px(8).py(6).gap(8).items_start().rounded(7).cursor_pointer()
        .hover((st) => st.bg(t.hover)).on_click((_e, cx) => this.openStory(s.id, cx))
        .child(v_flex().flex_1().min_w(0).gap(4)
          .child(h_flex().items_start().gap(8)
            .child(div().flex_1().min_w(0).child(s.title))
            .when(busy, (e) => e.child(div().mt(6).size(6).flex_none().rounded(3).bg(t.ansi2).loop("opacity", { from: 0.35, to: 1, period: 1200 })))
            .when(Boolean(phase), (e) => e.child(div().id("row-phase-" + s.id).py(1).flex_none().text_size(10).text_color(t.muted).child(phase)))
            .when(group === undefined || s.status !== group, (e) => e.child(this.badge("state-" + s.id, s.status, color))))
          .child(h_flex().flex_wrap().gap(4).text_size(10).children(this.chips(s, t, root))))
        .child(this.idLink("id-" + s.id, s.id, t)))
      .when(kids.length > 0, (e) => e.child(v_flex().id("children-" + s.id).ml(7).pl(9).border_l(1).border_color(t.border).gap(2).children(kids)));
  }

  pill(id, on, t) {
    return h_flex().id(id).flex_none().gap(4).items_center().px(8).py(2).rounded(6).text_size(11).cursor_pointer().border_1()
      .border_color(on ? t.accent : t.border).text_color(on ? t.foreground : t.muted)
      .when(on, (e) => e.bg(t.selected)).hover((st) => st.bg(t.hover));
  }

  modesSwitch(prefix, modes, current, set, t) {
    return h_flex().flex_none().gap(4).children(modes.map((m) => this.pill(prefix + m, current === m, t).on_click((_e, cx) => set(m, cx)).child(m)));
  }

  modeSwitch(t) {
    return this.modesSwitch("mode-", STORY_MODES, this.mode, (m, cx) => this.setMode(m, cx), t);
  }

  mineSwitch(t) {
    return this.pill("mine", this.mine, t).on_click((_e, cx) => this.setMine(!this.mine, cx)).child("mine");
  }

  emptySwitch(t) {
    return this.pill("show-empty", this.showEmpty, t).on_click((_e, cx) => this.setShowEmpty(!this.showEmpty, cx)).child("Show Empty");
  }

  byRepoSwitch(t) {
    return this.pill("by-repo", this.byRepo, t).on_click((_e, cx) => this.setByRepo(!this.byRepo, cx)).child("Group By Repo");
  }

  viewSwitch(t) {
    return h_flex().flex_none().gap(4).children(VIEWS.map((v) => this.pill("view-" + v, this.view === v, t).on_click((_e, cx) => this.setView(v, cx)).child(v)));
  }

  askedSwitch(t, counts) {
    return h_flex().flex_none().gap(4).children(ASKED.map((a) => this.pill("asked-" + a, this.asked === a, t)
      .on_click((_e, cx) => this.setAsked(a, cx))
      .child((a === ASKED_MINE ? "waiting on you" : a) + (typeof counts[a] === "number" ? " (" + counts[a] + ")" : ""))));
  }

  reqScopeSwitch(t) {
    return this.modesSwitch("reqscope-", REQ_SCOPES, this.reqScope, (m, cx) => this.setReqScope(m, cx), t);
  }

  tabs(t) {
    const count = this.waitingCount;
    return h_flex().flex_none().gap(4)
      .child(this.pill("tab-" + STORIES, this.tab === STORIES, t).on_click((_e, cx) => this.setTab(STORIES, cx)).child("Stories"))
      .child(this.pill("tab-" + APPROVALS, this.tab === APPROVALS, t).on_click((_e, cx) => this.setTab(APPROVALS, cx)).child("Approvals")
        .when(typeof count === "number", (e) => e.child(div().id("approvals-count").px(4).rounded(3).text_size(10).text_color(count ? t.accent : t.muted).child(String(count)))));
  }

  control(id, t, tone) {
    return div().id(id).flex_none().px(8).py(1).rounded(5).border_1().border_color(tone ? tone + "55" : t.border).text_size(11).text_color(tone || t.muted).cursor_pointer()
      .hover((st) => st.bg(t.hover).text_color(t.foreground))
      .on_mouse_down("left", (_e, cx) => cx.stop_propagation());
  }

  requestRow(row, t, now) {
    const id = row.id, card = cardOf(row.body), open = this.expanded === id;
    const head = questionOf(row) || (typeof row.item_title === "string" ? row.item_title : "");
    const by = typeof row.opened_by === "string" ? row.opened_by : "";
    const origin = row.opened_origin?.role || row.opened_origin?.harness || "", addressee = addresseeOf(row);
    const raised = [by ? "raised by " + by : null, age(row.opened_at, now) || null].filter(Boolean).join(" · ");
    const status = typeof row.status === "string" ? row.status : "";
    const tone = status === ANSWERED ? t.done : status === WITHDRAWN ? t.muted : t.working;
    const pill = (pid, color, text) => div().id(pid).flex_none().px(5).rounded(3).bg(color + "22").text_color(color).child(text);
    const storyChip = () => this.chip("story", this.copied === row.item ? "copied" : row.item, t.ansi2).id("reqitem-" + id).cursor_pointer()
      .hover((st) => st.opacity(0.75)).on_mouse_down("left", (_e, cx) => cx.stop_propagation())
      .on_click((_e, cx) => { cx.stop_propagation(); this.copy(row.item, cx); });
    return v_flex().id("request-" + id).flex_none().rounded(7).border_1().border_color(open ? t.accent : t.border)
      .child(h_flex().id("reqrow-" + id).flex_none().px(8).py(5).gap(8).items_start().rounded(7).cursor_pointer()
        .when(this.selected === id, (e) => e.bg(t.selected)).hover((st) => st.bg(t.hover))
        .on_click((_e, cx) => this.toggleRow(id, cx))
        .child(div().id("chevron-" + id).w(10).flex_none().text_color(t.muted).child(open ? "▾" : "▸"))
        .child(v_flex().flex_1().min_w(0).gap(4)
          .child(h_flex().id("reqhead-" + id).items_start().gap(8)
            .when(Boolean(head), (e) => e.child(div().id("question-" + id).flex_1().min_w(0).truncate().font_semibold().child(head)))
            .when(Boolean(status), (e) => e.child(this.badge("reqstatus-" + id, status, tone))))
          .child(h_flex().id("reqchips-" + id).flex_wrap().gap(4).text_size(10)
            .when(Boolean(row.item), (e) => e.child(storyChip()))
            .when(Boolean(this.reworded[id]), (e) => e.child(pill("rewordpill-" + id, t.ansi3, "reworded")))
            .when(Boolean(row.class), (e) => e.child(this.chip("class", row.class, t.ansi4).id("classpill-" + id)))
            .when(Boolean(row.state), (e) => e.child(this.chip("state", row.state, t.ansi3).id("reqstate-" + id)))
            .when(Boolean(raised), (e) => e.child(pill("raised-" + id, t.muted, raised)))
            .when(Boolean(by), (e) => e.child(pill("askedby-" + id, t.muted, "asked by " + by)))
            .when(Boolean(origin), (e) => e.child(pill("origin-" + id, t.muted, origin)))
            .when(Boolean(card?.recommended), (e) => e.child(pill("recpill-" + id, t.ansi2, "recommended " + card?.recommended)))
            .when(Boolean(addressee), (e) => e.child(pill("waits-" + id, t.ansi5, "waits on " + addressee)))))
        .child(this.idLink("reqid-" + id, id, t)))
      .when(open, (e) => e.child(div().id("reqcard-" + id).pl(24).pr(8).pb(8).child(this.requestCard(row, t))));
  }

  requestCard(row, t, mode = "select") {
    const id = row.id, card = cardOf(row.body), busy = Boolean(this.answering[id]), settled = settledStatus(row);
    const chosen = settled && row.status !== WITHDRAWN ? row.answer_option : null;
    const raw = typeof row[ROW_LINK] === "string" ? row[ROW_LINK].trim() : "", noOptions = Boolean(card?.noOptions);
    const fields = row[ROW_SHOWN] && typeof row[ROW_SHOWN] === "object" && !Array.isArray(row[ROW_SHOWN]) ? Object.entries(row[ROW_SHOWN]) : [];
    const rowLink = this.linkControl(row, "link", raw, t), bodyLink = noOptions ? this.linkControl(row, "bodylink", card.link, t) : null;
    const act = row.act && typeof row.act === "object" && typeof row.act.script === "string" ? row.act : null;
    const actParams = act?.params && typeof act.params === "object" && !Array.isArray(act.params) ? Object.entries(act.params) : [];
    const reworded = this.reworded[id], refusal = this.refusals[id];
    const staleRefusal = Boolean(refusal) && typeof refusal.version === "number" && typeof row.body_version === "number" && row.body_version > refusal.version;
    const textBody = !card || Boolean(card.text);
    const blocks = optionBlocks(card).filter((b) => !(settled && textBody && (b.id === ACK || b.id === REJECT_ALL)));
    return v_flex().id("cardcol-" + id).gap(6)
      .when(Boolean(reworded), (e) => e.child(div().id("reworded-" + id).text_size(11).text_color(t.ansi3)
        .child("Reworded since this tab loaded it (version " + reworded?.from + " → " + reworded?.to + "): read it again before choosing.")))
      .when(Boolean(card?.question), (e) => e.child(selectableText("cardq-" + id, card.question).font_semibold()))
      .when(Boolean(card?.summary), (e) => e.child(selectableText("reason-" + id, card.summary)))
      .when(settled, (e) => e.child(this.decisionBlock(row, card, t)))
      .when(!card && Boolean(row.body), (e) => e.child(v_flex().id("reqbody-" + id).gap(1).text_color(t.muted)
        .children(String(row.body).split(/\r?\n/).map((line, i) => selectableText("reqline-" + id + "-" + i, line)))))
      .when(fields.length > 0, (e) => e.child(v_flex().id("shown-" + id).gap(1).text_size(11).text_color(t.muted)
        .children(fields.map(([k, v]) => div().child(k + ": " + (typeof v === "string" ? v : JSON.stringify(v)))))))
      .when(Boolean(rowLink), (e) => e.child(rowLink))
      .when(Boolean(bodyLink), (e) => e.child(bodyLink))
      .when(Boolean(card?.command.trim()), (e) => e.child(h_flex().id("command-" + id).gap(6).items_center()
        .child(div().id("cmdtext-" + id).flex_1().min_w(0).text_size(11).child(card.command))
        .child(this.control("copycmd-" + id, t).on_click((_e, cx) => { cx.stop_propagation(); this.copy(card.command, cx); })
          .child(this.copied === card.command ? "copied" : "Copy command"))))
      .when(Boolean(act), (e) => e.child(div().id("act-" + id).text_size(11).child("runs " + act.script)))
      .when(Boolean(act), (e) => e.child(div().id("actparams-" + id).text_size(11).text_color(t.muted)
        .child(actParams.length ? "with " + actParams.map(([k, v]) => k + "=" + (typeof v === "string" ? v : JSON.stringify(v))).join(" · ") + " and the option you press"
          : "with no parameters and the option you press")))
      .when(mode !== "none" && Boolean(this.commentInputs[id]) && blocks.some((b) => !b.display), (e) => e.child(h_flex().id("commentrow-" + id).child(this.inputBox("comment-" + id, this.commentInputs[id], t))))
      .when(blocks.length > 0, (e) => e.child(v_flex().id("options-" + id).gap(6).children(blocks.flatMap((b, i) => {
        const block = this.optionBlock(row, b, busy, t, mode, b.id === chosen);
        return i ? [div().id("optdiv-" + id + "-" + b.id).h(1).bg(t.border), block] : [block];
      }))))
      .when(Boolean(card?.details), (e) => e.child(div().id("details-" + id)
        .child(this.section(row, "details", "Details", false, t, () => selectableText("detailstext-" + id, card.details).text_size(11).text_color(t.muted)))))
      .when(staleRefusal, (e) => e.child(div().id("reworded-refusal-" + id).text_size(11).text_color(t.blocked)
        .child("answer " + refusal?.option + " was refused because the request was reworded to version " + row.body_version
          + " after you read version " + refusal?.version + "; its new wording is above — choose again.")))
      .when(Boolean(this.refusals[id]), (e) => e.child(h_flex().id("refusalrow-" + id).gap(4).text_size(11).text_color(t.blocked)
        .child(div().id("refusedopt-" + id).flex_none().child("answer " + this.refusals[id].option + " refused:"))
        .child(div().id("refusal-" + id).min_w(0).child(this.refusals[id].text))))
      .child(this.notesSection(row, t));
  }

  linkControl(row, kind, raw, t) {
    const id = row.id, link = browserLink(raw);
    if (link) return this.control(kind + "-" + id, t)
      .on_click((_e, cx) => { cx.stop_propagation(); if (typeof cx.open_url === "function") cx.open_url(link); else this.copy(link, cx); })
      .child(this.copied === link ? "copied" : "Open in browser");
    if (!raw) return null;
    return div().id(kind + "-text-" + id).text_size(11).text_color(t.dim).cursor_pointer()
      .on_click((_e, cx) => { cx.stop_propagation(); this.copy(raw, cx); }).child(this.copied === raw ? "copied" : raw);
  }

  decisionBlock(row, card, t) {
    const id = row.id, withdrawn = row.status === WITHDRAWN;
    const b = optionBlocks(card).find((o) => o.id === row.answer_option);
    const line = (lid, parts, color) => {
      const text = parts.filter(Boolean).join(" · ");
      return text ? selectableText(lid, text).text_color(color) : null;
    };
    const lines = withdrawn
      ? [line("decisionopt-" + id, ["withdrawn"], t.foreground),
        line("decisionby-" + id, [row.withdrawn_by ? "by " + row.withdrawn_by : null, row.withdrawn_at ? when(row.withdrawn_at) : null], t.muted)]
      : [line("decisionopt-" + id, ["answered " + (b ? b.name : row.answer_option ?? ""), b?.label], t.foreground),
        line("decisioncomment-" + id, [row.answer_comment ? "comment: " + row.answer_comment : null], t.foreground),
        line("decisionby-" + id, [row.answered_by ? "by " + row.answered_by : null, row.answered_at ? when(row.answered_at) : null], t.muted),
        line("decisionhow-" + id, [row.answered_proof ? "proof " + row.answered_proof : null, row.answered_source ? "via " + row.answered_source : null,
          row.answered_origin?.harness || null], t.muted),
        line("decisionact-" + id, [row.act_identity ? "acted as " + row.act_identity : null, row.act_result || null], t.muted),
        row.status === ACTIONED ? line("actioned-" + id, ["actioned" + (row.actioned_by ? " by " + row.actioned_by : ""),
          row.actioned_at ? when(row.actioned_at) : null], t.done) : null];
    return v_flex().id("decision-" + id).gap(1).text_size(11).children(lines.filter(Boolean));
  }

  optionBlock(row, b, busy, t, mode = "select", chosen = false) {
    const k = row.id + "-" + b.id, reject = b.id === REJECT_ALL, tone = reject ? t.ansi1 : b.recommended ? t.ansi2 : null;
    const press = (_e, cx) => { cx.stop_propagation(); this.answer(row, b.id, cx); };
    return v_flex().id("option-" + k).gap(2)
      .child(h_flex().id("opthead-" + k).gap(6).items_center()
        .child(div().id("optname-" + k).flex_none().font_semibold().when(reject, (e) => e.text_color(t.ansi1)).child(b.name))
        .when(b.recommended, (e) => e.child(div().id("optrec-" + k).flex_none().px(4).rounded(3).text_size(10).text_color(t.ansi2).child("recommended")))
        .when(chosen, (e) => e.child(div().id("optchosen-" + k).flex_none().px(4).rounded(3).text_size(10).text_color(t.done).child("chosen")))
        .child(div().flex_1())
        .when(mode === "select" && !b.display, (e) => e.child(this.control("select-" + k, t, tone).on_click(press).child(busy ? "…" : b.button)))
        .when(mode === "change" && !b.display, (e) => e.child(this.control("change-" + k, t, tone).on_click(press).child(busy ? "…" : "Change"))))
      .when(Boolean(b.label), (e) => e.child(selectableText("optlabel-" + k, b.label)))
      .when(Boolean(b.cost), (e) => e.child(selectableText("optcost-" + k, "Cost " + b.cost).text_size(11).text_color(t.muted)))
      .when(Boolean(b.description), (e) => e.child(selectableText("optdesc-" + k, b.description).text_size(11).text_color(t.dim)));
  }

  settledRow(row, t, now, mineIds) {
    const id = row.id, seat = row.seat ?? {}, stale = staleness(row, this.itemState[row.item], now), open = this.expanded === id;
    const what = row.status === WITHDRAWN ? ["withdrawn" + (row.withdrawn_by ? " by " + row.withdrawn_by : ""), row.withdrawn_at ? when(row.withdrawn_at) : null]
      : row.status === ACTIONED ? [settledLine(row), "actioned" + (row.actioned_by ? " by " + row.actioned_by : ""), row.actioned_at ? when(row.actioned_at) : null]
      : [settledLine(row), "answered, waiting on its worker", seat.machine || null, seat.session || null];
    return v_flex().id("request-" + id).flex_none().rounded(6).text_color(t.dim).when(open, (e) => e.border_1().border_color(t.accent))
      .child(h_flex().id("settledrow-" + id).flex_none().px(8).py(2).gap(6).items_center().rounded(6).text_size(11).cursor_pointer()
        .when(this.selected === id, (e) => e.bg(t.selected)).hover((st) => st.bg(t.hover))
        .on_click((_e, cx) => this.toggleRow(id, cx))
        .child(div().id("chevron-" + id).w(10).flex_none().text_color(t.muted).child(open ? "▾" : "▸"))
        .child(div().id("settled-" + id).flex_1().min_w(0).truncate().child([id, row.item, row.item_title, ...what].filter(Boolean).join(" · ")))
        .when(stale, (e) => e.child(div().id("stale-" + id).flex_none().px(4).rounded(3).border_1().border_color(t.blocked).text_color(t.blocked).child("stale"))))
      .when(open, (e) => e.child(div().id("reqcard-" + id).pl(24).pr(8).pb(8).text_color(t.foreground)
        .child(this.requestCard(row, t, changeable(row, mineIds) ? "change" : "none"))));
  }

  inputBox(nid, box, t) {
    return div().id(nid).flex_1().min_w(0).h(26).px(8).flex().items_center().rounded(6).border_1().border_color(t.border).cursor_text()
      .on_mouse_down("left", (_e, cx) => cx.stop_propagation())
      .child(Input.new(box).h_full().text_size(12).text_color(t.foreground));
  }

  notesSection(row, t) {
    const id = row.id, n = typeof row.notes === "number" ? row.notes : 0, got = this.requestNotes[id], box = this.noteInput(id);
    const body = () => !got ? div().text_color(t.dim).child("Loading notes…")
      : got.refusal ? div().text_color(t.blocked).child(got.refusal)
      : got.notes ? v_flex().gap(3).children(got.notes.length ? got.notes.map((note, i) => v_flex().id("note-body-" + id + "-" + i)
        .child(div().text_size(10).text_color(t.dim).child([note.by ?? note.origin?.identity, note.at ? when(note.at) : null].filter(Boolean).join(" · ")))
        .child(div().child(String(note.body ?? "")))) : [div().text_color(t.dim).child("None")])
      : TextView.markdown("notes-" + id, got.text ?? "");
    return v_flex().gap(4)
      .when(n > 0, (e) => e.child(div().id("notes-count-" + id).text_size(11).text_color(t.dim)
        .child([n + (n === 1 ? " note" : " notes"), row.last_note_by ? "last " + row.last_note_by : null, row.last_note_at ? when(row.last_note_at) : null].filter(Boolean).join(" · "))))
      .child(this.section(row, "notes", "Notes", false, t, body, (cx) => this.loadNotes(id, cx)))
      .child(h_flex().gap(6).items_center()
        .child(this.inputBox("note-" + id, box, t))
        .child(this.control("note-send-" + id, t).on_click((_e, cx) => { cx.stop_propagation(); this.note(row, cx); }).child("Note")))
      .when(Boolean(this.noteRefusals[id]), (e) => e.child(div().id("note-refusal-" + id).text_size(11).text_color(t.blocked).child(this.noteRefusals[id])));
  }

  approvalsView(t) {
    const { open, settled } = this.requestModel(), now = Date.now(), shown = [...open, ...settled], mineIds = new Set(this.mineRows.map((row) => row.id));
    const counts = { [ASKED_MINE]: this.mineError || typeof this.waitingCount !== "number" ? null : this.requestModel(ASKED_MINE).open.length,
      [ASKED_EVERYONE]: this.everyoneError ? null : this.requestModel(ASKED_EVERYONE).open.length };
    const error = this.asked === ASKED_MINE ? this.mineError : this.everyoneError;
    const empty = error || (this.loadingRequests ? "Loading requests…" : this.reqFilter.trim() ? "No requests match" : this.asked === ASKED_MINE ? "No requests waiting on you" : "No requests");
    return v_flex().id("satelle-approvals").flex_1().min_h(0)
      .child(v_flex().id("approvals-filterbar").flex_none().p(8).border_b(1).border_color(t.border)
        .child(this.filterBox(t, "approvals-filter", this.reqInput, this.reqFilter, (v, cx) => this.setReqFilter(v, cx))))
      .child(h_flex().id("approvals-header").flex_none().px(12).py(6).gap(8).items_center().border_b(1).border_color(t.border)
        .child(v_flex().flex_1().min_w(0)
          .child(h_flex().gap(6).items_center()
            .child(div().id("approvals-title").flex_none().font_semibold().child("Approvals"))
            .child(div().id("approvals-badge").flex_none().px(5).py(1).rounded(4).border_1().border_color(t.border).text_size(10).text_color(t.muted).child(String(shown.length)))))
        .child(this.askedSwitch(t, counts))
        .child(this.reqScopeSwitch(t))
        .when(Boolean(this.requestsAt), (e) => e.child(div().id("approvals-refreshed").flex_none().text_size(10).text_color(t.dim)
          .child("refreshed " + clock(this.requestsAt) + " (" + (took(this.requestsTook) ?? (this.requestsTook ?? 0) + "ms") + ")"))))
      .when(Boolean(this.banner), (e) => e.child(div().id("approvals-banner").flex_none().px(12).py(4).border_b(1).border_color(t.border).text_size(11).text_color(t.ansi2).child(this.banner)))
      .child(div().flex_1().min_h(0).relative()
        .child(v_flex().id("approvals-list").absolute().inset_0().overflow_y_scroll().p(6).gap(4)
          .children(open.map((row) => this.requestRow(row, t, now)))
          .children(settled.map((row) => this.settledRow(row, t, now, mineIds)))
          .when(!shown.length, (e) => e.child(div().p(8).text_color(error ? t.blocked : t.dim).child(empty))))
        .child(Scrollbar.vertical("approvals-list").absolute().inset_0()))
      .child(div().id("approvals-keys").flex_none().px(12).py(3).border_t(1).border_color(t.border).text_size(10).text_color(t.dim).child(APPROVALS_KEYS));
  }

  group(name, list, t, place) {
    const folded = this.folded.has(name), n = list.length;
    return v_flex().id("grouped-" + name).flex_none().gap(2)
      .child(h_flex().id("group-" + name).flex_none().px(8).py(4).gap(6).items_center().rounded(6).cursor_pointer().text_size(11).text_color(t.muted)
        .hover((st) => st.bg(t.hover).text_color(t.foreground))
        .on_click((_e, cx) => this.toggleGroup(name, cx))
        .child(div().w(10).child(folded ? "▸" : "▾"))
        .child(div().font_semibold().child(name))
        .child(div().id("group-count-" + name).text_color(n > 0 ? t.accent : t.muted).child("[" + n + "]")))
      .when(!folded, (e) => e.children(place(list, name)));
  }

  repoNames(rows) {
    const names = [...new Set(rows.map(repoOf))];
    return names.filter((r) => r === "self").concat(names.filter((r) => r !== "self").sort());
  }

  repoGroup(name, list, t, inner) {
    const folded = this.folded.has("repo:" + name), n = list.length;
    return v_flex().id("repogroup-" + name).flex_none().gap(2)
      .child(h_flex().id("repohead-" + name).flex_none().px(8).py(4).gap(6).items_center().rounded(6).cursor_pointer().text_size(12).text_color(t.foreground)
        .hover((st) => st.bg(t.hover))
        .on_click((_e, cx) => this.toggleGroup("repo:" + name, cx))
        .child(div().w(10).child(folded ? "▸" : "▾"))
        .child(div().font_semibold().child(name))
        .child(div().id("repo-count-" + name).text_color(n > 0 ? t.accent : t.muted).child("[" + n + "]")))
      .when(!folded, (e) => e.children(inner(list)));
  }

  filterBox(t, prefix, state, value, set) {
    return h_flex().flex_1().min_w(0).gap(6).items_center()
      .child(div().id(prefix).flex_1().min_w(0).h(30).px(10).flex().items_center().rounded(8).border_1().border_color(this.typing ? t.accent : t.border).cursor_text()
        .on_mouse_down("left", (_e, cx) => cx.stop_propagation())
        .child(Input.new(state).h_full().text_size(12).text_color(t.foreground)))
      .when(value.trim() !== "", (e) => e.child(div().id(prefix + "-clear").flex_none().px(8).py(2).rounded(6).border_1().border_color(t.border)
        .text_size(11).text_color(t.muted).cursor_pointer().hover((st) => st.text_color(t.foreground).border_color(t.muted))
        .on_mouse_down("left", (_e, cx) => cx.stop_propagation())
        .on_click((_e, cx) => { cx.stop_propagation(); state.set_value(""); set("", cx); })
        .child("clear all")));
  }

  frame(id, t) {
    return v_flex().id(id).size_full().min_h(0).rounded(10).overflow_hidden().bg(t.background).border_1().border_color(t.border)
      .text_color(t.foreground).text_size(13).track_focus(this.handle)
      .on_key_down((e, cx) => {
        if (e.key === "escape" && this.typing) { this.typing = false; this.handle.focus(); cx.stop_propagation(); cx.notify(); }
        else if (this.typing || this.watcher) return;
        else if (e.key === "r") { this.refreshTab(cx); cx.stop_propagation(); }
        else if (this.tab === APPROVALS && this.approvalsKey(e.key, cx)) { cx.stop_propagation(); cx.notify(); }
      });
  }

  refreshTab(cx) {
    if (this.tab === APPROVALS) this.refreshRequests(cx); else this.refresh(cx);
  }

  render(cx) {
    if (this.watcher) { if (!checking()) this.detect(cx); return div(); }
    if (!checking()) {
      if (spaceId() !== this.space) this.enterSpace(spaceId());
      else this.pull();
      if (key() !== this.context) this.open = null;
      if (key() !== this.context || fetchesOpen(this.mode) !== this.loadedOpen || this.mine !== this.loadedMine) this.refresh(cx);
      if (key() !== this.requestsContext) this.refreshRequests(cx);
    }
    const t = theme(), approvals = this.tab === APPROVALS;
    const rows = this.visible(), grouped = this.grouped();
    let left = MAX_ROWS;
    const draw = (n, root, group) => {
      left--;
      const kids = [];
      for (const k of n.kids) if (left > 0) kids.push(draw(k, false, group));
      return this.row(n.s, t, kids, root, group);
    };
    const place = (list, group) => {
      const out = [];
      for (const n of this.tree(newest(list))) if (left > 0) out.push(draw(n, true, group));
      return out;
    };
    const body = (list) => grouped
      ? this.phases.map((p) => [p, list.filter((s) => this.phaseOf[s.id] === p)]).filter(([, l]) => this.showEmpty || l.length > 0).map(([p, l]) => this.group(p, l, t, place))
      : place(list);
    const shown = this.byRepo
      ? this.repoNames(rows).map((r) => this.repoGroup(r, rows.filter((s) => repoOf(s) === r), t, body))
      : body(rows);
    const listed = rows.filter((s) => !(this.byRepo && this.folded.has("repo:" + repoOf(s))) && !(grouped && this.folded.has(this.phaseOf[s.id]))).length;
    const repo = (this.cwd ?? "").split("/").filter(Boolean).pop() ?? "";
    const sync = this.sync?.context === key() ? this.sync.value : null, now = Date.now();
    const synced = syncedText(sync, now), stale = staleText(sync);
    const empty = this.error || (this.loading ? "Loading stories…" : this.filter ? "No stories match" : "No " + (this.mode === "all" ? "" : this.mode + " ") + "stories");
    return this.frame("satelle", t).relative()
      .child(h_flex().h(42).flex_none().px(14).gap(8).items_center().border_b(1).border_color(t.border)
        .child(this.tabs(t))
        .child(div().id("satelle-project").min_w(0).truncate().text_color(t.dim).child(repo))
        .when(Boolean(synced), (e) => e.child(div().id("satelle-synced").flex_none().text_size(10).text_color(stale ? t.blocked : t.dim).child(synced)))
        .when(Boolean(stale), (e) => e.child(div().id("satelle-stale").min_w(0).truncate().px(4).rounded(3).border_1().border_color(t.blocked).text_size(10).text_color(t.blocked).child(stale)))
        .when(!approvals, (e) => e.child(div().px(5).py(1).flex_none().rounded(4).border_1().border_color(t.border).text_size(10).text_color(t.muted).child(String(rows.length))))
        .child(div().flex_1())
        .child(div().id("satelle-refresh").px(6).py(2).flex_none().rounded(5).text_size(11).text_color(t.dim).cursor_pointer()
          .hover((st) => st.bg(t.hover).text_color(t.foreground)).on_click((_e, cx) => this.refreshTab(cx))
          .child((approvals ? this.loadingRequests : this.loading) ? "…" : "Refresh")))
      .when(approvals, (e) => e.child(this.approvalsView(t)))
      .when(!approvals, (e) => e.child(v_flex().flex_none().p(8).gap(8).border_b(1).border_color(t.border)
        .child(this.filterBox(t, "satelle-filter", this.input, this.filter, (v, cx) => this.setFilter(v, cx)))
        .child(h_flex().flex_none().gap(8).items_center()
          .child(this.modeSwitch(t))
          .child(this.mineSwitch(t))
          .child(this.byRepoSwitch(t))
          .when(board(), (e) => e.child(this.viewSwitch(t)))
          .when(grouped, (e) => e.child(this.emptySwitch(t)))))
      .child(div().flex_1().min_h(0).relative()
        .child(v_flex().id("satelle-list").absolute().inset_0().overflow_y_scroll().p(6).gap(2)
          .children(shown)
          .when(!rows.length, (e) => e.child(div().p(8).text_color(this.error ? t.blocked : t.dim).child(empty)))
          .when(listed > MAX_ROWS, (e) => e.child(div().p(8).text_size(11).text_color(t.dim).child("Showing the first " + MAX_ROWS + " of " + listed + ": filter to narrow"))))
        .child(Scrollbar.vertical("satelle-list").absolute().inset_0())))
      .child(h_flex().id("satelle-footer").h(24).flex_none().px(14).items_center().border_t(1).border_color(t.border).text_size(10).text_color(t.dim)
        .child(div().min_w(0).truncate().child(this.version === undefined ? "satelle version …" : this.version ?? "satelle version unknown")))
      .when(!approvals && Boolean(this.open), (e) => e.child(this.detailView(this.open, t)));
  }
}
