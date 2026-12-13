package kernel

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/bobmcallan/satelle/internal/agent"
	"github.com/bobmcallan/satelle/internal/cache"
	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/gate"
	"github.com/bobmcallan/satelle/internal/gitfacts"
	"github.com/bobmcallan/satelle/internal/judgequota"
	"github.com/bobmcallan/satelle/internal/ledger"
	"github.com/bobmcallan/satelle/internal/reporeg"
	"github.com/bobmcallan/satelle/internal/workflow"
)

type Git interface {
	Head() (string, error)
	ChangedPaths(base string) ([]string, error)
	Untracked() ([]string, error)
	Diff(base string, paths []string) (string, error)
	StatPaths(base string) ([]gitfacts.FileStat, error)
	Published(commit, remote string) (published, tracked bool, err error)
}

type Kernel struct {
	Root             string
	Dir              string
	Settings         Settings
	Ledger           *ledger.Store
	Cache            *cache.Cache
	Workflows        map[string]*workflow.Workflow
	Rules            workflow.Rules
	PartRules        map[string]workflow.Rules
	Unresolved       map[string][]error
	Skills           map[string]workflow.Skill
	Parts            map[string]*Part
	PartSkills       map[string]map[string]workflow.Skill
	RuleFiles        RuleFiles
	PartRuleFiles    map[string]RuleFiles
	PartInject       map[string][]string
	PartSources      map[string]string
	Packs            map[string]workflow.Pack
	Agents           agent.Catalog
	PartAgents       map[string]agent.Catalog
	Overrides        []agent.Override
	Queues           map[string]*workflow.Queue
	RequestClasses   map[string]*workflow.RequestClass
	Repos            reporeg.Registry
	queueFiles       map[string]*workflow.Queue
	targetEnv        []string
	linkedTree       bool
	Harness          map[string]HarnessSettings
	Git              Git
	Dispatcher       agent.Dispatcher
	Remote           RemotePerformer
	RemoteChecks     gate.RemoteChecker
	Cloud            CloudLauncher
	Now              func() time.Time
	CheckTimeout     time.Duration
	Logs             string
	QuotaFile        string
	OriginPinFile    string
	NodeRun          bool
	PinSources       PinSources
	substrate        string
	CapacityCooldown time.Duration
	Redact           func(string) string
	Machine, Host    string
	Identity         string
	Principal        string
	WorkspaceKind    string
	BindingIdentity  string
	User             func() string
	Sessions         SessionOwner
	SessionMeta      func(session string) (harness, model string)
	Progress         func(item string)
	RecordsDir       string
	Guard            func() error
	Staged           *gate.Staged
	requestTailHook  func(itemID string)
}

func (k *Kernel) SubstrateDir() string {
	if k.substrate != "" {
		return k.substrate
	}
	return substrateDir(k.Root)
}

func (k *Kernel) SubstrateEnv() string { return config.SubstrateDirEnv + "=" + k.SubstrateDir() }

func SubstrateVar(root string) string { return config.SubstrateDirEnv + "=" + substrateDir(root) }

func substrateDir(root string) string {
	if abs, err := filepath.Abs(root); err == nil {
		return abs
	}
	return root
}

type SessionOwner interface {
	Own(session string) error
	Forget(session string) error
}

type Options struct {
	Root     string
	Runtime  string
	Dir      string
	ReadOnly string
	Target   string
}

func Open(o Options) (*Kernel, error) {
	if err := RefuseAtTarget(o); err != nil {
		return nil, err
	}
	cfg, err := LoadConfig(o.Root)
	if err != nil {
		return nil, err
	}
	if problems := cfg.Problems(); len(problems) > 0 {
		return nil, fmt.Errorf("configuration in %s is invalid:\n%w", o.Root, errors.Join(problems...))
	}
	if o.Runtime == "" {
		o.Runtime = filepath.Join(o.Root, "runtime")
	}
	if o.Dir == "" {
		o.Dir = filepath.Dir(filepath.Clean(o.Root))
	}
	led, err := ledger.Open(o.Runtime)
	if err != nil {
		return nil, err
	}
	c, err := cache.Open(filepath.Join(o.Runtime, "cache.db"))
	if err != nil {
		return nil, err
	}
	if err := c.Sync(led); err != nil {
		c.Close()
		return nil, err
	}
	k := &Kernel{
		Root: o.Root, Dir: o.Dir, Settings: cfg.Settings, Ledger: led, Cache: c,
		Workflows: cfg.Workflows, Rules: cfg.Settings.Workflows, Skills: cfg.Skills, Packs: cfg.Packs, Agents: cfg.Agents, PartAgents: cfg.PartAgents, Overrides: cfg.Overrides,
		Queues: cfg.Queues, RequestClasses: cfg.RequestClasses, queueFiles: QueueIndex(cfg.Settings, cfg.Queues), Harness: cfg.Harness, Repos: cfg.Repos,
		PartRules: cfg.PartRules(), Unresolved: cfg.Unresolved(), Parts: cfg.Parts, PartSkills: cfg.PartSkills(), RuleFiles: cfg.RuleFiles, PartRuleFiles: cfg.PartRuleFiles(), PartSources: cfg.PartSources(), PartInject: cfg.PartInject(), Dispatcher: agent.Runner{}, Now: time.Now, Logs: config.LogsDir(o.Runtime),
		QuotaFile: judgequota.Path(o.Runtime), OriginPinFile: OriginPinPath(o.Runtime),
	}
	k.targetEnv = config.TargetGitEnv(os.Environ())
	repo := gitfacts.Repo{Dir: o.Dir}
	if _, err := repo.TopLevel(); err == nil {
		k.Git = repo
	}
	dir, cfgTree := filepath.Clean(o.Dir), filepath.Dir(filepath.Clean(o.Root))
	k.linkedTree = checkoutLinked(dir) || (cfgTree != dir && checkoutLinked(cfgTree))
	led.Now = func() time.Time { return k.Now() }
	if o.ReadOnly != "" {
		led.SetReadOnly(o.ReadOnly)
	} else if err := k.materializeQueues(); err != nil {
		c.Close()
		return nil, err
	}
	return k, nil
}

func (k *Kernel) Close() error { return k.Cache.Close() }

func checkoutLinked(dir string) bool {
	if _, ok := gitfacts.LinkedCommonDir(dir); ok {
		return true
	}
	probe := gitfacts.Repo{Dir: dir, Env: config.WithoutGitEnv(os.Environ())}
	if top, err := probe.TopLevel(); err == nil && top != "" {
		linked, lerr := probe.IsLinked()
		return linked || lerr != nil
	}
	inTree, err := gitfacts.InWorkTree(dir)
	return inTree || err != nil
}

func (k *Kernel) Validate() []error {
	c := &Config{Root: k.Root, Settings: k.Settings, Workflows: k.Workflows, Skills: k.Skills, Packs: k.Packs, Agents: k.Agents, PartAgents: k.PartAgents, Overrides: k.Overrides, Queues: k.Queues, RequestClasses: k.RequestClasses, Harness: k.Harness, Repos: k.Repos, Parts: k.Parts}
	c.Settings.Workflows = k.Rules
	return c.Problems()
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
