package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"

	"github.com/spf13/cobra"

	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/kernel"
)

func requestCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "request",
		Short: "Open, withdraw and list requests to people, kept on the items' chains",
		Long: `A request is a condition on an item that waits on people: a class the
repository declares in .satelle/requests/<class>.toml, a body, and an
addressee (identities, or one role the class declares). Opened and withdrawn
are events on the item's chain; the item's status is untouched. See
satelle help requests.`,
	}
	cmd.AddCommand(requestOpenCmd(), requestWithdrawCmd(), requestListCmd())
	return cmd
}

func requestOpenCmd() *cobra.Command {
	var class, file, role string
	var to []string
	cmd := &cobra.Command{
		Use:   "open <item> --class C --file F (--to I ... | --role R)",
		Short: "Open a request on an item and print its id",
		Long: `Append request.opened to the item's chain with a new request id, the class,
the body (the file's bytes, stored as given; --file - reads stdin), the
addressee and the item's state, and print the id. The class must be declared
in .satelle/requests/<class>.toml; --role must name a role in its [roles].`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if class == "" || file == "" {
				return errors.New("--class and --file are required")
			}
			var body []byte
			var err error
			if file == "-" {
				body, err = io.ReadAll(cmd.InOrStdin())
			} else {
				body, err = os.ReadFile(file)
			}
			if err != nil {
				return err
			}
			k, _, err := openKernel()
			if err != nil {
				return err
			}
			defer k.Close()
			r, err := k.OpenRequest(args[0], class, string(body), to, role, sessionFromEnv(), actor())
			if err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), r.ID)
			return nil
		},
	}
	cmd.Flags().StringVar(&class, "class", "", "the request's class, declared in .satelle/requests/<class>.toml")
	cmd.Flags().StringVar(&file, "file", "", "the request's body (- reads stdin)")
	cmd.Flags().StringArrayVar(&to, "to", nil, "an identity the request is addressed to (repeatable)")
	cmd.Flags().StringVar(&role, "role", "", "a role the class declares, the request's addressee")
	return cmd
}

func requestWithdrawCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "withdraw <request>",
		Short: "Withdraw an open request",
		Long:  `Append request.withdrawn to the chain of the request's item. A request already withdrawn is refused.`,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			k, _, err := openKernel()
			if err != nil {
				return err
			}
			defer k.Close()
			r, err := k.WithdrawRequest(args[0], sessionFromEnv(), actor())
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s withdrawn\n", r.ID)
			return nil
		},
	}
}

func requestListCmd() *cobra.Command {
	var onlyOpen, mine bool
	var class string
	var asJSON *bool
	cmd := &cobra.Command{
		Use:   "list [--open] [--class C] [--mine] [--json]",
		Short: "List the requests on every item",
		Long: `List the register of requests, read from the ledger. --open keeps the open
ones, --class one class, and --mine those addressed to the signed-in identity:
by identity, or by a role whose members (as the class declares them now)
include it. --json writes the rows documented in satelle help requests.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			identity := ""
			if mine {
				if identity, _ = signedInAccount(); identity == "" {
					return errors.New("--mine needs a satelle login: run satelle login")
				}
			}
			k, err := openReadKernel()
			if err != nil {
				return err
			}
			defer k.Close()
			rows, err := k.Requests()
			if err != nil {
				return err
			}
			rows = slices.DeleteFunc(rows, func(r item.Request) bool {
				return (onlyOpen && !r.Open()) || (class != "" && r.Class != class) || (mine && !addressedTo(k, r, identity))
			})
			if *asJSON {
				if rows == nil {
					rows = []item.Request{}
				}
				return writeJSON(cmd.OutOrStdout(), rows)
			}
			for _, r := range rows {
				fmt.Fprintf(cmd.OutOrStdout(), "%s %s %s %s %s\n", r.ID, r.Status, r.Class, r.Item, r.Addressee)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&onlyOpen, "open", false, "only open requests")
	cmd.Flags().StringVar(&class, "class", "", "only requests of this class")
	cmd.Flags().BoolVar(&mine, "mine", false, "only requests addressed to the signed-in identity, by identity or by a role of the class")
	asJSON = jsonFlag(cmd)
	return cmd
}

func addressedTo(k *kernel.Kernel, r item.Request, identity string) bool {
	if r.Addressee.Names(identity) {
		return true
	}
	c, ok := k.RequestClasses[r.Class]
	if r.Addressee.Role() == "" || !ok {
		return false
	}
	return item.IdentityAddressee(c.Members(r.Addressee.Role())).Names(identity)
}
