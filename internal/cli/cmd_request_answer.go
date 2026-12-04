package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/workflow"
)

func requestAnswerCmd() *cobra.Command {
	var option, text string
	var version int
	cmd := &cobra.Command{
		Use:   "answer <request> (--option <option id> | --text <text>) [--version <n>]",
		Short: "Answer an open request, as the person it is addressed to",
		Long: `Append request.answered to the chain of the request's item, naming the
request, the answer and the proof of who answered; the first answer holds.

--option names an option id from the request body's JSON options, the ids the
herdr Approvals tab shows; reject all is --option reject and is valid for every
request. A request whose body lists no options (an action or approval
performed outside satelle) takes --option ack, the person performed it, or
--option reject. A class with answer = "text" takes --text instead.

--version names the body version the person saw (body_version on the
request's row, or the body version line of request get). An older version
than the current one is refused, naming the newer amendment's version and
time; nothing is appended and the request stays open. Omitted, the answer is
recorded with the current version. request.answered records the version
either way, and the answer is checked and written on the same chain tail, so
an amendment that lands while the answer is made is refused the same way.

The class's proof sets how the person is proven. terminal: the person retypes
the request id on the controlling terminal, as satelle story record does, and
with no terminal the answer is refused. unverified (the default): any answer
the edit gate lets through, marked unverified on the ledger and in the list.

Refused: a request not open (withdrawn or already answered), a body version
that is not the current one, an identity
outside its addressee, a named session, and no satelle login. The edit gate
refuses this verb in agent sessions as a best-effort guard, at parity with
satelle story record. See satelle help requests.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			k, _, err := openKernel()
			if err != nil {
				return err
			}
			defer k.Close()
			var seen *int
			if cmd.Flags().Changed("version") {
				seen = &version
			}
			r, c, err := k.CheckAnswer(args[0], option, text, sessionFromEnv(), seen)
			if err != nil {
				return err
			}
			answer := option
			if option == "" {
				answer = "free text"
			}
			retyped := false
			if c.ProofKind() == workflow.ProofTerminal {
				prompt := fmt.Sprintf("Answering request %s on %s with %s. Type the request id to confirm: ", r.ID, r.Item, answer)
				if err := retypeOnTerminal(prompt, r.ID, "nothing answered"); err != nil {
					return err
				}
				retyped = true
			}
			r, err = k.AnswerRequest(r.ID, option, text, sessionFromEnv(), seen, retyped, actor())
			if err != nil {
				return err
			}
			if r.AnswerOption != "" {
				fmt.Fprintf(cmd.OutOrStdout(), "answered %s: %s (%s)\n", r.ID, r.AnswerOption, r.AnsweredProof)
			} else {
				fmt.Fprintf(cmd.OutOrStdout(), "answered %s with text (%s)\n", r.ID, r.AnsweredProof)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&option, "option", "", "an option id from the request's options; "+item.Acknowledge+" acknowledges a request with no options; "+item.RejectAll+" rejects all")
	cmd.Flags().StringVar(&text, "text", "", "a free-text answer, for a class with answer = \"text\"")
	cmd.Flags().IntVar(&version, "version", 0, "the body version the person saw, as body_version on the request's row; omitted, the answer is recorded with the current version")
	return cmd
}
