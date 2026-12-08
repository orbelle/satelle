package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/bobmcallan/satelle/internal/item"
)

func requestRelayCmd() *cobra.Command {
	var option, text, comment, source, link string
	var version int
	cmd := &cobra.Command{
		Use:   "relay <request> (--option <option id> | --text <text>) --source <label> [--link <url>] [--comment <text>] [--version <n>]",
		Short: "Record, from an agent session, the answer the person gave elsewhere",
		Long: `Append request.answered with proof relayed: the agent session passes on the
choice the person made where they work (a chat, the MCP, Slack), naming that
place with --source, a free label, and optionally --link, a pointer to it.
Both are stored as given; the binary has no provider-specific rule.

--option, --text, --comment and --version are as for satelle request answer. answered_by
is the signed-in identity and the event names the session.

Accepted only where the request's stamped kinds (its class's accept, person
and relayed by default) include relayed. The addressee check of request answer does
not apply: the agent records on the person's behalf, and the class's policy,
not the identity, is the safeguard.

A relayed answer may change an answered request's answer as request answer
does: the latest answer before request.actioned holds, and a class that
declares [act] keeps its first answer.

Refused, appending nothing: a kind the request does not accept (naming,
when the class now accepts it, that the request is withdrawn and re-opened),
a request withdrawn or actioned, a further answer under a class that declares act, a
stale body version, an empty --source, no named session (--session or
SATELLE_SESSION), and no satelle login. See satelle help requests.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			k, _, err := openKernel()
			if err != nil {
				return err
			}
			defer k.Close()
			r, err := k.RelayAnswer(args[0], option, text, comment, source, link, sessionFromEnv(), changedInt(cmd, "version", version), actor())
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "relayed %s: %s (relayed %s)\n", r.ID, answerLabel(r), r.AnsweredSource)
			return nil
		},
	}
	answerFlags(cmd, &option, &text, &comment, &version)
	cmd.Flags().StringVar(&source, "source", "", "where the person gave the answer, a free label such as chat, mcp or slack (required)")
	cmd.Flags().StringVar(&link, "link", "", "a link to where the person gave the answer (optional)")
	return cmd
}

func requestIndependentCmd() *cobra.Command {
	var option, text, comment, reasoning string
	var version int
	cmd := &cobra.Command{
		Use:   "independent <request> (--option <option id> | --text <text>) --reasoning <attachment> [--comment <text>] [--version <n>]",
		Short: "Record, from an agent session, an independent agent's answer and its reasoning",
		Long: `Append request.answered with proof independent: an agent that is not the
requester answers from its own reading, naming with --reasoning an attachment
already on the request's item that holds its reasoning.

--option, --text, --comment and --version are as for satelle request answer. answered_by
is the signed-in identity and the event names the session.

Accepted only where the request's stamped kinds (its class's accept, person
and relayed by default) include independent. The addressee check of request answer
does not apply: the class's policy, not the identity, is the safeguard.

An independent answer may change an answered request's answer as request
answer does: the latest answer before request.actioned holds, and a class that
declares [act] keeps its first answer.

Refused, appending nothing: a kind the request does not accept (naming,
when the class now accepts it, that the request is withdrawn and re-opened),
a request withdrawn or actioned, a further answer under a class that declares act, a
stale body version, a --reasoning attachment not on the request's
item, no named session (--session or SATELLE_SESSION), and no satelle login.
See satelle help requests.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			k, _, err := openKernel()
			if err != nil {
				return err
			}
			defer k.Close()
			r, err := k.IndependentAnswer(args[0], option, text, comment, reasoning, sessionFromEnv(), changedInt(cmd, "version", version), actor())
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "answered %s: %s (independent %s)\n", r.ID, answerLabel(r), r.AnsweredReasoning)
			return nil
		},
	}
	answerFlags(cmd, &option, &text, &comment, &version)
	cmd.Flags().StringVar(&reasoning, "reasoning", "", "the name of an attachment on the request's item that holds the reasoning (required)")
	return cmd
}

func answerFlags(cmd *cobra.Command, option, text, comment *string, version *int) {
	cmd.Flags().StringVar(option, "option", "", "an option id from the request's options; "+item.Acknowledge+" acknowledges a request with no options; "+item.RejectAll+" rejects all")
	cmd.Flags().StringVar(text, "text", "", "a free-text answer, for a class with answer = \"text\"")
	commentFlag(cmd, comment)
	cmd.Flags().IntVar(version, "version", 0, "the body version answered, as body_version on the request's row; omitted, the answer is recorded with the current version")
}

func commentFlag(cmd *cobra.Command, comment *string) {
	cmd.Flags().StringVar(comment, "comment", "", "why: a comment recorded with the answer, for an option or reject (optional)")
}

func changedInt(cmd *cobra.Command, name string, v int) *int {
	if !cmd.Flags().Changed(name) {
		return nil
	}
	return &v
}

func answerLabel(r item.Request) string {
	if r.AnswerOption != "" {
		return r.AnswerOption
	}
	return "text"
}
