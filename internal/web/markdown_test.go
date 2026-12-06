package web

import (
	"html"
	"strings"
	"testing"
)

func TestRenderMarkdownFormatsCommonElements(t *testing.T) {
	src := "---\nname: x\nkind: doc\n---\n# Title\n\nIntro **bold** and `code` and a [link](https://example.com).\n\n- one\n- two\n\n```\nplain block\n```\n"
	got := string(renderMarkdown(src))

	for _, want := range []string{
		"<h1>Title</h1>",
		"<strong>bold</strong>",
		"<code>code</code>",
		`<a href="https://example.com">link</a>`,
		"<ul>",
		"<li>one</li>",
		"<pre><code>",
		"plain block",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("rendered markdown missing %q\n--- got ---\n%s", want, got)
		}
	}
	if strings.Contains(got, "kind: doc") {
		t.Errorf("frontmatter leaked into rendered output:\n%s", got)
	}
}

func TestRenderMarkdownEscapesRawHTMLAndScript(t *testing.T) {
	src := "intro <script>alert('xss')</script> and <img src=x onerror=alert(1)> text"
	got := string(renderMarkdown(src))
	if strings.Contains(got, "<script>") || strings.Contains(got, "<img") {
		t.Errorf("raw HTML/script reached the output (injection):\n%s", got)
	}
	if !strings.Contains(got, "&lt;script&gt;") {
		t.Errorf("script tag should be escaped, got:\n%s", got)
	}
}

func TestRenderMarkdownEscapesBareScriptExactly(t *testing.T) {
	if got, want := string(renderMarkdown("<script>x</script>")), "<p>&lt;script&gt;x&lt;/script&gt;</p>\n"; got != want {
		t.Errorf("renderMarkdown(<script>) = %q, want %q", got, want)
	}
}

func TestRenderMarkdownLinkSchemes(t *testing.T) {
	for _, target := range []string{
		"javascript:alert(1)",
		"JaVaScRiPt:alert(1)",
		"java\x0bscript:alert(1)",
		"\x01javascript:alert(1)",
		"data:text/html;base64,PHNjcmlwdD4=",
		"vbscript:msgbox(1)",
		"file:///etc/passwd",
		":alert(1)",
	} {
		got := string(renderMarkdown("[x](" + target + ")"))
		if got != "<p>x</p>\n" {
			t.Errorf("refused target %q rendered %q, want %q", target, got, "<p>x</p>\n")
		}
	}
	for _, target := range []string{
		"http://example.com",
		"https://example.com/a?b=1&c=2",
		"HTTPS://EXAMPLE.COM",
		"mailto:dev@example.com",
		"/r/proj/story/sto_1",
		"docs/x.md",
		"../docs/x.md",
		"//example.com/x",
		"#criteria",
	} {
		want := `<p><a href="` + html.EscapeString(target) + `">x</a></p>` + "\n"
		if got := string(renderMarkdown("[x](" + target + ")")); got != want {
			t.Errorf("allowed target %q rendered %q, want %q", target, got, want)
		}
	}
}
