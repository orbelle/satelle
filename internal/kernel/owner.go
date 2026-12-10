package kernel

import (
	"errors"
	"fmt"
	"strings"

	"github.com/bobmcallan/satelle/internal/item"
)

// WorkspaceTeam is the workspace kind, recorded in the project binding, that
// turns the owner rule on: only a team workspace has more than one member,
// so only there can two signed-in people meet on one story.
const WorkspaceTeam = "team"

// OwnerRefused is the owner rule's refusal: in a team workspace a session
// seats or performs only a story its own person owns, or an unowned one.
type OwnerRefused struct {
	Item, Owner, Identity string
	// FromBinding is set when the session had no satelle login and was judged
	// as the person this repo's team binding records.
	FromBinding bool
	// Session names the seat a provision rebind left without a base; empty
	// for a refused new seat.
	Session string
}

func (e *OwnerRefused) Error() string {
	msg := fmt.Sprintf("story %s is owned by %s: in this team workspace only %s's sessions seat or perform it (this session is judged as %s); %s hands it over with satelle story set %s --owner <identity>",
		e.Item, e.Owner, e.Owner, e.Identity, e.Owner, e.Item)
	if e.FromBinding {
		msg += " — this session has no satelle login, so it is judged as the person this repo's team binding records"
	}
	return msg
}

// seatIdentity is the person a seat is judged as: the signed-in identity,
// or, with no login, the identity the team binding recorded when it was
// confirmed. Signing out therefore does not lift the rule.
func (k *Kernel) seatIdentity() (string, bool) {
	if id := strings.TrimSpace(k.Identity); id != "" {
		return id, false
	}
	return strings.TrimSpace(k.BindingIdentity), true
}

// SeatOwner is the single owner predicate. It refuses only when the binding
// records a team workspace, the story has an owner, the session is judged as
// a person, and that person is not the owner. Every other case seats as
// before the rule existed.
func (k *Kernel) SeatOwner(it item.Item) error {
	if k.WorkspaceKind != WorkspaceTeam || it.Owner == "" {
		return nil
	}
	me, fromBinding := k.seatIdentity()
	if me == "" || strings.EqualFold(strings.TrimSpace(it.Owner), me) {
		return nil
	}
	return &OwnerRefused{Item: it.ID, Owner: it.Owner, Identity: me, FromBinding: fromBinding}
}

// seatOwnerOf applies SeatOwner to each item by id.
func (k *Kernel) seatOwnerOf(ids ...string) error {
	for _, id := range ids {
		it, err := k.Get(id)
		if err != nil {
			return err
		}
		if err := k.SeatOwner(it); err != nil {
			return err
		}
	}
	return nil
}

// OwnerSession refuses a handover from an agent session: handing a story
// over is a person's verb.
func OwnerSession(session string) error {
	if session != "" {
		return fmt.Errorf("handing a story over is a person's verb: an agent session (%s) may not; run satelle story set <id> --owner <identity> from your own terminal with no session named (SATELLE_SESSION unset, no --session)", session)
	}
	return nil
}

// SetOwner hands a story over. It is accepted from the story's owner, or
// from any signed-in person on an unowned story, run outside any agent
// session; the handover is an owner.changed event naming who made it.
// Nothing is appended on any refusal.
func (k *Kernel) SetOwner(id, to, actor, session string) (item.Item, error) {
	if err := OwnerSession(session); err != nil {
		return item.Item{}, err
	}
	it, events, err := k.load(id)
	if err != nil {
		return it, err
	}
	if err := k.refuseMoved(id, events); err != nil {
		return it, err
	}
	if it.Kind != "story" {
		return it, fmt.Errorf("%s is a %s: only a story has an owner", id, it.Kind)
	}
	to = strings.TrimSpace(to)
	if to == "" {
		return it, errors.New("--owner needs the identity to hand the story to")
	}
	me := strings.TrimSpace(k.Identity)
	if me == "" {
		return it, errors.New("handing a story over needs a satelle login: run satelle login")
	}
	if it.Owner != "" && !strings.EqualFold(strings.TrimSpace(it.Owner), me) {
		return it, fmt.Errorf("story %s is owned by %s; only %s hands it over (you are signed in as %s)", id, it.Owner, it.Owner, me)
	}
	if strings.EqualFold(strings.TrimSpace(it.Owner), to) {
		return it, fmt.Errorf("story %s is already owned by %s", id, it.Owner)
	}
	if _, err := k.append(id, item.KindOwnerChanged, actor, item.OwnerChange{From: it.Owner, To: to, By: me}); err != nil {
		return it, err
	}
	return k.Get(id)
}
