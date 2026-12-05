package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/kernel"
)

const riskRefusals = `Refused, appending nothing: a request opened with accept as a list (not per
risk), a request that is not open, an empty --reason, a risk other than low,
medium or high, and no satelle login.`

func requestRaiseCmd() *cobra.Command {
	return requestRiskCmd("raise", "Record a higher risk on an open per-risk request",
		`Append request.assessed (by raise) to the chain of the request's item with
the risk, the reason and the session, if any, and print raised <id>: <risk>
(accepts <kinds>). Anyone signed in may raise a request's risk, an agent
session included, and the kinds it accepts follow the new risk.

Only a risk higher than the current one is recorded; an equal or lower risk is
refused, naming the current risk. A per-risk request starts at high until its
class's [assess] gate, a raise or the person's rate sets it.

`+riskRefusals+` See satelle help requests.`,
		"raised", func(k *kernel.Kernel, id, risk, reason string) (item.Request, error) {
			return k.RaiseRisk(id, risk, reason, sessionFromEnv(), actor())
		})
}

func requestRateCmd() *cobra.Command {
	return requestRiskCmd("rate", "Set the risk of an open per-risk request, as the person",
		`Append request.assessed (by person) to the chain of the request's item with
the risk and the reason, and print rated <id>: <risk> (accepts <kinds>). Rate
is the person's verb: it sets any risk, lower included, and the kinds the
request accepts follow it.

Run it from your own terminal with SATELLE_SESSION unset and no --session: a
named session is an agent and is refused, and the edit gate refuses the verb
in every agent session, as it refuses satelle request answer.

`+riskRefusals+` See satelle help requests.`,
		"rated", func(k *kernel.Kernel, id, risk, reason string) (item.Request, error) {
			return k.RateRisk(id, risk, reason, sessionFromEnv(), actor())
		})
}

func requestRiskCmd(verb, short, long, done string, set func(k *kernel.Kernel, id, risk, reason string) (item.Request, error)) *cobra.Command {
	var risk, reason string
	cmd := &cobra.Command{
		Use:   verb + " <request> --risk low|medium|high --reason <text>",
		Short: short,
		Long:  long,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			k, _, err := openKernel()
			if err != nil {
				return err
			}
			defer k.Close()
			r, err := set(k, args[0], risk, reason)
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s %s: %s (accepts %s)\n", done, r.ID, r.CurrentRisk(), strings.Join(r.Accept, ", "))
			return nil
		},
	}
	cmd.Flags().StringVar(&risk, "risk", "", "the risk: low, medium or high")
	cmd.Flags().StringVar(&reason, "reason", "", "why the request carries this risk (required)")
	return cmd
}
