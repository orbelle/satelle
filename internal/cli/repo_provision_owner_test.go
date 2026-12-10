package cli

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestProvisionLeavesRefusedSeatWithoutBase(t *testing.T) {
	f := provisionFixture(t)
	absent(t, filepath.Dir(f.path))
	signInAs(t, ownerA, "Ada")
	id := seatOnTarget(t, "r", "st-build")
	_, before := provSeats(t, id)
	signInAs(t, ownerB, "Bob")
	writeBinding(t, binding{WorkspaceKind: "team"})
	res := f.provision(t, "r", "--session", "s-1")
	res.mustSucceed(t)
	if !strings.Contains(res.out, "seat of session s-1 on "+id+" keeps no base") || !strings.Contains(res.out, "owned by "+ownerA) {
		t.Fatalf("provision output does not report the seat the owner rule left without a base:\n%s", res.out)
	}
	seats, after := provSeats(t, id)
	if after != before || len(seats) != 1 || seats[0].Base != "" {
		t.Fatalf("seat.bound %d -> %d, seats %+v", before, after, seats)
	}
}
