package cli

import (
	"context"
	"strings"
	"time"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/hosted"
	"github.com/bobmcallan/satelle/internal/kernel"
	"github.com/bobmcallan/satelle/internal/ledgerrepl"
	"github.com/bobmcallan/satelle/internal/uipush"
)

const localPushTimeout = 10 * time.Second

func pushLocal(ctx context.Context, r repo) {
	ctx, cancel := context.WithTimeout(ctx, localPushTimeout)
	defer cancel()
	_ = withUISource(r, func(c uipush.Client, src uipush.Source) error {
		if err := c.Check(ctx); err != nil {
			return err
		}
		pushErr := pushChains(ctx, c.Endpoint, src)
		viewsErr := c.Views(ctx, src)
		if pushErr != nil && c.Report != nil {
			c.Report(false, pushErr)
		}
		if pushErr != nil {
			return pushErr
		}
		return viewsErr
	})
}

func pushChains(ctx context.Context, endpoint string, src uipush.Source) error {
	client, err := hosted.Dial(endpoint, nil, hosted.Options{Anonymous: true})
	if err != nil {
		return err
	}
	defer client.Close()
	dev := &ledgerrepl.Dev{
		Client: client, Project: src.RepoKey, Server: endpoint,
		Ledger: src.Ledger, Cache: src.Cache, Home: config.GlobalDir(), Shape: src.Shape,
	}
	rep := &ledgerrepl.Replicator{Ledger: src.Ledger, Store: dev, Refs: kernel.BlobRefs, Cache: src.Cache}
	behind, err := rep.Behind(ctx)
	if err != nil {
		return err
	}
	if len(behind) == 0 {
		return nil
	}
	res, err := rep.Push(ctx, behind...)
	if err != nil {
		return err
	}
	if res.Failed() {
		return pushFailure(res)
	}
	return nil
}

type pushFailed struct{ lines []string }

func (e pushFailed) Error() string { return strings.Join(e.lines, "; ") }

func pushFailure(res ledgerrepl.Result) error {
	lines := append([]string(nil), res.Refused...)
	for _, d := range res.Diverged {
		lines = append(lines, d.Item+": "+d.State())
	}
	return pushFailed{lines: lines}
}
