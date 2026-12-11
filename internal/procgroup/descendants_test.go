package procgroup

import (
	"slices"
	"testing"
)

func TestDescendants(t *testing.T) {
	cases := []struct {
		name   string
		root   int
		parent map[int]int
		keep   func(child, parent int) bool
		want   []int
	}{
		{name: "chain", root: 1, parent: map[int]int{2: 1, 3: 2, 4: 3, 9: 8}, want: []int{2, 3, 4}},
		{name: "fan-out", root: 1, parent: map[int]int{2: 1, 3: 1, 4: 2, 5: 3}, want: []int{2, 3, 4, 5}},
		{name: "cycle", root: 1, parent: map[int]int{2: 1, 3: 2, 1: 3}, want: []int{2, 3}},
		{name: "absent root", root: 7, parent: map[int]int{2: 1}, want: nil},
		{name: "keep prunes a subtree", root: 1, parent: map[int]int{2: 1, 3: 1, 4: 2, 5: 4, 6: 3},
			keep: func(child, _ int) bool { return child != 2 }, want: []int{3, 6}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := descendants(c.root, c.parent, c.keep)
			slices.Sort(got)
			if !slices.Equal(got, c.want) {
				t.Errorf("descendants(%d) = %v, want %v", c.root, got, c.want)
			}
		})
	}
}
