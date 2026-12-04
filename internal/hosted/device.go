package hosted

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	deviceCodeGrant       = "urn:ietf:params:oauth:grant-type:device_code"
	defaultDeviceInterval = 5 * time.Second
	defaultDeviceLifetime = 300 * time.Second
	slowDownStep          = 5 * time.Second
)

type DeviceLoginOptions struct {
	Out     io.Writer
	Timeout time.Duration
}

type deviceAuthorization struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int64  `json:"expires_in"`
	Interval                int64  `json:"interval"`
}

var deviceWait = func(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

var deviceNow = time.Now

func DeviceLogin(ctx context.Context, httpClient *http.Client, server string, opts DeviceLoginOptions) (Credential, error) {
	server = normalizeServerURL(server)
	if server == "" {
		return Credential{}, fmt.Errorf("hosted: server URL not set (pass --server or set [hosted] server in ~/.satelle/config.toml)")
	}
	ep, err := discover(ctx, httpClient, server)
	if err != nil {
		return Credential{}, err
	}
	if strings.TrimSpace(ep.DeviceAuthorizationEndpoint) == "" {
		return Credential{}, errors.New("hosted: the authorization server advertises no device_authorization_endpoint; use satelle login without --remote")
	}
	da, err := requestDeviceCode(ctx, httpClient, ep)
	if err != nil {
		return Credential{}, err
	}
	if opts.Out != nil {
		fmt.Fprintf(opts.Out, "To sign in, open this URL in a browser on any machine:\n\n  %s\n\nand enter the code: %s\n", da.VerificationURI, da.UserCode)
		if da.VerificationURIComplete != "" {
			fmt.Fprintf(opts.Out, "(or open %s)\n", da.VerificationURIComplete)
		}
		fmt.Fprintln(opts.Out, "\nWaiting for approval...")
	}

	interval := defaultDeviceInterval
	if da.Interval > 0 {
		interval = time.Duration(da.Interval) * time.Second
	}
	lifetime := defaultDeviceLifetime
	if da.ExpiresIn > 0 {
		lifetime = time.Duration(da.ExpiresIn) * time.Second
	}
	if opts.Timeout > 0 && opts.Timeout < lifetime {
		lifetime = opts.Timeout
	}
	deadline := deviceNow().Add(lifetime)

	form := url.Values{}
	form.Set("grant_type", deviceCodeGrant)
	form.Set("device_code", da.DeviceCode)
	form.Set("client_id", ep.ClientID)
	form.Set("resource", ep.Resource)

	for {
		if !deviceNow().Before(deadline) {
			return Credential{}, errDeviceExpired
		}
		if err := deviceWait(ctx, interval); err != nil {
			return Credential{}, err
		}
		if !deviceNow().Before(deadline) {
			return Credential{}, errDeviceExpired
		}
		tok, err := postToken(ctx, httpClient, ep.TokenEndpoint, form)
		if err == nil {
			return credentialFor(server, ep, tok), nil
		}
		var oe *oauthError
		if !errors.As(err, &oe) {
			return Credential{}, err
		}
		switch oe.Code {
		case "authorization_pending":
		case "slow_down":
			interval += slowDownStep
		case "access_denied":
			return Credential{}, errors.New("hosted: sign-in was denied in the browser")
		case "expired_token":
			return Credential{}, errDeviceExpired
		default:
			return Credential{}, err
		}
	}
}

var errDeviceExpired = errors.New("hosted: the device code expired before approval; run satelle login --remote again")

func requestDeviceCode(ctx context.Context, httpClient *http.Client, ep endpoints) (deviceAuthorization, error) {
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	form := url.Values{}
	form.Set("client_id", ep.ClientID)
	form.Set("scope", loginScope)
	form.Set("resource", ep.Resource)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ep.DeviceAuthorizationEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return deviceAuthorization{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return deviceAuthorization{}, fmt.Errorf("hosted: device authorization request: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxMetadataBytes))
	if resp.StatusCode != http.StatusOK {
		var oe oauthError
		if json.Unmarshal(body, &oe) == nil && oe.Code != "" {
			return deviceAuthorization{}, &oe
		}
		return deviceAuthorization{}, fmt.Errorf("hosted: device authorization endpoint HTTP %d", resp.StatusCode)
	}
	var da deviceAuthorization
	if err := json.Unmarshal(body, &da); err != nil {
		return deviceAuthorization{}, fmt.Errorf("hosted: decode device authorization response: %w", err)
	}
	if da.DeviceCode == "" || da.UserCode == "" || da.VerificationURI == "" {
		return deviceAuthorization{}, errors.New("hosted: device authorization response lacks device_code, user_code or verification_uri")
	}
	return da, nil
}
