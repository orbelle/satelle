package cli

import (
	"context"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/bobmcallan/satelle/internal/cache"
	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/hook"
	"github.com/bobmcallan/satelle/internal/hosted"
	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/kernel"
	"github.com/bobmcallan/satelle/internal/ledger"
	"github.com/bobmcallan/satelle/internal/mirror"
	"github.com/bobmcallan/satelle/internal/syncstate"
	"github.com/bobmcallan/satelle/internal/uipush"
)

var written struct {
	sync.Mutex
	repo  *repo
	items map[string]bool
}

func watchWrites(k *kernel.Kernel, r repo) {
	k.Ledger.OnWrite = func(e ledger.Event) {
		written.Lock()
		defer written.Unlock()
		if written.items == nil {
			written.items = map[string]bool{}
		}
		written.repo = &r
		written.items[e.Item] = true
	}
}

func flushUI(ctx context.Context) {
	r, ids := takeWritten()
	if r == nil || len(ids) == 0 {
		return
	}
	_ = withUISource(*r, func(c uipush.Client, src uipush.Source) error {
		return c.Push(ctx, src, ids)
	})
}

var pushing sync.Mutex

func pushItem(r repo, id string) {
	pushing.Lock()
	defer pushing.Unlock()
	_ = withUISource(r, func(c uipush.Client, src uipush.Source) error {
		return c.Push(context.Background(), src, []string{id})
	})
}

func takeWritten() (*repo, []string) {
	written.Lock()
	r, items := written.repo, written.items
	written.repo, written.items = nil, nil
	written.Unlock()
	ids := make([]string, 0, len(items))
	for id := range items {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return r, ids
}

func confirmUI(ctx context.Context, r repo) {
	_, _ = takeWritten()
	_ = withUISource(r, func(c uipush.Client, src uipush.Source) error {
		return c.Confirm(ctx, src)
	})
}

func uiClient() (uipush.Client, bool) {
	gc, _ := config.LoadGlobal()
	ep := gc.Service.ResolveEndpoint()
	if ep == "" {
		return uipush.Client{}, false
	}
	return uipush.Client{Endpoint: ep, InstanceID: config.SafeCurrentInstanceID()}, true
}

func uiRepoRoot(r repo) string { return config.CanonicalRepoRoot(filepath.Dir(r.DataDir)) }

func recordSnapshot(root string, full bool, err error) {
	if err == nil {
		if full {
			_ = syncstate.RecordSnapshot(config.GlobalDir(), root, true, "", time.Now())
		}
		return
	}
	label := "push"
	if full {
		label = "seed"
	}
	_ = syncstate.RecordSnapshot(config.GlobalDir(), root, false, label+": "+err.Error(), time.Now())
}

func pushesToUI(r repo) bool {
	for _, p := range []string{filepath.Dir(r.DataDir), r.Tree, uiRepoRoot(r)} {
		if p != "" && hook.UnderTemp(tempRootsOverride, p) {
			return false
		}
	}
	return true
}

func withUISource(r repo, fn func(uipush.Client, uipush.Source) error) error {
	c, ok := uiClient()
	if !ok {
		return nil
	}
	if !pushesToUI(r) {
		return nil
	}
	root := uiRepoRoot(r)
	c.Report = func(full bool, err error) { recordSnapshot(root, full, err) }
	led, ch, err := openRecord(r)
	if err != nil {
		recordSnapshot(root, true, err)
		return err
	}
	defer ch.Close()
	cfg, _ := kernel.LoadConfig(r.DataDir)
	return fn(c, uipush.Source{
		Ledger: led, Cache: ch, Workflows: cfg.Workflows, DataDir: r.DataDir,
		RepoRoot: root, RepoKey: config.RepoKey(root), Slug: config.RepoName(root),
		User: signedInUser(), Queues: kernel.QueueIndex(cfg.Settings, cfg.Queues),
		Board: uiBoard(cfg), Hosted: uiHosted(r),
	})
}

func uiBoard(cfg *kernel.Config) func([]item.Item) mirror.Board {
	if cfg == nil {
		return nil
	}
	return func(items []item.Item) mirror.Board {
		out := mirror.Board{Columns: []mirror.BoardColumn{}}
		for _, c := range kernel.Board(items, cfg.Settings.Board.Phases, cfg.Resolver()) {
			col := mirror.BoardColumn{Name: c.Name, Stories: []string{}}
			for _, it := range c.Items {
				col.Stories = append(col.Stories, it.ID)
			}
			out.Columns = append(out.Columns, col)
		}
		return out
	}
}

func uiHosted(r repo) *mirror.HostedMeta {
	b, ok, err := loadBinding(r)
	if err != nil || !ok {
		return nil
	}
	return &mirror.HostedMeta{Server: b.Server, Project: b.Project}
}

func openRecord(r repo) (*ledger.Store, *cache.Cache, error) {
	led, err := ledger.Open(r.Runtime)
	if err != nil {
		return nil, nil, err
	}
	ch, err := cache.Open(filepath.Join(r.Runtime, "cache.db"))
	if err != nil {
		return nil, nil, err
	}
	if err := ch.Sync(led); err != nil {
		ch.Close()
		return nil, nil, err
	}
	return led, ch, nil
}

func signedInCredential() (hosted.Credential, bool) {
	gc, err := config.LoadGlobal()
	if err != nil {
		return hosted.Credential{}, false
	}
	c, err := hosted.FileStore{}.Load(hosted.ConfiguredServer(gc))
	if err != nil {
		return hosted.Credential{}, false
	}
	return c, true
}

func signedInUser() *mirror.User {
	c, ok := signedInCredential()
	if !ok || c.DisplayName+c.Email == "" {
		return nil
	}
	return &mirror.User{Name: c.DisplayName, Email: c.Email}
}

func signedInAccount() (identity, principal string) {
	c, ok := signedInCredential()
	if !ok {
		return "", ""
	}
	identity = c.Email
	if identity == "" {
		identity = c.DisplayName
	}
	return identity, strings.TrimSpace(c.PrincipalID)
}

func signedInIdentity() string {
	identity, _ := signedInAccount()
	return identity
}
