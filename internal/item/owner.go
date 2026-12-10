package item

const KindOwnerChanged = "owner.changed"

type OwnerChange struct {
	From string `json:"from,omitempty"`
	To   string `json:"to"`
	By   string `json:"by"`
}
