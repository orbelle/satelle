package cli

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	ckout "github.com/bobmcallan/satelle/internal/checkout"
	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/kernel"
)

func requestCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "request",
		Short: "Open, amend, withdraw, note, read and list requests to people, kept on the items' chains",
		Long: `A request is a condition on an item that waits on people: a class the
repository declares in .satelle/requests/<class>.toml, a body, and an
addressee (identities, or one role the class declares). Opened, amended,
withdrawn and noted are events on the item's chain, and so is an answer:
request answer, a person's word; request relay, an agent session passing on
the person's answer; request independent, an independent agent's answer. A
class's accept says which kinds of answer it takes (person and relayed by
default; independent only when declared);
a class may declare them per risk, starting each request at high: its
[assess] gate may record a lower risk at open, request raise records only a
higher one, and request rate, the person's verb, sets any. A class's [review]
gate may refuse an open, an amend or a note. The latest answer holds until an
agent marks the request actioned with request actioned, naming the answer it
acts on; after that the answer can no longer change. The item's status is
untouched. See satelle help requests.`,
	}
	cmd.AddCommand(requestOpenCmd(), requestAmendCmd(), requestWithdrawCmd(), requestNoteCmd(), requestGetCmd(), requestListCmd(), requestAnswerCmd(), requestRelayCmd(), requestIndependentCmd(),
		requestRaiseCmd(), requestRateCmd(), requestActionedCmd())
	return cmd
}

func requestOpenCmd() *cobra.Command {
	var class, file, role string
	var to []string
	cmd := &cobra.Command{
		Use:   "open <item> --class C --file F (--to I ... | --role R)",
		Short: "Open a request on an item and print its id",
		Long: `Append request.opened to the item's chain with a new request id, the class,
the body (the file's bytes; --file - reads stdin), the addressee and the
item's state, and print the id. The class must be declared in
.satelle/requests/<class>.toml; --role must name a role in its [roles].

A class that declares accept per risk stamps each risk's kinds on the event,
and the request starts at high. When the class names an [assess] gate, satelle
runs it on the item and records the risk its verdict names (request.assessed,
by gate), printing the risk on stderr; a reject, an error, a timeout or a
verdict naming no risk records nothing, says so on stderr, and the request
stays high. Opening never fails because the [assess] gate did.

When the class names a [review] gate, satelle runs it on the request before
anything is recorded. A reject refuses the open, printing the gate's notes and
appending nothing. A gate that cannot be run (its judge and fallback
unavailable, or a timeout) also refuses the open, naming the gate, so no
request reaches a person unreviewed. An accepted request opens as above, and
the [assess] gate, if any, runs after it.

A class declaring answer = "option" needs a JSON body with a string question
and at least one option, and refuses any other body, naming each missing
field and appending nothing; any other class stores its body as given.

A class declaring [act] checks the body's act input, its top-level act object:
a field that is not one of the class's declared params, a value that is not a
string, number or boolean, or an act that is not an object is refused, naming
the field and appending nothing. A class that declares no act stores its body
as given, act included.

The body is JSON (question, summary, details, and options or a link); its
format and lifecycle are in satelle help requests.

Before opening, run the check in satelle help request-writing: does the choice
need raising at all, and can the operator choose from the question, summary,
option labels and costs alone? An option class's body whose question,
summary, or an option label or cost carries a backtick, a path or an item or
request id still opens, with a warning on stderr naming each such field.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if class == "" || file == "" {
				return errors.New("--class and --file are required")
			}
			body, err := readRequestBody(cmd, file)
			if err != nil {
				return err
			}
			k, _, err := openKernel()
			if err != nil {
				return err
			}
			defer k.Close()
			r, a, err := k.OpenRequestAssessed(cmd.Context(), args[0], class, body, to, role, sessionFromEnv(), actor())
			if err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), r.ID)
			switch {
			case a.Recorded:
				fmt.Fprintf(cmd.ErrOrStderr(), "request %s: risk %s by gate (accepts %s)\n", r.ID, a.Risk, strings.Join(r.Accept, ", "))
			case a.Ran:
				fmt.Fprintf(cmd.ErrOrStderr(), "request %s: the assessment gate recorded nothing (%s); it stays high and accepts %s\n", r.ID, a.Why, strings.Join(r.Accept, ", "))
			}
			printRequestWarnings(cmd, k, class, string(body))
			return nil
		},
	}
	cmd.Flags().StringVar(&class, "class", "", "the request's class, declared in .satelle/requests/<class>.toml")
	cmd.Flags().StringVar(&file, "file", "", "the request's body, JSON as in satelle help requests (- reads stdin)")
	cmd.Flags().StringArrayVar(&to, "to", nil, "an identity the request is addressed to (repeatable)")
	cmd.Flags().StringVar(&role, "role", "", "a role the class declares, the request's addressee")
	return cmd
}

func readRequestBody(cmd *cobra.Command, file string) (string, error) {
	var body []byte
	var err error
	if file == "-" {
		body, err = io.ReadAll(cmd.InOrStdin())
	} else {
		body, err = os.ReadFile(file)
	}
	return string(body), err
}

func requestAmendCmd() *cobra.Command {
	var file string
	cmd := &cobra.Command{
		Use:   "amend <request> --file <body>",
		Short: "Reword an open, unanswered request under the same id",
		Long: `Append request.amended to the chain of the request's item with the new body
(the file's bytes; --file - reads stdin) and its body version, and print
amended <id>: version <n>. The body given at open is version 0 and each
amendment adds one; request get and list show the current body, amended_at,
amendments and body_version.

Refused, appending nothing: an id that names no request, a request that is
not open (answered or withdrawn, named), and, under a class declaring
answer = "option", a body that lacks a question or options, with the refusal
open gives, and, under a class declaring a [review] gate, a new body the gate
rejects (its notes printed) or a gate that cannot be run (named). A field the operator chooses from that carries technical words is
amended with a warning on stderr, as open warns. To ask a different question, withdraw the request and open a new
one. See satelle help requests.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if file == "" {
				return errors.New("--file is required")
			}
			body, err := readRequestBody(cmd, file)
			if err != nil {
				return err
			}
			k, _, err := openKernel()
			if err != nil {
				return err
			}
			defer k.Close()
			r, err := k.AmendRequest(args[0], body, sessionFromEnv(), actor())
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "amended %s: version %d\n", r.ID, r.BodyVersion)
			printRequestWarnings(cmd, k, r.Class, body)
			return nil
		},
	}
	cmd.Flags().StringVar(&file, "file", "", "the request's new body, JSON as in satelle help requests (- reads stdin)")
	return cmd
}

func printRequestWarnings(cmd *cobra.Command, k *kernel.Kernel, class, body string) {
	for _, f := range k.UnplainRequestFields(class, body) {
		fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s carries %s; the operator chooses from it without reading details, so move that to details (satelle help request-writing --session <session>)\n",
			f.Field, strings.Join(f.Finds, ", "))
	}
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

func requestNoteCmd() *cobra.Command {
	var body string
	var person bool
	cmd := &cobra.Command{
		Use:   "note <request> --body <text> [--person]",
		Short: "Add a note to an open request",
		Long: `Append request.noted to the chain of the request's item, naming the request
and the text; the event's origin records who wrote it. Either party may note a
request, and the request stays open. A withdrawn request and an empty body are
refused. Under a class declaring a [review] gate, an agent's note is reviewed
first: a reject refuses it, printing the gate's notes, and a gate that cannot
be run refuses it, naming the gate; nothing is appended.

--person marks the note as the addressed person's own, written from their own
terminal with no session named (SATELLE_SESSION unset, no --session) or from
the herdr Approvals tab. The class's [review] gate does not judge it: it is
not content an agent shows the person. It is refused, appending nothing, under
a named session, without a satelle login, and from an identity the request is
not addressed to. The edit gate refuses --person in every agent session. See
satelle help requests.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(body) == "" {
				return errors.New("--body is required")
			}
			k, _, err := openKernel()
			if err != nil {
				return err
			}
			defer k.Close()
			note := k.NoteRequest
			if person {
				note = k.PersonNoteRequest
			}
			r, err := note(args[0], body, sessionFromEnv(), actor())
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s noted\n", r.ID)
			return nil
		},
	}
	cmd.Flags().StringVar(&body, "body", "", "the note's text, stored as given")
	cmd.Flags().BoolVar(&person, "person", false, "the addressed person's own note, from their own terminal with no session named; the class's [review] gate does not judge it")
	return cmd
}

func requestGetCmd() *cobra.Command {
	var asJSON *bool
	cmd := &cobra.Command{
		Use:   "get <request> [--json]",
		Short: "Print a request and its notes",
		Long: `Print the request the id names (its item, class, addressee, status, state,
body version and body) and its notes in the order they were added. An
answered request also prints its answer and proof, and its answer comment when
it has one. An id that names no request is refused. --json writes the request's row with notes as a
list, and class_title, the title its class declares, documented in satelle
help requests.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			k, err := openReadKernel()
			if err != nil {
				return err
			}
			defer k.Close()
			d, err := k.RequestDetail(args[0])
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if *asJSON {
				return writeJSON(out, d)
			}
			class := d.Class
			if d.ClassTitle != "" {
				class += " (" + d.ClassTitle + ")"
			}
			fmt.Fprintf(out, "id: %s\nitem: %s %s\nclass: %s\naddressee: %s\nstatus: %s\nstate: %s\nbody version: %d\nbody:\n%s",
				d.ID, d.Item, d.ItemTitle, class, d.Addressee, d.Status, d.State, d.BodyVersion, d.Body)
			if !strings.HasSuffix(d.Body, "\n") {
				fmt.Fprintln(out)
			}
			if d.AnsweredEvent != "" {
				fmt.Fprintf(out, "answer: %s (%s)\n", answerLabel(d.Request), d.AnsweredProof)
				if d.AnswerComment != "" {
					fmt.Fprintln(out, "comment:")
					writeIndented(out, d.AnswerComment)
				}
			}
			fmt.Fprintf(out, "notes: %d\n", len(d.Notes))
			for _, n := range d.Notes {
				by := cmp.Or(n.By, "-")
				fmt.Fprintf(out, "- %s %s\n", n.At.UTC().Format(time.RFC3339), by)
				writeIndented(out, n.Body)
			}
			return nil
		},
	}
	asJSON = jsonFlag(cmd)
	return cmd
}

func writeIndented(out io.Writer, body string) {
	for line := range strings.Lines(body) {
		fmt.Fprintf(out, "  %s", line)
	}
	if !strings.HasSuffix(body, "\n") {
		fmt.Fprintln(out)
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
include it. --json writes the rows documented in satelle help requests, each
with class_title, the title its class declares (empty when the class is no
longer declared).`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			identity := ""
			if mine {
				if identity, _ = ckout.SignedInAccount(); identity == "" {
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
				line := fmt.Sprintf("%s %s %s %s %s", r.ID, r.Status, r.Class, r.Item, r.Addressee)
				if r.AnsweredProof != "" {
					line += " " + r.AnsweredProof
				}
				switch r.AnsweredProof {
				case item.AnswerProofRelayed:
					line += " " + r.AnsweredSource
				case item.AnswerProofIndependent:
					line += " " + r.AnsweredReasoning
				}
				if r.ActIdentity != "" {
					line += " acted as " + r.ActIdentity
				}
				if r.PerRisk() {
					line += " risk:" + r.CurrentRisk()
				}
				fmt.Fprintln(cmd.OutOrStdout(), line)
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
	return k.AddressedTo(r, identity)
}
