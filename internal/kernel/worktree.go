package kernel

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/bobmcallan/satelle/internal/gitfacts"
	"github.com/bobmcallan/satelle/internal/hook"
	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/ledger"
	"github.com/bobmcallan/satelle/internal/reporeg"
	"github.com/bobmcallan/satelle/internal/seatlife"
)

const (
	CheckoutNotWorkTree      = "not a git work tree"
	CheckoutNotTopLevel      = "not the top level"
	CheckoutUnreadableConfig = "unreadable config"
	CheckoutPartialClone     = "partial clone"
	CheckoutUnreadableFormat = "unreadable object format"
	CheckoutMoved            = "checkout moved"
	CheckoutNotRecorded      = "checkout not recorded"
	CheckoutGitTooOld        = "git too old"
	CheckoutGitUnreadable    = "unreadable git version"
	CheckoutSwapped          = "worktree swapped"
	CheckoutNotLinked        = "not a linked worktree"
	CheckoutHeld             = "worktree held"
	CheckoutSplit            = "seats at different checkouts"
	CheckoutElsewhere        = "seated on another machine"
)

type worktree struct {
	git         Git
	dir, target string
}

type TargetCheckoutError struct {
	Item, Target, State, Path, Top, Seated, Found string
	Kind, Session, Machine, Host                  string
}

func (e *TargetCheckoutError) Error() string {
	path := reporeg.PathLiteral(e.Path)
	lead := "item " + e.Item + " targets repo " + reporeg.Literal(e.Target)
	if e.State == CheckoutElsewhere {
		return lead + e.elsewhere(path)
	}
	var what string
	switch e.State {
	case CheckoutGitTooOld:
		what = ", and git " + reporeg.PathLiteral(e.Found) + " is older than 2.44, which satelle needs to read a target checkout without fetching"
	case CheckoutGitUnreadable:
		what = ", and satelle cannot read the git version, so it cannot read a target checkout without fetching"
	case reporeg.CheckoutUnmapped:
		what = ", whose checkout is not mapped in .satelle/" + reporeg.LocalFile
	case reporeg.CheckoutMissing:
		what = ", whose checkout " + path + " does not exist"
	case reporeg.CheckoutMismatch:
		what = ", whose checkout " + path + " has another origin than .satelle/" + reporeg.TrackedFile + " registers"
	case reporeg.CheckoutUnreadable:
		what = ", whose checkout " + path + " has no readable origin"
	case reporeg.CheckoutInvalid:
		what = ", whose entry in .satelle/" + reporeg.TrackedFile + " is not valid"
	case reporeg.CheckoutUnsafe:
		what = ", whose checkout " + path + " is not a valid mapping: a checkout path may hold only the characters A-Z a-z 0-9 . _ / + @ -"
	case CheckoutNotWorkTree:
		what = ", whose checkout " + path + " is not a git work tree"
	case CheckoutNotTopLevel:
		top := reporeg.PathLiteral(e.Top)
		what = ", whose checkout " + path + " is inside the git work tree " + top + ", not its top level; map " + top + " in .satelle/" + reporeg.LocalFile
	case CheckoutUnreadableConfig:
		what = ", whose checkout " + path + " has git configuration satelle cannot read"
	case CheckoutPartialClone:
		what = ", whose checkout " + path + " is a partial clone; satelle reads only a complete checkout"
	case CheckoutUnreadableFormat:
		what = ", whose checkout " + path + " has an object format satelle cannot read (it reads sha1 and sha256)"
	case CheckoutMoved:
		what = ", whose checkout moved since the seat: the seat judged " + reporeg.PathLiteral(e.Seated) + ", and .satelle/" + reporeg.LocalFile + " now resolves to " + path + "; re-seat the item to judge " + path
	case CheckoutSwapped:
		what = ", whose seated worktree " + path + " is no longer the linked worktree it was seated at: it is now a link, or resolves to another checkout; re-seat the item at a linked worktree of its checkout"
	case CheckoutNotLinked:
		what = ", whose seated worktree " + path + " is not a linked worktree of its checkout: its .git file or its back-pointer in the checkout's worktrees/ does not name it; re-seat the item at a linked worktree of its checkout"
	case CheckoutHeld:
		what = ", whose seated worktree " + path + " is held by item " + reporeg.Literal(e.Found) + "'s seat; one worktree holds one item's seats, so re-seat the item at a worktree of its own"
	case CheckoutSplit:
		what = ", whose live seats are at different checkouts (" + e.Found + "), so satelle judges no tree; release all but one of them, or re-seat them at one checkout"
	case CheckoutNotRecorded:
		what = ", whose seat did not record its checkout; re-seat the item so satelle records the checkout it judges"
	default:
		what = ", whose checkout " + path + " is " + e.State
	}
	return lead + what + "; satelle will not judge it against another repository (satelle doctor names the fix)"
}

func (e *TargetCheckoutError) elsewhere(path string) string {
	host := "an unnamed host"
	if e.Host != "" {
		host = reporeg.PathLiteral(e.Host)
	}
	session := reporeg.PathLiteral(e.Session)
	return ", whose live seat (session " + session + ") is at the linked worktree " + path +
		" on another machine, " + host + " (machine " + reporeg.PathLiteral(e.Machine) + ")" +
		"; satelle does not read that worktree from here and runs no gate on this machine: present the move on " + host +
		", or release that seat first (satelle " + reporeg.Literal(e.Kind) + " release " + e.Item + " --session " + session + ")" +
		"; a move with no gates runs on any machine"
}

func resolved(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}

func (k *Kernel) self() worktree {
	return worktree{git: k.Git, dir: k.Dir, target: reporeg.Self}
}

func (k *Kernel) worktreeNamed(name string) (worktree, error) {
	if name == "" || name == reporeg.Self {
		return k.self(), nil
	}
	refuse := func(state, path string) (worktree, error) {
		return worktree{}, &TargetCheckoutError{Target: name, State: state, Path: path}
	}
	c := k.Repos.CheckoutOf(name, k.targetEnv)
	if c.State != reporeg.CheckoutOK {
		return refuse(c.State, c.Path)
	}
	mapped, err := resolved(c.Path)
	if err != nil {
		return refuse(reporeg.CheckoutMissing, c.Path)
	}
	return k.checkoutAt(name, mapped)
}

func (k *Kernel) checkoutAt(name, dir string) (worktree, error) {
	refuse := func(state, path string) (worktree, error) {
		return worktree{}, &TargetCheckoutError{Target: name, State: state, Path: path}
	}
	if !reporeg.ShellSafePath(dir) {
		return refuse(reporeg.CheckoutUnsafe, dir)
	}
	probe := gitfacts.Repo{Dir: dir, Env: k.targetEnv, Untrusted: true}
	v, err := probe.Version()
	if err != nil {
		return refuse(CheckoutGitUnreadable, dir)
	}
	if !v.AtLeast(2, 44) {
		return worktree{}, &TargetCheckoutError{Target: name, State: CheckoutGitTooOld, Path: dir, Found: v.Raw}
	}
	top, err := probe.TopLevel()
	if err == nil && top != "" {
		top, err = resolved(top)
	}
	if err != nil || top == "" {
		return refuse(CheckoutNotWorkTree, dir)
	}
	if !reporeg.ShellSafePath(top) {
		return refuse(reporeg.CheckoutUnsafe, top)
	}
	if top != dir {
		return worktree{}, &TargetCheckoutError{Target: name, State: CheckoutNotTopLevel, Path: dir, Top: top}
	}
	at := gitfacts.Repo{Dir: top, Env: k.targetEnv, Untrusted: true}
	pc, err := at.PartialClone()
	if err != nil {
		return refuse(CheckoutUnreadableConfig, top)
	}
	if pc {
		return refuse(CheckoutPartialClone, top)
	}
	f, err := at.ObjectFormat()
	if err != nil {
		return refuse(CheckoutUnreadableFormat, top)
	}
	tree, err := gitfacts.EmptyTree(f)
	if err != nil {
		return refuse(CheckoutUnreadableFormat, top)
	}
	at.AttrSource = tree
	return worktree{git: at, dir: top, target: name}, nil
}

var errTargetIsSelf = errors.New("self is the control repository, not a registered target checkout")

func (k *Kernel) TargetRepo(name string) (gitfacts.Repo, error) {
	if name == "" || name == reporeg.Self {
		return gitfacts.Repo{}, errTargetIsSelf
	}
	wt, err := k.worktreeNamed(name)
	if err != nil {
		return gitfacts.Repo{}, err
	}
	r, ok := wt.git.(gitfacts.Repo)
	if !ok || !r.Untrusted || r.AttrSource == "" {
		return gitfacts.Repo{}, errors.New("target " + reporeg.Literal(name) + " has no untrusted git reader")
	}
	return r, nil
}

func (k *Kernel) absentCheckout(it item.Item, location string) (string, bool) {
	name := it.Target()
	if !strings.HasPrefix(location, LocationLocal) || name == "" || name == reporeg.Self || !k.RepoRegistered(name) {
		return "", false
	}
	raw, mapped, ok := k.Repos.LocalPath(name)
	if !mapped || !ok || reporeg.CheckOrigin(name, k.Repos.Tracked[name].URL) != nil {
		return "", false
	}
	if !reporeg.CloneTarget(k.Repos.CheckoutOf(name, k.targetEnv)) {
		return "", false
	}
	abs, err := filepath.Abs(raw)
	if err != nil {
		return "", false
	}
	dir := hook.CanonicalPath(abs)
	if !reporeg.ShellSafePath(dir) {
		return "", false
	}
	return dir, true
}

func (k *Kernel) gitDirsAt(dir string) (gitDir, common string, err error) {
	gitDir, common, err = gitfacts.Repo{Dir: dir, Env: k.targetEnv, Untrusted: true}.GitDirs()
	if err != nil {
		return "", "", err
	}
	if common, err = resolved(common); err != nil {
		return "", "", err
	}
	return gitDir, common, nil
}

func (k *Kernel) sharesCommon(mapped worktree, dir string) bool {
	_, want, err := k.gitDirsAt(mapped.dir)
	if err != nil {
		return false
	}
	_, got, err := k.gitDirsAt(dir)
	return err == nil && got == want
}

func (k *Kernel) linkedWorktree(id string, mapped worktree, rec string) (worktree, error) {
	refuse := func(state string) (worktree, error) {
		return worktree{}, &TargetCheckoutError{Item: id, Target: mapped.target, State: state, Path: rec}
	}
	moved := func() (worktree, error) {
		return worktree{}, &TargetCheckoutError{Item: id, Target: mapped.target, State: CheckoutMoved, Path: mapped.dir, Seated: rec}
	}
	fi, err := os.Lstat(rec)
	if err != nil {
		return moved()
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return refuse(CheckoutSwapped)
	}
	if real, err := resolved(rec); err != nil || real != rec {
		return refuse(CheckoutSwapped)
	}
	if m, err := os.Stat(mapped.dir); err == nil && os.SameFile(fi, m) {
		return refuse(CheckoutSwapped)
	}
	gitDir, common, err := k.gitDirsAt(rec)
	_, want, werr := k.gitDirsAt(mapped.dir)
	if err != nil || werr != nil || common != want {
		return moved()
	}
	wt, err := k.checkoutAt(mapped.target, rec)
	if err != nil {
		var tce *TargetCheckoutError
		if errors.As(err, &tce) {
			tce.Item = id
		}
		return worktree{}, err
	}
	g, ok := gitfacts.GitdirLine(filepath.Join(rec, ".git"), rec, "gitdir: ")
	if !ok || g != filepath.Clean(gitDir) || filepath.Dir(g) != filepath.Join(common, "worktrees") {
		return refuse(CheckoutNotLinked)
	}
	if back, ok := gitfacts.GitdirLine(filepath.Join(g, "gitdir"), g, ""); !ok || back != filepath.Join(rec, ".git") {
		return refuse(CheckoutNotLinked)
	}
	seats, err := k.Cache.Seats("", "")
	if err != nil {
		return worktree{}, err
	}
	for _, s := range seats {
		if s.Item != id && s.Location == LocationLocal+rec {
			return worktree{}, &TargetCheckoutError{Item: id, Target: mapped.target, State: CheckoutHeld, Path: rec, Found: s.Item}
		}
	}
	return wt, nil
}

func (k *Kernel) seatedWorktree(id string, mapped worktree, location string) (worktree, bool, error) {
	named, ok := strings.CutPrefix(location, LocationLocal)
	if !ok {
		return worktree{}, false, nil
	}
	real, err := resolved(named)
	if err != nil || real == mapped.dir {
		return worktree{}, false, nil
	}
	if self, err := resolved(k.Dir); err == nil && self == real {
		return worktree{}, false, nil
	}
	a, err := os.Stat(real)
	if err != nil {
		return worktree{}, false, nil
	}
	if b, err := os.Stat(mapped.dir); err == nil && os.SameFile(a, b) {
		return worktree{}, false, nil
	}
	if !k.sharesCommon(mapped, real) {
		return worktree{}, false, nil
	}
	wt, err := k.linkedWorktree(id, mapped, real)
	return wt, err == nil, err
}

func WorktreeSeat(it item.Item, events []ledger.Event, session string) (string, bool) {
	if it.Target() == reporeg.Self {
		return "", false
	}
	for _, s := range item.FoldSeats(events) {
		if s.Session == session && s.Checkout != "" && s.Location == LocationLocal+s.Checkout {
			return s.Checkout, true
		}
	}
	return "", false
}

func (k *Kernel) SeatWorktree(it item.Item, checkout string) (string, error) {
	wt, err := k.worktreeFor(it)
	if err != nil {
		return "", err
	}
	if checkout == wt.dir {
		return wt.dir, nil
	}
	w, err := k.linkedWorktree(it.ID, wt, checkout)
	if err != nil {
		return "", err
	}
	return w.dir, nil
}

func (k *Kernel) worktreeFor(it item.Item) (worktree, error) {
	wt, err := k.worktreeNamed(it.Target())
	var tce *TargetCheckoutError
	if errors.As(err, &tce) {
		tce.Item = it.ID
	}
	return wt, err
}

func (k *Kernel) worktreeOf(it item.Item, events []ledger.Event) (worktree, error) {
	if err := k.CheckTarget(it); err != nil {
		return worktree{}, err
	}
	wt, err := k.worktreeFor(it)
	if err != nil || wt.target == reporeg.Self {
		return wt, err
	}
	rec, seats, err := liveSeats(it, events)
	if err != nil {
		return worktree{}, err
	}
	if rec != "" && rec != wt.dir {
		if s, ok := k.seatElsewhere(seats); ok {
			return worktree{}, &TargetCheckoutError{Item: it.ID, Kind: it.Kind, Target: wt.target, State: CheckoutElsewhere, Path: rec, Session: s.Session, Machine: s.Machine, Host: s.Host}
		}
		return k.linkedWorktree(it.ID, wt, rec)
	}
	return wt, nil
}

func (k *Kernel) seatElsewhere(seats []item.Seat) (item.Seat, bool) {
	if k.Machine == "" || len(seats) == 0 {
		return item.Seat{}, false
	}
	for _, s := range seats {
		if st, _ := seatlife.Classify(k.Machine, s, seatlife.Record{}, false); st != seatlife.Elsewhere {
			return item.Seat{}, false
		}
	}
	return seats[0], true
}

func LiveCheckout(it item.Item, events []ledger.Event) (string, error) {
	rec, _, err := liveSeats(it, events)
	return rec, err
}

func liveSeats(it item.Item, events []ledger.Event) (string, []item.Seat, error) {
	var rec string
	var at []string
	var seats []item.Seat
	split, unrecorded := false, false
	for _, s := range item.FoldSeats(events) {
		if s.Checkout == "" {
			unrecorded = true
			continue
		}
		at = append(at, "session "+reporeg.Literal(s.Session)+" at "+reporeg.PathLiteral(s.Checkout))
		if rec == "" {
			rec = s.Checkout
		}
		split = split || s.Checkout != rec
		seats = append(seats, s)
	}
	switch {
	case split:
		return "", nil, &TargetCheckoutError{Item: it.ID, Target: it.Target(), State: CheckoutSplit, Found: strings.Join(at, ", ")}
	case rec == "" && unrecorded:
		return "", nil, &TargetCheckoutError{Item: it.ID, Target: it.Target(), State: CheckoutNotRecorded}
	}
	return rec, seats, nil
}
