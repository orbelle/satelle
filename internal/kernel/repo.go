package kernel

import (
	"errors"
	"fmt"

	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/ledger"
	"github.com/bobmcallan/satelle/internal/reporeg"
)

func (k *Kernel) RepoRegistered(name string) bool {
	return k.Repos.Registers(name)
}

type RepoUnregistered struct {
	Item, Kind, Repo, Registered string
}

func (e *RepoUnregistered) Error() string {
	return fmt.Sprintf("item %s targets repo %s, which .satelle/%s does not register (registered: %s); %s",
		e.Item, reporeg.Literal(e.Repo), reporeg.TrackedFile, e.Registered, SetRepoHint(e.Kind, e.Item))
}

func (e *RepoUnregistered) NeedsRepo() bool { return true }

func (e *RepoUnregistered) Unplaceable() bool { return true }

func SetRepoHint(kind, id string) string {
	if kind == "" {
		kind = "<kind>"
	}
	if id == "" {
		id = "<id>"
	}
	return fmt.Sprintf("set a registered one with satelle %s set %s --repo <name>", kind, id)
}

func (k *Kernel) NeedsRepo(it item.Item) bool {
	if k.RepoRegistered(k.resolved(it).Target()) {
		return false
	}
	if it.Workflow == "" {
		return true
	}
	events, err := k.Ledger.Read(it.ID)
	return err == nil && k.needsRepo(it, events)
}

func (k *Kernel) needsRepo(it item.Item, events []ledger.Event) bool {
	return (it.Workflow == "" || item.FindMoved(events).Pending()) && !k.RepoRegistered(k.resolved(it).Target())
}

func (k *Kernel) registeredRepos() string { return k.Repos.TargetsText() }

func (k *Kernel) ReposTagged(tag string) ([]string, error) {
	if !reporeg.ValidTag(tag) {
		return nil, fmt.Errorf("--repo-tag %s is not lower-case letters, digits and dashes", reporeg.Literal(tag))
	}
	if names := k.Repos.Tagged(tag); len(names) > 0 {
		return names, nil
	}
	known := k.Repos.KnownTags()
	if len(known) == 0 {
		return nil, fmt.Errorf("no repository registered in .satelle/%s carries tag %s (no registered repository carries a tag)", reporeg.TrackedFile, reporeg.Literal(tag))
	}
	return nil, fmt.Errorf("no repository registered in .satelle/%s carries tag %s (known tags: %s)", reporeg.TrackedFile, reporeg.Literal(tag), reporeg.Literals(known))
}

func (k *Kernel) RepoForTag(tag string) (string, error) {
	names, err := k.ReposTagged(tag)
	if err != nil {
		return "", err
	}
	if len(names) > 1 {
		return "", fmt.Errorf("tag %s is carried by several registered repositories: %s; name one with --repo", reporeg.Literal(tag), reporeg.Literals(names))
	}
	return names[0], nil
}

func (k *Kernel) checkRepo(name string) error {
	if name == "" {
		return errors.New("a repo is named: self, or a repository .satelle/" + reporeg.TrackedFile + " registers")
	}
	if !k.RepoRegistered(name) {
		return fmt.Errorf("repo %s is not registered in .satelle/%s (registered: %s)", reporeg.Literal(name), reporeg.TrackedFile, k.registeredRepos())
	}
	return nil
}

func (k *Kernel) checkRepoChange(it item.Item, events []ledger.Event, name string) error {
	moved := it
	moved.Repo = name
	if err := k.Resolver().Refusal(moved); err != nil {
		return err
	}
	if w, ok := k.Workflows[it.Workflow]; ok && w.Part != "" && name != it.Target() {
		return fmt.Errorf("item %s is on workflow %s of repository %s; its repo cannot change to %s: create the item again with --repo %s",
			it.ID, reporeg.Literal(w.Name), reporeg.Literal(w.Part), reporeg.Literal(name), reporeg.Literal(name))
	}
	if !item.HeldSeatSinceMoved(events) {
		return k.checkRepo(name)
	}
	if name != it.Target() {
		return fmt.Errorf("item %s has held a seat, so its repo is set: it targets %s; a repo is set once, before the first seat (for a migrated item, the first seat since its migration)", it.ID, reporeg.Literal(it.Target()))
	}
	return nil
}

func (k *Kernel) CheckTarget(it item.Item) error {
	it = k.resolved(it)
	if k.RepoRegistered(it.Target()) {
		return k.Resolver().Refusal(it)
	}
	return fmt.Errorf("item %s targets repo %s, which .satelle/%s does not register (registered: %s); register it with satelle repo add before working on it",
		it.ID, reporeg.Literal(it.Target()), reporeg.TrackedFile, k.registeredRepos())
}

func (k *Kernel) CheckTargets(ids ...string) error {
	for _, id := range ids {
		it, err := k.Get(id)
		if err != nil {
			return err
		}
		if err := k.CheckTarget(it); err != nil {
			return err
		}
	}
	return nil
}

func (k *Kernel) CheckFire(id string) error {
	it, err := k.Get(id)
	if err != nil {
		return err
	}
	if err := k.CheckTarget(it); err != nil {
		return err
	}
	if err := k.SeatOwner(it); err != nil {
		return err
	}
	if it.Inputs == nil {
		return nil
	}
	inputs, err := k.TaskInputs(id)
	if err != nil {
		return err
	}
	if err := k.CheckTargets(inputs...); err != nil {
		return err
	}
	return k.seatOwnerOf(inputs...)
}
