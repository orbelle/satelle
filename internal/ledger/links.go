package ledger

func Links(itemID string, base, events []Event) bool {
	prev := ""
	if len(base) > 0 {
		prev = base[len(base)-1].Hash
	}
	for _, e := range events {
		if e.Item != itemID || e.Prev != prev {
			return false
		}
		if h, err := HashOf(e); err != nil || h != e.Hash {
			return false
		}
		prev = e.Hash
	}
	return true
}
