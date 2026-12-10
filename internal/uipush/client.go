package uipush

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/bobmcallan/satelle/internal/mirror"
)

const Timeout = 3 * time.Second

var ErrOtherInstance = errors.New("uipush: satelled at the endpoint serves another satelle home")

type Client struct {
	Endpoint   string
	InstanceID string
	Origin     mirror.IngestOrigin
	HTTP       *http.Client
	Report     func(full bool, err error)
}

func (c Client) http() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: Timeout}
}

func (c Client) url(path string) string {
	return strings.TrimRight(strings.TrimSpace(c.Endpoint), "/") + path
}

func (c Client) Check(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url("/healthz"), nil)
	if err != nil {
		return err
	}
	resp, err := c.http().Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("uipush: %s/healthz: %s", c.Endpoint, resp.Status)
	}
	if c.InstanceID != "" && resp.Header.Get("X-Satelle-Instance") != c.InstanceID {
		return ErrOtherInstance
	}
	return nil
}

func (c Client) Seed(ctx context.Context, src Source) error {
	if err := c.Check(ctx); err != nil {
		return err
	}
	err := c.full(ctx, src)
	c.report(true, err)
	return err
}

func (c Client) Views(ctx context.Context, src Source) error {
	if err := c.Check(ctx); err != nil {
		return err
	}
	snap, err := ViewsSnapshot(src)
	if err == nil {
		_, err = c.post(ctx, snap)
	}
	c.report(false, err)
	return err
}

func (c Client) Confirm(ctx context.Context, src Source) error {
	if err := c.Check(ctx); err != nil {
		return err
	}
	snap, err := Full(src)
	if err != nil {
		c.report(true, err)
		return err
	}
	fresh, err := c.confirm(ctx, src.RepoKey, mirror.StateDigest(snap))
	if err != nil {
		c.report(true, err)
		return err
	}
	if fresh {
		c.report(true, nil)
		return nil
	}
	_, err = c.post(ctx, snap)
	c.report(true, err)
	return err
}

func (c Client) confirm(ctx context.Context, repoKey, digest string) (bool, error) {
	ev, err := json.Marshal(mirror.ConfirmEvent{RepoKey: repoKey, Digest: digest})
	if err != nil {
		return false, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url("/ingest/confirm"), bytes.NewReader(ev))
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http().Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return false, fmt.Errorf("uipush: confirm: %s: %s", resp.Status, strings.TrimSpace(string(msg)))
	}
	var out struct {
		Fresh bool `json:"fresh"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return false, fmt.Errorf("uipush: confirm: %w", err)
	}
	return out.Fresh, nil
}

func (c Client) full(ctx context.Context, src Source) error {
	snap, err := Full(src)
	if err != nil {
		return err
	}
	_, err = c.post(ctx, snap)
	return err
}

func (c Client) report(full bool, err error) {
	if c.Report != nil {
		c.Report(full, err)
	}
}

func (c Client) post(ctx context.Context, snap mirror.Snapshot) (int, error) {
	body, err := c.encode(snap)
	if err != nil {
		return 0, err
	}
	return c.postBody(ctx, body)
}

func (c Client) encode(snap mirror.Snapshot) ([]byte, error) {
	snap.Origin = c.Origin
	return json.Marshal(snap)
}

func (c Client) postBody(ctx context.Context, body []byte) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url("/ingest/snapshot"), bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http().Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return resp.StatusCode, fmt.Errorf("uipush: snapshot: %s: %s", resp.Status, strings.TrimSpace(string(msg)))
	}
	return resp.StatusCode, nil
}

func (c Client) Remove(ctx context.Context, repoKey string) error {
	if err := c.Check(ctx); err != nil {
		return err
	}
	body, _ := json.Marshal(mirror.RemoveEvent{RepoKey: repoKey})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url("/ingest/remove"), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http().Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("uipush: remove: %s", resp.Status)
	}
	return nil
}
