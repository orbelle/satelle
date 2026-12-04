package cli

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/hosted"
	"github.com/bobmcallan/satelle/internal/wire/fakeserver"
	"github.com/bobmcallan/satelle/internal/wire/satellepb"
)

func stubLogins(t *testing.T, browser func(context.Context, *http.Client, string, hosted.LoginOptions) (hosted.Credential, error), device func(context.Context, *http.Client, string, hosted.DeviceLoginOptions) (hosted.Credential, error)) {
	t.Helper()
	prevBrowser, prevDevice := browserLogin, deviceLogin
	if browser == nil {
		browser = func(context.Context, *http.Client, string, hosted.LoginOptions) (hosted.Credential, error) {
			t.Fatal("the browser flow must not start")
			return hosted.Credential{}, nil
		}
	}
	if device == nil {
		device = func(context.Context, *http.Client, string, hosted.DeviceLoginOptions) (hosted.Credential, error) {
			t.Fatal("the device flow must not start")
			return hosted.Credential{}, nil
		}
	}
	browserLogin, deviceLogin = browser, device
	t.Cleanup(func() { browserLogin, deviceLogin = prevBrowser, prevDevice })
}

func TestLoginRemoteRefusesBrowserFlags(t *testing.T) {
	isolate(t)
	stubLogins(t, nil, nil)
	for _, flag := range [][]string{{"--callback-port", "0"}, {"--no-browser"}} {
		args := append([]string{"login", "--remote", "--server", "http://127.0.0.1:1"}, flag...)
		_, err := run(t, "", args...)
		if err == nil || !strings.Contains(err.Error(), "cannot be used with --remote") {
			t.Errorf("login %v = %v, want the --remote refusal", flag, err)
		}
	}
}

func TestLoginRemoteFailureStoresNothing(t *testing.T) {
	isolate(t)
	server := "http://127.0.0.1:1"
	stubLogins(t, nil, func(context.Context, *http.Client, string, hosted.DeviceLoginOptions) (hosted.Credential, error) {
		return hosted.Credential{}, errors.New("hosted: sign-in was denied in the browser")
	})
	_, err := run(t, "", "login", "--remote", "--server", server)
	if err == nil || !strings.Contains(err.Error(), "denied") {
		t.Fatalf("login --remote = %v, want the denial", err)
	}
	if _, err := (hosted.FileStore{}).Load(server); !errors.Is(err, hosted.ErrNoCredential) {
		t.Errorf("credential load = %v, want ErrNoCredential", err)
	}
	cfg, err := os.ReadFile(os.Getenv("SATELLE_HOME") + "/config.toml")
	if err == nil && strings.Contains(string(cfg), server) {
		t.Errorf("config.toml records the server after a failed login: %s", cfg)
	}
}

func TestLoginRemoteStoresServerPrincipal(t *testing.T) {
	isolate(t)
	srv := fakeserver.Start(t, "access-device")
	srv.SetMe(&satellepb.GetMeResponse{Id: "usr_571bea4e2792c4da", Email: "ada@example.com", DisplayName: "Ada"})
	var got hosted.DeviceLoginOptions
	stubLogins(t, nil, func(_ context.Context, _ *http.Client, server string, opts hosted.DeviceLoginOptions) (hosted.Credential, error) {
		got = opts
		return hosted.Credential{ServerURL: server, AccessToken: "access-device", RefreshToken: "refresh-device", TokenType: "Bearer"}, nil
	})
	out, err := run(t, "", "login", "--remote", "--server", srv.URL)
	if err != nil {
		t.Fatalf("login --remote: %v\n%s", err, out)
	}
	if !strings.Contains(out, "Signed in to") {
		t.Errorf("output = %q, want Signed in to", out)
	}
	if got.Out == nil || got.Timeout != 0 {
		t.Errorf("device options = %+v, want an Out and no timeout", got)
	}
	cred, err := (hosted.FileStore{}).Load(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if cred.PrincipalID != "usr_571bea4e2792c4da" || cred.Email != "ada@example.com" || cred.DisplayName != "Ada" {
		t.Errorf("stored credential identity = %q %q %q", cred.PrincipalID, cred.Email, cred.DisplayName)
	}
}

func TestLoginHintsRemoteWithoutDisplay(t *testing.T) {
	isolate(t)
	t.Setenv("SSH_CONNECTION", "10.0.0.1 1 10.0.0.2 22")
	var out, errOut bytes.Buffer
	hintFirst := false
	stubLogins(t, func(context.Context, *http.Client, string, hosted.LoginOptions) (hosted.Credential, error) {
		hintFirst = strings.Contains(errOut.String(), "satelle login --remote")
		return hosted.Credential{}, errors.New("stop")
	}, nil)
	_ = execute(t, "", &out, &errOut, "login", "--server", "http://127.0.0.1:1")
	if !hintFirst {
		t.Errorf("stderr before the browser flow = %q, want the --remote hint", errOut.String())
	}
}

func TestLoginNoHintWithDisplay(t *testing.T) {
	isolate(t)
	t.Setenv("SSH_CONNECTION", "")
	t.Setenv("SSH_TTY", "")
	t.Setenv("DISPLAY", ":0")
	t.Setenv("WAYLAND_DISPLAY", "wayland-0")
	var out, errOut bytes.Buffer
	stubLogins(t, func(context.Context, *http.Client, string, hosted.LoginOptions) (hosted.Credential, error) {
		return hosted.Credential{}, errors.New("stop")
	}, nil)
	_ = execute(t, "", &out, &errOut, "login", "--server", "http://127.0.0.1:1")
	if strings.Contains(errOut.String(), "--remote") {
		t.Errorf("stderr = %q, want no --remote hint with a display", errOut.String())
	}
}

func TestLoginHelpNamesRemote(t *testing.T) {
	isolate(t)
	out, err := run(t, "", "login", "--help")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"--remote", "device flow", "browser"} {
		if !strings.Contains(out, want) {
			t.Errorf("login --help lacks %q", want)
		}
	}
}
