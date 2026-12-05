package cli

import (
	"fmt"

	"github.com/spf13/cobra"
)

func requestActionedCmd() *cobra.Command {
	var answer string
	cmd := &cobra.Command{
		Use:   "actioned <request> --answer <answered event id>",
		Short: "Mark, from an agent session, that the request's answer has been acted on",
		Long: `Append request.actioned to the chain of the request's item, naming the
request, the request.answered event acted on (--answer, answered_event on the
request's row) and the session; the event's origin records who marked it. The
request's status becomes actioned, and its answer can no longer change: answer,
relay and independent are refused naming the actioned event. Until then the
person may change their answer, and the latest answer holds.

It is checked and written on the same chain tail as the request's other
events, and prints actioned <id>: <answer> (answer <event>). A request whose
class declares [act] may be marked actioned like any other.

Refused, appending nothing: no --answer, no named session (--session or
SATELLE_SESSION), no satelle login, a request that is not answered (open or
withdrawn), a request already actioned (naming the actioned event), an event
that is not an answer of the request, and an answer older than the latest
(naming the newer answer event). The edit gate does not refuse this verb. See
satelle help requests.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			k, _, err := openKernel()
			if err != nil {
				return err
			}
			defer k.Close()
			r, err := k.ActionRequest(args[0], answer, sessionFromEnv(), actor())
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "actioned %s: %s (answer %s)\n", r.ID, answerLabel(r), r.ActionedAnswer)
			return nil
		},
	}
	cmd.Flags().StringVar(&answer, "answer", "", "the request.answered event id acted on, answered_event on the request's row (required)")
	return cmd
}
