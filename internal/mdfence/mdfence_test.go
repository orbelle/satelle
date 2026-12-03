package mdfence

import "testing"

func TestOpen(t *testing.T) {
	for _, c := range []struct {
		line string
		ch   byte
		n    int
		info string
		ok   bool
	}{
		{"```", '`', 3, "", true},
		{"```json", '`', 3, "json", true},
		{"~~~~ go extra", '~', 4, "go", true},
		{"````json\tx", '`', 4, "json", true},
		{"``", 0, 0, "", false},
		{"``json", 0, 0, "", false},
		{"```js`on", 0, 0, "", false},
		{"~~~a`b", '~', 3, "a`b", true},
		{"text", 0, 0, "", false},
	} {
		ch, n, info, ok := Open(c.line)
		if ch != c.ch || n != c.n || info != c.info || ok != c.ok {
			t.Errorf("Open(%q) = %q %d %q %v, want %q %d %q %v", c.line, ch, n, info, ok, c.ch, c.n, c.info, c.ok)
		}
	}
}

func TestClose(t *testing.T) {
	for _, c := range []struct {
		line string
		ch   byte
		min  int
		want bool
	}{
		{"```", '`', 3, true},
		{"````  ", '`', 3, true},
		{"``", '`', 3, false},
		{"```", '`', 4, false},
		{"```json", '`', 3, false},
		{"~~~", '`', 3, false},
		{"~~~", '~', 3, true},
	} {
		if got := Close(c.line, c.ch, c.min); got != c.want {
			t.Errorf("Close(%q, %q, %d) = %v, want %v", c.line, c.ch, c.min, got, c.want)
		}
	}
}
