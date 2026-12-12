//go:build integration && unix

package tests

func (d *driftSandbox) releaseOnSubstrate() {
	d.t.Helper()
	for _, v := range []string{"v0.0.1", "v0.0.2"} {
		d.git("checkout", v, "--", "internal/x.go", ".version")
		d.git("commit", "-q", "--allow-empty", "-m", v)
		d.git("tag", "-f", v)
	}
	d.pushMain()
}
