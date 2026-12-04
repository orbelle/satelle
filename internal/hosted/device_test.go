package hosted

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"
)

type fakeClock struct {
	now   time.Time
	waits []time.Duration
}

func useFakeClock(t *testing.T) *fakeClock {
	t.Helper()
	c := &fakeClock{now: time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)}
	prevWait, prevNow := deviceWait, deviceNow
	deviceWait = func(_ context.Context, d time.Duration) error {
		c.waits = append(c.waits, d)
		c.now = c.now.Add(d)
		return nil
	}
	deviceNow = func() time.Time { return c.now }
	t.Cleanup(func() { deviceWait, deviceNow = prevWait, prevNow })
	return c
}

func (f *oauthFakes) deviceLogin(t *testing.T, opts DeviceLoginOptions) (Credential, error) {
	t.Helper()
	return DeviceLogin(context.Background(), guardedClient(t), f.resourceURL, opts)
}

func TestDeviceLoginHappyPath(t *testing.T) {
	f := newOAuthFakes(t)
	f.deviceErrors = []string{"authorization_pending", "authorization_pending"}
	clock := useFakeClock(t)
	var out bytes.Buffer
	cred, err := f.deviceLogin(t, DeviceLoginOptions{Out: &out})
	if err != nil {
		t.Fatalf("DeviceLogin: %v", err)
	}
	if !strings.Contains(out.String(), f.asURL+"/activate") || !strings.Contains(out.String(), "WDJB-MJHT") {
		t.Errorf("output = %q, want the verification URL and the user code", out.String())
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.authQueries) != 0 {
		t.Errorf("authorize hit %d times, want 0", len(f.authQueries))
	}
	if len(f.deviceForms) != 1 {
		t.Fatalf("device authorization requests = %d, want 1", len(f.deviceForms))
	}
	df := f.deviceForms[0]
	if df.Get("client_id") != fakeClientID || df.Get("resource") != fakeResource || df.Get("scope") != loginScope {
		t.Errorf("device authorization form = %v", df)
	}
	if len(f.tokenForms) != 3 {
		t.Fatalf("token polls = %d, want 3", len(f.tokenForms))
	}
	for i, form := range f.tokenForms {
		if form.Get("grant_type") != deviceCodeGrant || form.Get("device_code") != "device-code-xyz" ||
			form.Get("client_id") != fakeClientID || form.Get("resource") != fakeResource {
			t.Errorf("poll %d form = %v", i, form)
		}
		if form.Has("redirect_uri") || form.Has("code_verifier") {
			t.Errorf("poll %d carries loopback-flow fields: %v", i, form)
		}
	}
	for i, d := range clock.waits {
		if d != time.Second {
			t.Errorf("wait %d = %s, want 1s", i, d)
		}
	}
	if cred.AccessToken != "access-3" || cred.RefreshToken != "refresh-3" {
		t.Errorf("tokens not captured: %+v", cred)
	}
	if cred.TokenEndpoint != f.asURL+"/token" || cred.ClientID != fakeClientID || cred.Resource != fakeResource {
		t.Errorf("discovery fields not stamped on the credential: %+v", cred)
	}
}

func TestDeviceLoginSlowDownWidensInterval(t *testing.T) {
	f := newOAuthFakes(t)
	f.deviceErrors = []string{"slow_down"}
	clock := useFakeClock(t)
	if _, err := f.deviceLogin(t, DeviceLoginOptions{}); err != nil {
		t.Fatalf("DeviceLogin: %v", err)
	}
	if len(clock.waits) != 2 || clock.waits[0] != time.Second || clock.waits[1] != 6*time.Second {
		t.Errorf("waits = %v, want [1s 6s]", clock.waits)
	}
}

func TestDeviceLoginNoDeviceEndpoint(t *testing.T) {
	f := newOAuthFakes(t)
	f.noDevice = true
	useFakeClock(t)
	_, err := f.deviceLogin(t, DeviceLoginOptions{})
	if err == nil || !strings.Contains(err.Error(), "device_authorization_endpoint") {
		t.Fatalf("err = %v, want a missing device_authorization_endpoint error", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.deviceForms) != 0 || len(f.tokenForms) != 0 {
		t.Errorf("device=%d token=%d, want 0 and 0", len(f.deviceForms), len(f.tokenForms))
	}
}

func TestDeviceLoginDeniedOrExpired(t *testing.T) {
	cases := []struct {
		name    string
		errors  []string
		expires int
		timeout time.Duration
		want    string
	}{
		{name: "denied", errors: []string{"authorization_pending", "access_denied"}, want: "denied"},
		{name: "expired token", errors: []string{"expired_token"}, want: "expired"},
		{name: "deadline", errors: []string{"authorization_pending", "authorization_pending", "authorization_pending"}, expires: 2, want: "expired"},
		{name: "timeout caps the lifetime", errors: []string{"authorization_pending", "authorization_pending", "authorization_pending"}, timeout: 2 * time.Second, want: "expired"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newOAuthFakes(t)
			f.deviceErrors = tc.errors
			f.deviceExpiresIn = tc.expires
			useFakeClock(t)
			cred, err := f.deviceLogin(t, DeviceLoginOptions{Timeout: tc.timeout})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to say %q", err, tc.want)
			}
			if cred != (Credential{}) {
				t.Errorf("credential = %+v, want none", cred)
			}
		})
	}
}
