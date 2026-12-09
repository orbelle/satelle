package item

import (
	"cmp"
	"slices"
	"strings"

	"github.com/bobmcallan/satelle/internal/ledger"
)

var RequestKinds = []string{
	KindRequestOpened, KindRequestWithdrawn, KindRequestNoted, KindRequestAssessed,
	KindRequestAnswered, KindRequestActioned, KindRequestAmended,
}

func FoldRegister(events []ledger.Event) []Request {
	var opened, withdrawn, noted, assessed, answered, amended []ledger.Event
	for _, e := range events {
		switch e.Kind {
		case KindRequestOpened:
			opened = append(opened, e)
		case KindRequestWithdrawn:
			withdrawn = append(withdrawn, e)
		case KindRequestNoted:
			noted = append(noted, e)
		case KindRequestAssessed:
			assessed = append(assessed, e)
		case KindRequestAnswered, KindRequestActioned:
			answered = append(answered, e)
		case KindRequestAmended:
			amended = append(amended, e)
		}
	}
	rows := FoldAmendments(FoldAnswers(FoldAssessments(FoldRequests(opened, withdrawn, noted), assessed), answered), amended)
	slices.SortStableFunc(rows, func(a, b Request) int {
		return cmp.Or(a.OpenedAt.Compare(b.OpenedAt), strings.Compare(a.ID, b.ID))
	})
	return rows
}
