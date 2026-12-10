package item

// KindOwnerChanged records a story's handover: the owner it had, the owner
// it has now, and the signed-in person who made the change. Only
// `satelle story set <id> --owner` writes it, a person's verb.
const KindOwnerChanged = "owner.changed"

// OwnerChange is the payload of an owner.changed event.
type OwnerChange struct {
	From string `json:"from,omitempty"`
	To   string `json:"to"`
	By   string `json:"by"`
}
