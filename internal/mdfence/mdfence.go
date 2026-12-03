package mdfence

import "strings"

func Open(trimmed string) (byte, int, string, bool) {
	if len(trimmed) < 3 {
		return 0, 0, "", false
	}
	ch := trimmed[0]
	if ch != '`' && ch != '~' {
		return 0, 0, "", false
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == ch {
		n++
	}
	if n < 3 {
		return 0, 0, "", false
	}
	rest := strings.TrimSpace(trimmed[n:])
	if ch == '`' && strings.ContainsRune(rest, '`') {
		return 0, 0, "", false
	}
	lang := rest
	if i := strings.IndexAny(rest, " \t"); i >= 0 {
		lang = rest[:i]
	}
	return ch, n, lang, true
}

func Close(trimmed string, ch byte, minCount int) bool {
	n := 0
	for n < len(trimmed) && trimmed[n] == ch {
		n++
	}
	return n >= minCount && strings.TrimSpace(trimmed[n:]) == ""
}
