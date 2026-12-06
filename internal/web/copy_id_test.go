package web

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

func TestCopyIdFallsBackAndReportsOutcome(t *testing.T) {
	js, err := staticFS.ReadFile("static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	src := string(js)
	if !strings.Contains(src, `document.execCommand("copy")`) {
		t.Error(`app.js has no document.execCommand("copy") fallback`)
	}
	if strings.Contains(src, ".then(feedback, feedback)") {
		t.Error("app.js still reports copied when writeText rejects")
	}
	css, err := staticFS.ReadFile("static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(css), ".id-copy.copy-failed") {
		t.Error("app.css has no .id-copy.copy-failed state")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed: copyId is checked only by the lines above")
	}
	prog := `(async function () {
  var navigator, setTimeout, document, execMode, execCalls, selectedValue, timer, children;
  ` + jsFunc(t, src, "execCopy") + jsFunc(t, src, "copyId") + `
  function setup(clip, exec) {
    execMode = exec; execCalls = []; selectedValue = null; timer = null; children = [];
    setTimeout = function (fn, ms) { timer = { fn: fn, ms: ms }; };
    var active = { focused: 0, focus: function () { this.focused++; } };
    document = {
      activeElement: active,
      body: {
        appendChild: function (c) { children.push(c); },
        removeChild: function (c) { children = children.filter(function (x) { return x !== c; }); }
      },
      createElement: function () {
        var ta = { value: "", style: {}, attrs: {}, selected: false,
          setAttribute: function (k, v) { this.attrs[k] = v; },
          select: function () { this.selected = true; },
          setSelectionRange: function () {} };
        return ta;
      },
      execCommand: function (cmd) {
        var sel = children.filter(function (c) { return c.selected; })[0];
        execCalls.push(cmd); selectedValue = sel ? sel.value : null;
        if (execMode === "throw") throw new Error("denied");
        return execMode === "true";
      }
    };
    if (clip === "none") navigator = {};
    else navigator = { clipboard: { writeText: function () {
      if (clip === "resolve") return Promise.resolve();
      if (clip === "reject") return Promise.reject(new Error("NotAllowedError"));
      throw new Error("sync");
    } } };
    return active;
  }
  function chip() {
    var cls = [];
    return { dataset: { id: "sto_abc" }, textContent: "sto_abc", classList: {
      add: function (c) { if (cls.indexOf(c) < 0) cls.push(c); },
      remove: function (c) { cls = cls.filter(function (x) { return x !== c; }); },
      list: function () { return cls.slice(); } } };
  }
  var cases = [
    ["no-clipboard-api", "none", "true"],
    ["reject-then-exec-true", "reject", "true"],
    ["reject-then-exec-false", "reject", "false"],
    ["missing-then-exec-throws", "none", "throw"],
    ["writeText-resolves", "resolve", "true"],
    ["writeText-throws-sync", "throw", "true"]
  ];
  var out = {};
  for (var i = 0; i < cases.length; i++) {
    var active = setup(cases[i][1], cases[i][2]);
    var el = chip();
    copyId(el);
    await new Promise(function (r) { setImmediate(r); });
    var r = { text: el.textContent, classes: el.classList.list(), execCalls: execCalls.slice(),
      textareaValue: selectedValue, bodyChildrenAfter: children.length, focused: active.focused,
      timerDelay: timer ? timer.ms : -1 };
    if (timer) timer.fn();
    r.textAfter = el.textContent; r.classesAfter = el.classList.list();
    out[cases[i][0]] = r;
  }
  console.log(JSON.stringify(out));
})();
`
	raw, err := exec.Command(node, "-e", prog).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, raw)
	}
	type result struct {
		Text              string
		Classes           []string
		ExecCalls         []string
		TextareaValue     *string
		BodyChildrenAfter int
		Focused           int
		TimerDelay        int
		TextAfter         string
		ClassesAfter      []string
	}
	var got map[string]result
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("node output %q: %v", raw, err)
	}
	want := map[string]struct {
		copied   bool
		fellBack bool
	}{
		"no-clipboard-api":         {true, true},
		"reject-then-exec-true":    {true, true},
		"reject-then-exec-false":   {false, true},
		"missing-then-exec-throws": {false, true},
		"writeText-resolves":       {true, false},
		"writeText-throws-sync":    {true, true},
	}
	for name, w := range want {
		r, ok := got[name]
		if !ok {
			t.Errorf("%s: no result", name)
			continue
		}
		if w.fellBack {
			if strings.Join(r.ExecCalls, ",") != "copy" {
				t.Errorf("%s: execCommand calls %v, want [copy]", name, r.ExecCalls)
			}
			if r.TextareaValue == nil || *r.TextareaValue != "sto_abc" {
				t.Errorf("%s: execCommand ran without the id selected (%v)", name, r.TextareaValue)
			}
			if r.Focused != 1 {
				t.Errorf("%s: focus restored %d times, want 1", name, r.Focused)
			}
		} else if len(r.ExecCalls) != 0 {
			t.Errorf("%s: execCommand ran %v though writeText resolved", name, r.ExecCalls)
		}
		if r.BodyChildrenAfter != 0 {
			t.Errorf("%s: %d textarea(s) left in body", name, r.BodyChildrenAfter)
		}
		classes := strings.Join(r.Classes, ",")
		if w.copied {
			if r.Text != "copied ✓" || classes != "copied" || r.TimerDelay != 1000 {
				t.Errorf("%s: chip %q classes %q timer %d, want copied ✓, copied, 1000", name, r.Text, classes, r.TimerDelay)
			}
		} else {
			if r.Text != "copy failed" || classes != "copy-failed" || r.TimerDelay != 1500 {
				t.Errorf("%s: chip %q classes %q timer %d, want copy failed, copy-failed, 1500", name, r.Text, classes, r.TimerDelay)
			}
		}
		if r.TextAfter != "sto_abc" || len(r.ClassesAfter) != 0 {
			t.Errorf("%s: after the timer chip %q classes %v, want sto_abc and none", name, r.TextAfter, r.ClassesAfter)
		}
	}
}
