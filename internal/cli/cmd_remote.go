package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/bobmcallan/satelle/internal/buildinfo"
	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/hosted"
	"github.com/bobmcallan/satelle/internal/kernel"
	"github.com/bobmcallan/satelle/internal/ledgerrepl"
	"github.com/bobmcallan/satelle/internal/remote/egress"
	"github.com/bobmcallan/satelle/internal/remote/provider"
	"github.com/bobmcallan/satelle/internal/remotedef"
	"github.com/bobmcallan/satelle/internal/remotenode"
	"github.com/bobmcallan/satelle/internal/wire/satellepb"
)

const statusPoll = 5 * time.Second

func remoteCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "remote",
		Short: "Fire a remote for an item and follow its run",
		Long: `A remote is a definition nodes are started from (.satelle/remotes/<id>/
remote.toml). A node drives the item it is fired for, or runs a task, and
brings the item's ledger and its verdict back.

A docker-local remote runs locally: 'remote fire' builds the node image from
the repo's Dockerfile, starts the node's container, seats the item at
remote:<node>, runs the node on the item and imports its chain, verified. It
needs docker, and no sign-in or bound project. A command remote runs here too:
'remote fire' reaches its node through the start, network, copy_in, exec and
stop argv lists its [connect] table names, copies satelle in and runs the same
node contract over exec. Any other remote is started by
satelle-server for the bound project: 'remote fire' pushes the item's chain
to the bound project first, whatever [ledger] store names, and refuses an
item that diverged from it; 'remote status' pulls it back once the run
concluded. 'remote fire --detach' returns once a docker-local or command node
has started its run (a command node gets its secrets on that start's stdin);
'remote status' brings the run back. 'remote stop' ends a detached run's node:
it removes the container or runs [connect] stop, records the run stopped and
releases the node's seat. See 'satelle help remotes'.`,
	}
	cmd.AddCommand(remoteFireCmd(), remoteStatusCmd(), remoteStopCmd())
	return cmd
}

type bound struct {
	Client  *hosted.Client
	Project string
	Repl    *ledgerrepl.Replicator
}

func openBound(fn func(cmd *cobra.Command, k *kernel.Kernel, b bound, args []string) error) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		k, r, err := openKernel()
		if err != nil {
			return err
		}
		defer k.Close()
		return withBound(k, r, cmd.ErrOrStderr(), func(b bound) error { return fn(cmd, k, b, args) })
	}
}

func withBound(k *kernel.Kernel, r repo, out io.Writer, fn func(b bound) error) error {
	b, ok, err := loadBinding(r)
	if err != nil {
		return err
	}
	if !ok {
		return errNotBound
	}
	c, err := dial(b.Server)
	if err != nil {
		return err
	}
	defer c.Close()
	return fn(bound{Client: c, Project: b.Project, Repl: newReplicator(k, devFor(k, c, b.Project), out)})
}

func localRemote(r repo, id string) (def remotedef.Definition, bundle []byte, ok bool, err error) {
	def, bundle, err = remotenode.LoadLocal(r.DataDir, id)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return def, nil, false, nil
	case err != nil:
		return def, nil, false, err
	}
	return def, bundle, remotenode.RunsHere(def), nil
}

func holdFireSecrets(id string) map[string]string {
	dataDir, ok := config.FindDataDir("")
	if !ok {
		return nil
	}
	def, _, err := remotenode.LoadLocal(dataDir, id)
	if err != nil || !remotenode.RunsHere(def) {
		return nil
	}
	return remotenode.HoldShellSecrets(def, os.LookupEnv)
}

func heldThenEnv(held map[string]string) func(string) (string, bool) {
	return func(n string) (string, bool) {
		if v, ok := held[n]; ok {
			return v, true
		}
		return os.LookupEnv(n)
	}
}

func governedRemote(k *kernel.Kernel, r repo, id, itemID string) (gs kernel.GovernedSubstrate, def remotedef.Definition, bundle []byte, local bool, err error) {
	gs, gerr := k.GoverningSubstrate(itemID)
	if gerr == nil && !gs.Worktree {
		def, bundle, err = remotenode.LoadGoverned(gs.Files, id)
		if errors.Is(err, fs.ErrNotExist) {
			return gs, def, nil, false, nil
		}
		if err != nil {
			return gs, def, nil, false, err
		}
		return gs, def, bundle, remotenode.RunsHere(def), nil
	}
	def, bundle, local, err = localRemote(r, id)
	if err != nil || !local {
		return gs, def, bundle, local, err
	}
	return gs, def, bundle, true, gerr
}

func takeHeldSecrets(id, itemID string) (remotenode.Secrets, string, error) {
	dataDir, ok := config.FindDataDir("")
	if !ok {
		return remotenode.Secrets{}, "", nil
	}
	def, _, err := remotenode.LoadLocal(dataDir, id)
	if err != nil || !remotenode.RunsHere(def) {
		return remotenode.Secrets{}, "", nil
	}
	var declared []string
	for _, e := range def.SecretEntries() {
		declared = append(declared, e.Key)
	}
	runtime := config.RuntimeDirEnv(filepath.Dir(dataDir), config.GitLookupEnv(os.Environ(), declared))
	sidecar, err := localRuns(repo{DataDir: dataDir, Runtime: runtime}).LoadDetached(id, itemID)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		if _, uerr := remotenode.TakeHeldSecrets(def, nil, os.LookupEnv, dataDir); uerr != nil {
			err = errors.Join(err, uerr)
		}
		return remotenode.Secrets{}, "", err
	}
	s, err := remotenode.TakeHeldSecrets(def, sidecar.SecretNames, os.LookupEnv, dataDir)
	if err != nil {
		return remotenode.Secrets{}, "", fmt.Errorf("remote %s: %w", id, err)
	}
	return s, runtime, nil
}

func sameRuntime(withheld string, r repo) error {
	if withheld != "" && withheld != r.Runtime {
		return fmt.Errorf("the runtime directory found with the secrets withheld (%s) is not the repo's (%s); nothing was run on the node", withheld, r.Runtime)
	}
	return nil
}

func firingBinary() string {
	p, err := os.Executable()
	if err != nil {
		return ""
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

func localRuns(r repo) remotenode.LocalRuns {
	return remotenode.LocalRuns{Dir: filepath.Join(r.Runtime, remotenode.RemotesDir)}
}

func remoteFireCmd() *cobra.Command {
	var steps int
	var detach bool
	cmd := &cobra.Command{
		Use:   "fire <remote-id> <item-or-task>",
		Short: "Fire a run of the remote for the item, or of its task (a docker-local or command remote runs here)",
		Long: `Fire a run of the remote for the item, or of its task. A docker-local or
command node runs here: it is given the remote definition, overlay and
.satelle of the verified origin/main snapshot (the copy a gated move here would
judge with), and the fire is refused when a gated move here would be refused.
A remote added or changed on a branch fires that way only once it is on
origin/main. Any other
remote is fired on the server. See satelle help remotes.`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if steps < 0 {
				return fmt.Errorf("--steps %d: a step count is 0 or more", steps)
			}
			held := holdFireSecrets(args[0])
			k, r, err := openKernel()
			if err != nil {
				return err
			}
			defer k.Close()
			gs, def, bundle, local, err := governedRemote(k, r, args[0], args[1])
			if err != nil {
				return err
			}
			if local {
				secrets, err := remotenode.TakeSecrets(def, heldThenEnv(held), r.DataDir)
				if err != nil {
					return fmt.Errorf("remote %s: %w", args[0], err)
				}
				ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
				defer stop()
				run, err := remotenode.FireLocal(ctx, remotenode.FireOptions{
					Kernel: k, Tree: r.Tree, DataDir: r.DataDir, Runs: localRuns(r),
					Remote: args[0], Definition: def, Bundle: bundle, Item: args[1], Steps: steps, Detach: detach, Actor: actor(),
					Out: cmd.OutOrStdout(), Secrets: secrets, Docker: provider.DockerLocal{Egress: firingBinary()},
					Binary: firingBinary(), BinaryVersion: buildinfo.Resolve().String(), Governed: &gs,
				})
				if err != nil {
					return err
				}
				printRun(cmd.OutOrStdout(), args[0], args[1], run, 0)
				if detach {
					return nil
				}
				if run.GetVerdict() != kernel.VerdictAccept {
					return &exitError{code: ExitBlocked, msg: "the run concluded " + run.GetVerdict(), quiet: true}
				}
				return nil
			}
			if steps != 0 {
				return errors.New("--steps applies to a remote that runs here")
			}
			if detach {
				return errors.New("--detach applies to a remote that runs here (docker-local or command)")
			}
			return withBound(k, r, cmd.ErrOrStderr(), func(b bound) error { return fireOnServer(cmd, k, b, args) })
		},
	}
	cmd.Flags().BoolVar(&detach, "detach", false, "a docker-local or command node: return once the node has started its run (a command node gets its secrets on that start's stdin); bring the run back with satelle remote status")
	cmd.Flags().IntVar(&steps, "steps", 0, "a node that runs here (docker-local or command) drives at most this many steps (default 0: as far as the item goes)")
	return cmd
}

func fireOnServer(cmd *cobra.Command, k *kernel.Kernel, b bound, args []string) error {
	if err := k.CheckFire(args[1]); err != nil {
		return err
	}
	res, err := b.Repl.Push(cmd.Context(), args[1])
	if err != nil {
		return err
	}
	if len(res.Diverged) > 0 {
		return &exitError{code: ExitError, msg: fmt.Sprintf("remote fire: %s diverged from the project; run satelle ledger pull %s and resolve it before firing", args[1], args[1])}
	}
	if err := replicationFailure("remote fire", res); err != nil {
		return err
	}
	r, err := b.Client.Remotes.FireRemote(cmd.Context(), &satellepb.FireRemoteRequest{RemoteId: args[0], Project: b.Project, ItemId: args[1]})
	if err != nil {
		return hosted.Describe("RemoteService.FireRemote", err)
	}
	out := cmd.OutOrStdout()
	switch {
	case r.GetPending():
		fmt.Fprintf(out, "queued: %s for %s at position %d\n", args[0], args[1], r.GetPosition())
	default:
		fmt.Fprintf(out, "fired %s for %s: run %s (%s)\n", args[0], args[1], r.GetRunId(), r.GetOutcome())
	}
	if d := r.GetDetail(); d != "" {
		fmt.Fprintln(out, d)
	}
	return nil
}

func remoteStatusCmd() *cobra.Command {
	var wait time.Duration
	var asJSON *bool
	cmd := &cobra.Command{
		Use:   "status <remote-id> <item-or-task>",
		Short: "Show the latest run of the remote for the item; pull its chain once it concluded",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			secrets, withheld, err := takeHeldSecrets(args[0], args[1])
			if err != nil {
				return err
			}
			k, r, err := openKernel()
			if err != nil {
				return err
			}
			defer k.Close()
			if err := sameRuntime(withheld, r); err != nil {
				return err
			}
			def, _, local, err := localRemote(r, args[0])
			if err != nil {
				return err
			}
			show := func(get func(ctx context.Context) (*satellepb.ItemRun, error), pull func(ctx context.Context) (int, error)) error {
				run, err := pollRun(cmd.Context(), wait, get)
				if err != nil {
					return err
				}
				pulled := 0
				if pull != nil && remotenode.RunFinished(run.GetState()) {
					if pulled, err = pull(cmd.Context()); err != nil {
						return err
					}
				}
				if *asJSON {
					return writeJSON(cmd.OutOrStdout(), map[string]any{"state": run.GetState(), "node": run.GetNodeId(),
						"verdict": run.GetVerdict(), "notes": run.GetNotes(), "reason": run.GetReason(), "pulled": pulled})
				}
				printRun(cmd.OutOrStdout(), args[0], args[1], run, pulled)
				return nil
			}
			if local {
				ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
				defer stop()
				cmd.SetContext(ctx)
				o := remotenode.BringBackOptions{Kernel: k, Runs: localRuns(r), Remote: args[0], Item: args[1],
					Definition: def, Docker: provider.DockerLocal{}, Actor: actor(), Out: cmd.ErrOrStderr(), Secrets: secrets}
				return show(func(ctx context.Context) (*satellepb.ItemRun, error) { return remotenode.BringBackLocal(ctx, o) }, nil)
			}
			return withBound(k, r, cmd.ErrOrStderr(), func(b bound) error {
				return show(func(ctx context.Context) (*satellepb.ItemRun, error) {
					run, err := b.Client.Remotes.GetItemRun(ctx, &satellepb.GetItemRunRequest{RemoteId: args[0], ItemId: args[1]})
					if err != nil {
						return nil, hosted.Describe("RemoteService.GetItemRun", err)
					}
					return run, nil
				}, func(ctx context.Context) (int, error) {
					res, err := b.Repl.Pull(ctx, args[1])
					if err != nil {
						return res.Events, err
					}
					return res.Events, replicationFailure("pull", res)
				})
			})
		},
	}
	cmd.Flags().DurationVar(&wait, "wait", 0, "poll until the run concluded or stopped, for at most this long")
	asJSON = jsonFlag(cmd)
	return cmd
}

func remoteStopCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "stop <remote-id> <item-or-task>",
		Short: "End a detached run's node (docker-local or command): stop it, record the run stopped, release its seat",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			secrets, withheld, err := takeHeldSecrets(args[0], args[1])
			if err != nil {
				return err
			}
			k, r, err := openKernel()
			if err != nil {
				return err
			}
			defer k.Close()
			if err := sameRuntime(withheld, r); err != nil {
				return err
			}
			def, _, local, err := localRemote(r, args[0])
			if err != nil {
				return err
			}
			if !local {
				return errors.New("remote stop applies to a remote that runs here (docker-local or command)")
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			run, err := remotenode.StopLocal(ctx, remotenode.BringBackOptions{Kernel: k, Runs: localRuns(r), Remote: args[0], Item: args[1],
				Definition: def, Docker: provider.DockerLocal{}, Actor: actor(), Out: cmd.ErrOrStderr(), Secrets: secrets})
			if err != nil {
				return err
			}
			printRun(cmd.OutOrStdout(), args[0], args[1], run, 0)
			return nil
		},
	}
}

func pollRun(parent context.Context, wait time.Duration, get func(ctx context.Context) (*satellepb.ItemRun, error)) (*satellepb.ItemRun, error) {
	ctx := parent
	if wait > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(parent, wait)
		defer cancel()
	}
	for {
		run, err := get(ctx)
		if err != nil {
			return nil, err
		}
		if wait <= 0 || remotenode.RunFinished(run.GetState()) {
			return run, nil
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("the run is still %s after %s", run.GetState(), wait)
		case <-time.After(statusPoll):
		}
	}
}

func printRun(out io.Writer, remote, itemID string, run *satellepb.ItemRun, pulled int) {
	fmt.Fprintf(out, "%s on %s: %s", remote, itemID, run.GetState())
	if n := run.GetNodeId(); n != "" {
		fmt.Fprintf(out, " (node %s)", n)
	}
	fmt.Fprintln(out)
	if v := run.GetVerdict(); v != "" {
		fmt.Fprintf(out, "verdict: %s\n", v)
	}
	for _, l := range []string{run.GetNotes(), run.GetReason()} {
		if l != "" {
			fmt.Fprintln(out, strings.TrimRight(l, "\n"))
		}
	}
	if pulled > 0 {
		fmt.Fprintf(out, "pulled %d event(s)\n", pulled)
	}
}

func nodeCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "node", Short: "Run as a remote node", Hidden: true}
	cmd.AddCommand(nodeJoinCmd(), nodeRunLocalCmd(), nodeEgressCmd())
	return cmd
}

func nodeEgressCmd() *cobra.Command {
	var subnet, allow string
	var port int
	var ready bool
	cmd := &cobra.Command{
		Use:   "egress --subnet <cidr> --port <n> --allow <hosts>",
		Short: "Serve a docker node's [network] allow-list as its only route out",
		Long: `egress is what a docker node's proxy container runs. It listens only on its
one address inside --subnet (the node's internal network) and forwards a
CONNECT or an absolute http:// request only to a host --allow names. With
--ready it dials that address instead and exits 0 when the proxy answers.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			addrs, err := net.InterfaceAddrs()
			if err != nil {
				return err
			}
			addr, err := egress.ListenAddr(addrs, subnet, port)
			if err != nil {
				return err
			}
			if ready {
				return egress.Probe(addr)
			}
			var hosts []string
			for _, h := range strings.Split(allow, ",") {
				if h = strings.TrimSpace(h); h != "" {
					hosts = append(hosts, h)
				}
			}
			if len(hosts) == 0 {
				return errors.New("--allow names no host")
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			fmt.Fprintf(cmd.ErrOrStderr(), "satelle egress: listening on %s for %s\n", addr, strings.Join(hosts, ","))
			return egress.Serve(ctx, addr, remotedef.Network{Allow: hosts}, cmd.ErrOrStderr())
		},
	}
	cmd.Flags().StringVar(&subnet, "subnet", "", "the node's internal network, as a CIDR")
	cmd.Flags().IntVar(&port, "port", provider.EgressPort, "the port to listen on")
	cmd.Flags().StringVar(&allow, "allow", "", "the hosts the node may reach, comma-separated")
	cmd.Flags().BoolVar(&ready, "ready", false, "dial the proxy's address and exit 0 when it answers")
	_ = cmd.MarkFlagRequired("subnet")
	return cmd
}

func nodeJoinCmd() *cobra.Command {
	var server, node, dir string
	var noSetup bool
	cmd := &cobra.Command{
		Use:   "join",
		Short: "Join satelle-server as the node it started, run its work and report back",
		Long: `join is what a started node runs. The node id and server come from flags or
` + provider.EnvNodeID + ` and ` + provider.EnvServer + `; the node token only from ` + provider.EnvNodeToken + `.
It exits 0 when the run concluded accepting, 2 when it concluded rejecting.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if dir == "" {
				home, err := os.UserHomeDir()
				if err != nil {
					return err
				}
				dir = filepath.Join(home, strings.TrimPrefix(remotenode.NodeRoot, "~/"))
			}
			out, err := remotenode.Join(cmd.Context(), remotenode.JoinOptions{
				Server: server, NodeID: node, Token: os.Getenv(provider.EnvNodeToken), Dir: dir,
				NoSetup: noSetup, Log: cmd.ErrOrStderr(), Version: buildinfo.Version,
			})
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "concluded %s: %s\n", out.Verdict, out.Notes)
			if out.Verdict != kernel.VerdictAccept {
				return &exitError{code: ExitBlocked, msg: "the run concluded " + out.Verdict, quiet: true}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&server, "server", os.Getenv(provider.EnvServer), "satelle-server (default $"+provider.EnvServer+")")
	cmd.Flags().StringVar(&node, "node", os.Getenv(provider.EnvNodeID), "the node id (default $"+provider.EnvNodeID+")")
	cmd.Flags().StringVar(&dir, "dir", "", "the node's working root (default "+remotenode.NodeRoot+")")
	cmd.Flags().BoolVar(&noSetup, "no-setup", false, "skip [setup]: the provider already ran it")
	return cmd
}

func nodeRunLocalCmd() *cobra.Command {
	var dir string
	var progress, detach bool
	cmd := &cobra.Command{
		Use:   "run-local",
		Short: "Run the local node a docker-local fire started, from the files it handed over",
		Long: `run-local is what a docker-local node runs in its container. It reads its
definition, substrate, run and the item's chain from <dir>/in, drives the item
and writes its outcome to <dir>/out; the starter copies the chain back. It
exits 0 when the run concluded accepting, 2 when it concluded rejecting. With
--detach it starts that run in its own session, hands it its stdin, and exits
0 once the run has started; the run writes its log and exit status to
<dir>/out/node.log and <dir>/out/exit.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if detach {
				self, err := os.Executable()
				if err != nil {
					return err
				}
				abs, err := filepath.Abs(dir)
				if err != nil {
					return err
				}
				return remotenode.StartDetachedRun(remotenode.StartDetachedOptions{Dir: abs, Self: self, Progress: progress,
					Stdin: cmd.InOrStdin(), Out: cmd.OutOrStdout()})
			}
			out, err := remotenode.RunLocal(cmd.Context(), remotenode.LocalOptions{Dir: dir, Log: cmd.ErrOrStderr(), Version: buildinfo.Version, Secrets: cmd.InOrStdin(), Progress: progress})
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "concluded %s: %s\n", out.Verdict, out.Notes)
			if out.Verdict != kernel.VerdictAccept {
				return &exitError{code: ExitBlocked, msg: "the run concluded " + out.Verdict, quiet: true}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&dir, "dir", remotenode.LocalNodeDir, "the node's root")
	cmd.Flags().BoolVar(&progress, "progress", false, "write the step the node last started to <dir>/out/progress; refused when the definition declares [secrets]")
	cmd.Flags().BoolVar(&detach, "detach", false, "start the run in its own session, hand it this command's stdin, and return once it has started")
	return cmd
}

func collectCmd(kind string) *cobra.Command {
	var branch, base string
	var asJSON *bool
	cmd := &cobra.Command{
		Use:   "collect <id> --branch <b>",
		Short: "Record the branch a step's work came back on; its gates judge that branch",
		Long: `collect reads the branch (a local branch, or origin/<b> once fetched) and records
on the ledger its commit and its merge base with the base branch: --base <ref>,
else origin/main, else the item's recorded base. HEAD is never used, so the base
is the same whichever tree collect runs in. From then on the item's gates judge
the diff from that base to that commit. A branch that adds nothing over that
base is refused. collect never changes the repository: merging the branch, if
the workflow needs it, is a step's work.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			k, _, err := openKernel()
			if err != nil {
				return err
			}
			defer k.Close()
			if _, err := getItem(k, kind, args[0]); err != nil {
				return err
			}
			c, err := k.Collect(args[0], branch, base, actor())
			if err != nil {
				return err
			}
			if *asJSON {
				return writeJSON(cmd.OutOrStdout(), c)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "collected %s at %s (base %s from %s) on %s\n", c.Branch, short(c.Commit), short(c.Base), c.BaseRef, args[0])
			return nil
		},
	}
	cmd.Flags().StringVar(&branch, "branch", "", "the branch the work came back on")
	cmd.Flags().StringVar(&base, "base", "", "the ref the branch's diff base is taken from: its merge base with that ref, resolved now (default origin/main, else the item's recorded base)")
	_ = cmd.MarkFlagRequired("branch")
	asJSON = jsonFlag(cmd)
	return cmd
}

func withRemote(k *kernel.Kernel, r repo) (func(), error) {
	p, closeFn, ok, err := hostedPlacer(k, r)
	if err != nil || !ok {
		return func() {}, err
	}
	k.Remote = p
	return closeFn, nil
}

func hostedPlacer(k *kernel.Kernel, r repo) (remotenode.Placer, func(), bool, error) {
	b, ok, err := loadBinding(r)
	if err != nil || !ok {
		return remotenode.Placer{}, func() {}, false, err
	}
	c, err := dial(b.Server)
	if err != nil {
		return remotenode.Placer{}, func() {}, false, err
	}
	repl := newReplicator(k, devFor(k, c, b.Project), os.Stderr)
	return remotenode.Placer{Client: c, Project: b.Project, Repl: repl}, func() { c.Close() }, true, nil
}
