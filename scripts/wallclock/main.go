package main

import (
	"fmt"
	"io"
	"os"
)

const usage = "usage: wallclock check|report [root]"

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) < 1 || len(args) > 2 || (args[0] != "check" && args[0] != "report") {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	root := "."
	if len(args) == 2 {
		root = args[1]
	}
	l, err := newLinter(root)
	if err != nil {
		fmt.Fprintln(stderr, "wallclock:", err)
		return 2
	}
	found, err := l.scan()
	if err != nil {
		fmt.Fprintln(stderr, "wallclock:", err)
		return 2
	}
	if args[0] == "report" {
		report(stdout, found)
		return 0
	}
	for _, v := range found {
		fmt.Fprintln(stdout, v.text())
	}
	fmt.Fprintf(stderr, "wallclock: %d violation(s)\n", len(found))
	if len(found) > 0 {
		return 1
	}
	return 0
}

func report(w io.Writer, found []violation) {
	packages := 0
	for i := 0; i < len(found); {
		j := i
		for j < len(found) && found[j].dir == found[i].dir {
			j++
		}
		packages++
		fmt.Fprintf(w, "%s: %d violation(s)\n", found[i].dir, j-i)
		for _, v := range found[i:j] {
			fmt.Fprintf(w, "  %s\n", v.text())
		}
		i = j
	}
	fmt.Fprintf(w, "wallclock: %d violation(s) in %d package(s)\n", len(found), packages)
}
