package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/spf13/cobra"

	ckout "github.com/bobmcallan/satelle/internal/checkout"
	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/hosted"
	"github.com/bobmcallan/satelle/internal/kernel"
	"github.com/bobmcallan/satelle/internal/wire/satellepb"
)

const bindingFile = "project.toml"

type binding struct {
	Server        string     `toml:"server"`
	Project       string     `toml:"project"`
	Slug          string     `toml:"slug"`
	Workspace     string     `toml:"workspace,omitempty"`
	WorkspaceKind string     `toml:"workspace_kind,omitempty"`
	Identity      string     `toml:"identity,omitempty"`
	Repositories  boundRepos `toml:"repositories,omitempty"`
}

func workspaceOf(ctx context.Context, c *hosted.Client, p *satellepb.Project) (id, kind string, ok bool) {
	id = strings.TrimSpace(p.GetTeamId())
	if id == "" {
		return "", "", false
	}
	resp, err := c.Workspaces.ListWorkspaces(ctx, &satellepb.ListWorkspacesRequest{})
	if err != nil {
		return "", "", false
	}
	for _, w := range resp.GetWorkspaces() {
		if w.GetId() == id && strings.TrimSpace(w.GetKind()) != "" {
			return id, strings.TrimSpace(w.GetKind()), true
		}
	}
	return "", "", false
}

type boundRepos string

func newBoundRepos(repos []string) boundRepos { return boundRepos(strings.Join(repos, "\n")) }

func (l boundRepos) List() []string {
	if l == "" {
		return nil
	}
	return strings.Split(string(l), "\n")
}

func (l boundRepos) MarshalTOML() ([]byte, error) { return json.Marshal(l.List()) }

func (l *boundRepos) UnmarshalTOML(v any) error {
	items, ok := v.([]any)
	if !ok {
		return errors.New("repositories: not an array")
	}
	repos := make([]string, 0, len(items))
	for _, it := range items {
		r, ok := it.(string)
		if !ok {
			return errors.New("repositories: not an array of strings")
		}
		if r = strings.TrimSpace(r); r != "" && !strings.Contains(r, "\n") {
			repos = append(repos, r)
		}
	}
	*l = newBoundRepos(repos)
	return nil
}

func repositoriesOf(p *satellepb.Project) boundRepos {
	var out []string
	for _, rb := range p.GetRepositories() {
		if r := strings.TrimSpace(rb.GetRepository()); r != "" && !strings.Contains(r, "\n") {
			out = append(out, r)
		}
	}
	return newBoundRepos(out)
}

func stampBinding(b *binding, prev binding, repos boundRepos, id, kind string, ok bool, me string) {
	b.Repositories = repos
	if ok {
		b.Workspace, b.WorkspaceKind = id, kind
	} else {
		b.Workspace, b.WorkspaceKind = prev.Workspace, prev.WorkspaceKind
	}
	b.Identity = prev.Identity
	if me = strings.TrimSpace(me); me != "" {
		b.Identity = me
	}
}

func teamBound(r repo) bool {
	b, ok, err := loadBinding(r)
	return err == nil && ok && b.WorkspaceKind == kernel.WorkspaceTeam
}

func refreshWorkspace(ctx context.Context, r repo, c *hosted.Client) {
	prev, ok, err := loadBinding(r)
	if err != nil || !ok {
		return
	}
	p, err := c.Projects.GetProject(ctx, &satellepb.GetProjectRequest{Project: prev.Project})
	if err != nil {
		return
	}
	next := prev
	id, kind, confirmed := workspaceOf(ctx, c, p)
	stampBinding(&next, prev, repositoriesOf(p), id, kind, confirmed, ckout.SignedInIdentity())
	if next != prev {
		_ = saveBinding(r, next)
	}
}

func loadBinding(r repo) (binding, bool, error) {
	var b binding
	_, err := toml.DecodeFile(filepath.Join(r.Runtime, bindingFile), &b)
	if errors.Is(err, os.ErrNotExist) {
		return b, false, nil
	}
	if err != nil {
		return b, false, err
	}
	return b, b.Project != "", nil
}

func saveBinding(r repo, b binding) error {
	if err := os.MkdirAll(r.Runtime, 0o755); err != nil {
		return err
	}
	f, err := os.Create(filepath.Join(r.Runtime, bindingFile))
	if err != nil {
		return err
	}
	if err := toml.NewEncoder(f).Encode(b); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func projectServer(flag string) (string, error) {
	if strings.TrimSpace(flag) == "" {
		r, err := findRepo("")
		if errors.Is(err, config.ErrNodeHint) {
			return "", err
		}
		if err == nil {
			if b, ok, _ := loadBinding(r); ok && b.Server != "" {
				return b.Server, nil
			}
		}
	}
	return resolveServer(flag)
}

func projectCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "project",
		Short: "This machine's projects (repos or directories) and the satelle.dev project each is bound to",
		Long: `A project is a repo or directory: add, remove and list this machine's projects
(satelled shows them). Each is bound to at most one satelle.dev project: bind,
create and show work with satelle.dev. A workspace is a collection of projects
on satelle.dev (satelle workspace list). See satelle help projects.`,
	}
	var server string
	withClient := func(fn func(cmd *cobra.Command, args []string, srv string, c *hosted.Client) error) func(*cobra.Command, []string) error {
		return func(cmd *cobra.Command, args []string) error {
			srv, err := projectServer(server)
			if err != nil {
				return err
			}
			c, err := dial(srv)
			if err != nil {
				return err
			}
			defer c.Close()
			return fn(cmd, args, srv, c)
		}
	}

	bind := func(cmd *cobra.Command, srv string, c *hosted.Client, p *satellepb.Project) error {
		r, err := findRepo("")
		if err != nil {
			return err
		}
		prev, _, err := loadBinding(r)
		if err != nil {
			return err
		}
		b := binding{Server: hosted.Normalize(srv), Project: p.GetId(), Slug: p.GetSlug()}
		id, kind, ok := workspaceOf(cmd.Context(), c, p)
		stampBinding(&b, prev, repositoriesOf(p), id, kind, ok, ckout.SignedInIdentity())
		if prev.WorkspaceKind == kernel.WorkspaceTeam && b.WorkspaceKind != kernel.WorkspaceTeam {
			if s := sessionFromEnv(); s != "" {
				return fmt.Errorf("this repo's binding records a team workspace; an agent session (%s) may not rebind it to a project outside one: run satelle project bind from your own terminal", s)
			}
		}
		if err := saveBinding(r, b); err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Bound this repo to %s (%s) on %s.\n", p.GetSlug(), p.GetId(), srv)
		switch {
		case ok:
			fmt.Fprintf(cmd.OutOrStdout(), "Workspace %s (%s).\n", b.Workspace, b.WorkspaceKind)
		case b.WorkspaceKind != "":
			fmt.Fprintf(cmd.OutOrStdout(), "workspace kind not confirmed by satelle.dev; kept %q from the previous binding; the next sync pass refreshes it\n", b.WorkspaceKind)
		default:
			fmt.Fprintln(cmd.OutOrStdout(), "workspace kind not confirmed by satelle.dev and not recorded; the next sync pass records it")
		}
		path, err := repoArg(nil)
		if err != nil {
			return err
		}
		return addLocalProject(cmd, path)
	}

	bindCmd := &cobra.Command{
		Use:   "bind <project>",
		Short: "Bind this repo to a project (id or slug); recorded on this machine only",
		Long: `Bind this repo to a satelle.dev project (id or slug): bind records the binding
on this machine and adds the repo to this machine's projects, then returns. It
contacts no ledger store itself: satelle ledger follow (satelle-follow.service)
syncs the bound repo within seconds, and satelle-sync.timer's pass is the
fallback that skips a project follow is connected for, or whose server
follow records in backoff until that backoff period ends (see satelle help
ledger-store). With [ledger] store = "local" nothing replicates.`,
		Args: cobra.ExactArgs(1),
		RunE: withClient(func(cmd *cobra.Command, args []string, srv string, c *hosted.Client) error {
			p, err := c.Projects.GetProject(cmd.Context(), &satellepb.GetProjectRequest{Project: args[0]})
			if err != nil {
				return hosted.Describe("project bind", err)
			}
			return bind(cmd, srv, c, p)
		}),
	}

	var name, workspace string
	var doBind bool
	createCmd := &cobra.Command{
		Use:   "create <slug>",
		Short: "Create a project",
		Args:  cobra.ExactArgs(1),
		RunE: withClient(func(cmd *cobra.Command, args []string, srv string, c *hosted.Client) error {
			p, err := c.Projects.CreateProject(cmd.Context(), &satellepb.CreateProjectRequest{Slug: args[0], Name: name, WorkspaceId: workspace})
			if err != nil {
				return hosted.Describe("project create", err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Created %s (%s).\n", p.GetSlug(), p.GetId())
			if doBind {
				return bind(cmd, srv, c, p)
			}
			return nil
		}),
	}
	createCmd.Flags().StringVar(&name, "name", "", "display name (default the slug)")
	createCmd.Flags().StringVar(&workspace, "workspace", "", "satelle.dev workspace id (see 'satelle workspace list'; default the server's choice)")
	createCmd.Flags().BoolVar(&doBind, "bind", false, "bind this repo to the new project")

	var listJSON *bool
	var hostedList bool
	listHosted := withClient(func(cmd *cobra.Command, _ []string, _ string, c *hosted.Client) error {
		resp, err := c.Projects.ListProjects(cmd.Context(), &satellepb.ListProjectsRequest{})
		if err != nil {
			return hosted.Describe("project list", err)
		}
		if *listJSON {
			return writeJSON(cmd.OutOrStdout(), resp.GetProjects())
		}
		bound := ""
		r, err := findRepo("")
		if errors.Is(err, config.ErrNodeHint) {
			return err
		}
		if err == nil {
			if b, ok, _ := loadBinding(r); ok {
				bound = b.Project
			}
		}
		tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "\tSLUG\tID\tNAME\tROLE")
		for _, p := range resp.GetProjects() {
			mark := ""
			if p.GetId() == bound {
				mark = "*"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", mark, p.GetSlug(), p.GetId(), p.GetName(), p.GetRole())
		}
		return tw.Flush()
	})
	listCmd := &cobra.Command{
		Use:   "list",
		Short: "List this machine's projects (--hosted: the satelle.dev projects you belong to)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if hostedList {
				return listHosted(cmd, args)
			}
			if cmd.Flags().Changed("server") {
				return errors.New("--server applies to the satelle.dev listing; add --hosted")
			}
			projects, err := localProjects()
			if err != nil {
				return err
			}
			if *listJSON {
				return writeJSON(cmd.OutOrStdout(), projects)
			}
			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 2, 2, ' ', 0)
			fmt.Fprintln(tw, "STATE\tNAME\tBOUND\tPATH")
			for _, p := range projects {
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", p.State, p.Name, p.Bound, p.Path)
			}
			return tw.Flush()
		},
	}
	listCmd.Flags().BoolVar(&hostedList, "hosted", false, "list the satelle.dev projects you belong to")
	listJSON = jsonFlag(listCmd)

	showCmd := &cobra.Command{
		Use:   "show [project]",
		Short: "Show a project (default the one this repo is bound to)",
		Args:  cobra.MaximumNArgs(1),
		RunE: withClient(func(cmd *cobra.Command, args []string, srv string, c *hosted.Client) error {
			ref := ""
			if len(args) == 1 {
				ref = args[0]
			} else {
				r, err := findRepo("")
				if err != nil {
					return err
				}
				b, ok, err := loadBinding(r)
				if err != nil {
					return err
				}
				if !ok {
					return errNotBound
				}
				ref = b.Project
			}
			p, err := c.Projects.GetProject(cmd.Context(), &satellepb.GetProjectRequest{Project: ref})
			if err != nil {
				return hosted.Describe("project show", err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "slug:   %s\nid:     %s\nname:   %s\nrole:   %s\nserver: %s\n", p.GetSlug(), p.GetId(), p.GetName(), p.GetRole(), srv)
			for _, b := range p.GetRepositories() {
				fmt.Fprintf(cmd.OutOrStdout(), "repo:   %s (installation %d)\n", b.GetRepository(), b.GetInstallationId())
			}
			return nil
		}),
	}
	pinCmd := pinOriginCmd(&server)
	for _, c := range []*cobra.Command{bindCmd, createCmd, listCmd, showCmd, pinCmd} {
		c.Flags().StringVar(&server, "server", "", "satelle.dev server URL")
	}
	cmd.AddCommand(bindCmd, createCmd, listCmd, showCmd, pinCmd)
	cmd.AddCommand(projectLocalCmds()...)
	return cmd
}

var errNotBound = errors.New("this repo is not bound to a project; run `satelle project bind <project>`")

func pinOriginCmd(server *string) *cobra.Command {
	var replace bool
	cmd := &cobra.Command{
		Use:   "pin-origin [--replace]",
		Short: "Override the declared origin of this factory's gated moves (a person's verb)",
		Long: `Only a factory checks its origin. A gated move on the factory's own items
proves origin/main against the origin declared in its tracked
.satelle/satelle.toml as [repo] origin, read as committed on main (never from
a branch), and reads its gates from that commit's .satelle. A move is refused,
naming both origins, when remote.origin.url differs from the declaration. A
delivery item in a target repository is never checked: its moves read the
factory's rules committed on main and consult no origin pin. A factory with no
declaration is never refused for it: its moves read the .satelle committed on
main, and satelle doctor shows the missing line as optional information with
no fix.

This command is the person-only override: it pins this repository's origin in
satelle's runtime, outside the repository, and that pin outranks the
declaration. Only a person pins: the command refuses any named agent session
(SATELLE_SESSION or --session). A URL with credentials, a query or a fragment
is never pinned. When the repository is bound to a satelle.dev project, the
origin must be one of the project's repositories. --replace changes an
existing pin. See satelle help workflows.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := kernel.OriginPinSession(sessionFromEnv()); err != nil {
				return err
			}
			r, err := findRepo("")
			if err != nil {
				return err
			}
			var allowed func(string) (string, error)
			if b, ok, err := loadBinding(r); err != nil {
				return err
			} else if ok {
				allowed = func(origin string) (string, error) {
					return boundRepository(cmd.Context(), *server, b.Project, origin)
				}
			}
			old, pin, err := kernel.PinOrigin(kernel.PinRequest{
				Runtime: r.Runtime, Top: filepath.Dir(r.DataDir), Session: sessionFromEnv(),
				Replace: replace, Allowed: allowed, Now: time.Now(),
			})
			if err != nil {
				return err
			}
			was := "none"
			if old.Origin != "" {
				was = old.Origin
			}
			fmt.Fprintf(cmd.OutOrStdout(), "pinned origin %s (was %s); this person's pin overrides the declared origin\n", pin.Origin, was)
			return nil
		},
	}
	cmd.Flags().BoolVar(&replace, "replace", false, "replace an existing pin")
	return cmd
}

func boundRepository(ctx context.Context, server, project, origin string) (string, error) {
	srv, err := projectServer(server)
	if err != nil {
		return "", err
	}
	c, err := dial(srv)
	if err != nil {
		return "", err
	}
	defer c.Close()
	p, err := c.Projects.GetProject(ctx, &satellepb.GetProjectRequest{Project: project})
	if err != nil {
		return "", hosted.Describe("project pin-origin", err)
	}
	var names []string
	for _, b := range p.GetRepositories() {
		repo := strings.ToLower(b.GetRepository())
		if origin == "github.com/"+repo {
			return b.GetRepository(), nil
		}
		names = append(names, b.GetRepository())
	}
	return "", fmt.Errorf("origin %s is not a repository of the bound project %s (its repositories: %s); pin the origin of one of them", origin, project, strings.Join(names, ", "))
}
