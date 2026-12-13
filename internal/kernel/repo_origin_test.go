package kernel

import (
	"strings"
	"testing"
)

func TestRepoOriginSetting(t *testing.T) {
	st, err := loadRepoSettings(t, "[repo]\norigin = \"git@github.com:o/r.git\"\n")
	if err != nil || st.Repo.Origin != "git@github.com:o/r.git" {
		t.Fatalf("[repo] origin = %q, %v; want it loaded with no problem", st.Repo.Origin, err)
	}
	for _, bad := range []string{"https://tok@h/o/r.git", "https://h/o/r.git?x=1"} {
		_, err := loadRepoSettings(t, "[repo]\norigin = \""+bad+"\"\n")
		if err == nil || strings.Count(err.Error(), "[repo] origin") != 1 || strings.Contains(err.Error(), "tok") {
			t.Errorf("%s: %v; want one [repo] origin problem that never names the credential", bad, err)
		}
	}
}
