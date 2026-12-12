package cli

import (
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/bobmcallan/satelle/internal/hosted"
	"github.com/bobmcallan/satelle/internal/wire/satellepb"
)

func agentCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "agent",
		Short: "Create a satelle.dev agent or trust a CI workload identity for it (AgentService)",
		Long: `agent create makes a satelle.dev agent in a satelle.dev workspace, granted
projects, and read-only, sync or story-list, for a time to live in days.
agent trust trusts a CI job's workload identity token (issuer, subject,
audience) for a read-only agent, so the job reads the ledger by OIDC with no
agent token at all.

Both verbs need a satelle.dev workspace admin, signed in with 'satelle login';
satelle.dev refuses anyone else (PERMISSION_DENIED) and states every other
rule. satelle.dev returns the agent's token once; agent create prints no token
unless --show-token is given, and never stores it.

This is not 'satelle agents', which installs harness hook files.`,
	}
	cmd.AddCommand(agentCreateCmd(), agentTrustCmd())
	return cmd
}

func agentClientCmd(cmd *cobra.Command, call func(cmd *cobra.Command, c *hosted.Client, args []string) error) *cobra.Command {
	var server string
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		srv, err := projectServer(server)
		if err != nil {
			return err
		}
		c, err := dial(srv)
		if err != nil {
			return err
		}
		defer c.Close()
		return call(cmd, c, args)
	}
	cmd.Flags().StringVar(&server, "server", "", "satelle.dev server (default this repo's binding, else the global server)")
	return cmd
}

func requireFlags(flags ...[2]string) error {
	for _, f := range flags {
		if strings.TrimSpace(f[1]) == "" {
			return fmt.Errorf("--%s is required", f[0])
		}
	}
	return nil
}

func agentGrants(a *satellepb.Agent) string {
	var g []string
	if a.GetReadOnly() {
		g = append(g, "read-only")
	}
	if a.GetSync() {
		g = append(g, "sync")
	}
	if a.GetStoryList() {
		g = append(g, "story-list")
	}
	if len(g) == 0 {
		return "no grants"
	}
	return strings.Join(g, ", ")
}

func agentCreateCmd() *cobra.Command {
	var workspace string
	var projects []string
	var readOnly, sync, storyList, showToken bool
	var ttlDays int32
	var asJSON *bool
	cmd := agentClientCmd(&cobra.Command{
		Use:   "create <name> --workspace W --project P [--read-only] [--sync] [--story-list] [--ttl-days N] [--show-token] [--server URL] [--json]",
		Short: "Create a satelle.dev agent in a satelle.dev workspace you administer (AgentService.CreateAgent)",
		Long: `Creates an agent named <name> in satelle.dev workspace W, granted projects P
(ids or slugs), read-only or sync and story-list, for --ttl-days days (0 takes
satelle.dev's default). Prints the agent's id, grants and expiry. satelle.dev
returns the agent's token once: it is printed only with --show-token and never
stored. Needs a satelle.dev workspace admin; every refusal is printed as
satelle.dev states it.`,
		Args: cobra.ExactArgs(1),
	}, func(cmd *cobra.Command, c *hosted.Client, args []string) error {
		if err := requireFlags([2]string{"workspace", workspace}); err != nil {
			return err
		}
		r, err := c.Agents.CreateAgent(cmd.Context(), &satellepb.CreateAgentRequest{
			Workspace: workspace, Name: strings.TrimSpace(args[0]), Projects: projects,
			Sync: sync, StoryList: storyList, ReadOnly: readOnly, TtlDays: ttlDays,
		})
		if err != nil {
			return hosted.Describe("agent create", err)
		}
		a := r.GetAgent()
		expires := a.GetExpiresAt().AsTime().UTC().Format(time.RFC3339)
		if *asJSON {
			out := map[string]any{
				"id": a.GetId(), "name": a.GetName(), "workspace": a.GetWorkspace(), "projects": a.GetProjects(),
				"read_only": a.GetReadOnly(), "sync": a.GetSync(), "story_list": a.GetStoryList(), "expires_at": expires,
			}
			if showToken {
				out["token"] = r.GetToken()
			}
			return writeJSON(cmd.OutOrStdout(), out)
		}
		fmt.Fprintf(cmd.OutOrStdout(), "created agent %s (%s) in satelle.dev workspace %s: projects %s, %s, expires %s\n",
			a.GetId(), a.GetName(), a.GetWorkspace(), strings.Join(a.GetProjects(), ","), agentGrants(a), expires)
		if showToken {
			fmt.Fprintf(cmd.OutOrStdout(), "token: %s\n", r.GetToken())
		}
		return nil
	})
	cmd.Flags().StringVar(&workspace, "workspace", "", "the satelle.dev workspace (id) the agent is made in")
	cmd.Flags().StringArrayVar(&projects, "project", nil, "a project (id or slug) of that satelle.dev workspace to grant; repeat for more")
	cmd.Flags().BoolVar(&readOnly, "read-only", false, "the agent reads its projects' items and refuses every write; not with --sync or --story-list")
	cmd.Flags().BoolVar(&sync, "sync", false, "the agent pushes and pulls its projects' ledgers")
	cmd.Flags().BoolVar(&storyList, "story-list", false, "the agent is granted the satelle.dev workspace's story list")
	cmd.Flags().Int32Var(&ttlDays, "ttl-days", 0, "the agent's lifetime in days (0 takes satelle.dev's default)")
	cmd.Flags().BoolVar(&showToken, "show-token", false, "print the agent's token, which satelle.dev returns once; it is never stored")
	asJSON = jsonFlag(cmd)
	return cmd
}

func agentTrustCmd() *cobra.Command {
	var workspace, issuer, subject, audience string
	var asJSON *bool
	cmd := agentClientCmd(&cobra.Command{
		Use:   "trust <agent> --workspace W --issuer I --subject S --audience A [--server URL] [--json]",
		Short: "Trust a CI workload identity for a read-only satelle.dev agent (AgentService.TrustAgent)",
		Long: `Trusts a CI job's workload identity token for the read-only agent <agent> (its
id, or a name exactly one live agent of satelle.dev workspace W holds): the
token's issuer I, subject S and audience A. Prints the trust satelle.dev
stored. Needs a satelle.dev workspace admin; every refusal is printed as
satelle.dev states it.`,
		Args: cobra.ExactArgs(1),
	}, func(cmd *cobra.Command, c *hosted.Client, args []string) error {
		if err := requireFlags([2]string{"workspace", workspace}, [2]string{"issuer", issuer}, [2]string{"subject", subject}, [2]string{"audience", audience}); err != nil {
			return err
		}
		tr, err := c.Agents.TrustAgent(cmd.Context(), &satellepb.TrustAgentRequest{
			Workspace: workspace, Agent: strings.TrimSpace(args[0]), Issuer: issuer, Subject: subject, Audience: audience,
		})
		if err != nil {
			return hosted.Describe("agent trust", err)
		}
		if *asJSON {
			return writeJSON(cmd.OutOrStdout(), map[string]any{
				"id": tr.GetId(), "agent": tr.GetAgent(), "workspace": tr.GetWorkspace(), "issuer": tr.GetIssuer(),
				"subject": tr.GetSubject(), "audience": tr.GetAudience(), "created_at": tr.GetCreatedAt().AsTime().UTC().Format(time.RFC3339),
			})
		}
		fmt.Fprintf(cmd.OutOrStdout(), "trusted agent %s: issuer %s, subject %s, audience %s (trust %s)\n",
			tr.GetAgent(), tr.GetIssuer(), tr.GetSubject(), tr.GetAudience(), tr.GetId())
		return nil
	})
	cmd.Flags().StringVar(&workspace, "workspace", "", "the satelle.dev workspace (id) the agent is in")
	cmd.Flags().StringVar(&issuer, "issuer", "", "the CI token issuer, an https url")
	cmd.Flags().StringVar(&subject, "subject", "", "the sub claim the job's token carries")
	cmd.Flags().StringVar(&audience, "audience", "", "the aud claim the job's token carries")
	asJSON = jsonFlag(cmd)
	return cmd
}
