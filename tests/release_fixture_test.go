//go:build integration && unix

package tests

import "strings"

func (p *prSandbox) underTheChange(msg string, edit func()) {
	p.t.Helper()
	change := strings.TrimSpace(p.git("rev-parse", "HEAD"))
	p.git("reset", "-q", "--hard", p.old)
	edit()
	p.git("add", "-A")
	p.git("commit", "-q", "-m", msg)
	p.pushMain()
	p.old = strings.TrimSpace(p.git("rev-parse", "HEAD"))
	p.git("cherry-pick", "--allow-empty", change)
	p.head = strings.TrimSpace(p.git("rev-parse", "HEAD"))
}

func (c *candidateSandbox) publishBase() {
	c.t.Helper()
	c.git("add", ".satelle")
	c.git("commit", "-q", "-m", "the release substrate")
	c.pushMain()
	c.base = c.rev("HEAD")
}
