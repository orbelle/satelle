package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/workflow"
)

func requestAnswerCmd() *cobra.Command {
	var option, text, comment string
	var version int
	cmd := &cobra.Command{
		Use:   "answer <request> (--option <option id> | --text <text>) [--comment <text>] [--version <n>]",
		Short: "Answer a request, or change your answer before it is actioned, as the person it is addressed to",
		Long: `Append request.answered to the chain of the request's item, naming the
request, the answer and the proof of who answered. The latest answer before
request.actioned holds: until an agent marks the request actioned (satelle
request actioned), answering again changes the answer, with every check below,
and earlier answers stay on the ledger.

--option names an option id from the request body's JSON options, the ids the
herdr Approvals tab shows; reject all is --option reject and is valid for every
request. A request whose body lists no options (an action or approval
performed outside satelle) takes --option ack, the person performed it, or
--option reject. A class with answer = "text" takes --text instead.

--comment records why with the answer (an option, ack, reject or text), so
the agent that reads it can act on it or re-raise on the corrected basis.
request.answered records it as comment; request get and request list --json
show it as answer_comment. It is optional and stored as given; an empty
comment records none. A changed answer replaces it. It is not act input.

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

A class that declares [act] runs its act script before the answer is
recorded, on every answer but --option reject (an option, ack, or --text): the
script under .satelle, run on this machine as you, in your environment without
satelle's own tokens, with the request, the option and the body's declared act
parameters as JSON on stdin. It prints identity: <who it acted as> and
result: <one line>, which request.answered records as act_identity and
act_result, and this command prints after "acted as". A non-zero exit, a
timeout or a missing line refuses with the script's output, appends nothing
and leaves the request open; so does act input the class no longer declares,
until the request is amended. The proof is unchanged: the act is tracking.
A class that declares [act] keeps its first answer: a further answer is
refused naming the class's act, before the terminal prompt and before the
script runs, so a changed answer never runs an act.

Refused: a request withdrawn or actioned, a further answer under a class that
declares act, a body version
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
			act, err := k.RunAct(r, c, option, text)
			if err != nil {
				return err
			}
			r, err = k.AnswerRequest(r.ID, option, text, comment, sessionFromEnv(), seen, retyped, actor(), act)
			if err != nil {
				return err
			}
			line := fmt.Sprintf("answered %s with text (%s)", r.ID, r.AnsweredProof)
			if r.AnswerOption != "" {
				line = fmt.Sprintf("answered %s: %s (%s)", r.ID, r.AnswerOption, r.AnsweredProof)
			}
			if r.ActIdentity != "" {
				line += fmt.Sprintf(" · acted as %s: %s", r.ActIdentity, r.ActResult)
			}
			fmt.Fprintln(cmd.OutOrStdout(), line)
			return nil
		},
	}
	cmd.Flags().StringVar(&option, "option", "", "an option id from the request's options; "+item.Acknowledge+" acknowledges a request with no options; "+item.RejectAll+" rejects all")
	cmd.Flags().StringVar(&text, "text", "", "a free-text answer, for a class with answer = \"text\"")
	commentFlag(cmd, &comment)
	cmd.Flags().IntVar(&version, "version", 0, "the body version the person saw, as body_version on the request's row; omitted, the answer is recorded with the current version")
	return cmd
}
