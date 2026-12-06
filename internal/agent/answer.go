package agent

import (
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"strings"

	"github.com/bobmcallan/satelle/internal/mdfence"
)

func LastObject(text string, keep func(json.RawMessage) bool) (json.RawMessage, bool) {
	return lastObject(text, "", keep)
}

func LastObjectLenient(text, member string, keep func(json.RawMessage) bool) (json.RawMessage, bool) {
	return lastObject(text, member, keep)
}

func lastObject(text, member string, keep func(json.RawMessage) bool) (json.RawMessage, bool) {
	var found json.RawMessage
	for i := strings.IndexByte(text, '{'); i >= 0; {
		var raw json.RawMessage
		if json.NewDecoder(strings.NewReader(text[i:])).Decode(&raw) == nil {
			if keep(raw) {
				found = raw
			}
		} else if member != "" {
			if fixed, ok := repairMember(text[i:], member); ok && json.Valid([]byte(fixed)) && keep(json.RawMessage(fixed)) {
				found = json.RawMessage(fixed)
			}
		}
		next := strings.IndexByte(text[i+1:], '{')
		if next < 0 {
			break
		}
		i += next + 1
	}
	return found, found != nil
}

func FencedObject(text, member string, keep func(json.RawMessage) bool) (json.RawMessage, int, bool) {
	var found json.RawMessage
	end := 0
	inFence, isJSON := false, false
	var fenceCh byte
	fenceCount, bodyStart := 0, 0
	for pos := 0; pos < len(text); {
		lineEnd, next := len(text), len(text)
		if nl := strings.IndexByte(text[pos:], '\n'); nl >= 0 {
			lineEnd, next = pos+nl, pos+nl+1
		}
		trimmed := strings.TrimSpace(text[pos:lineEnd])
		if inFence {
			if mdfence.Close(trimmed, fenceCh, fenceCount) {
				if isJSON {
					if raw, ok := fencedCandidate(text[bodyStart:pos], member, keep); ok {
						found, end = raw, next
					}
				}
				inFence = false
			}
		} else if ch, n, info, ok := mdfence.Open(trimmed); ok {
			inFence, isJSON = true, len(info) == 4 && strings.ToLower(info) == "json"
			fenceCh, fenceCount, bodyStart = ch, n, next
		}
		pos = next
	}
	return found, end, found != nil
}

func fencedCandidate(body, member string, keep func(json.RawMessage) bool) (json.RawMessage, bool) {
	body = strings.TrimSpace(body)
	if !strings.HasPrefix(body, "{") || !strings.HasSuffix(body, "}") {
		return nil, false
	}
	if json.Valid([]byte(body)) {
		return json.RawMessage(body), keep(json.RawMessage(body))
	}
	if fixed, ok := repairQuotes(body, member); ok && json.Valid([]byte(fixed)) && keep(json.RawMessage(fixed)) {
		return json.RawMessage(fixed), true
	}
	return nil, false
}

var memberKey = regexp.MustCompile(`"[^"]*"\s*:`)

func repairQuotes(body, member string) (string, bool) {
	open := -1
	for i := skipSpace(body, 1); open < 0; {
		if i >= len(body) || body[i] != '"' {
			return "", false
		}
		var key string
		n, ok := decodeAt(body, i, &key)
		if !ok {
			return "", false
		}
		i = skipSpace(body, n)
		if i >= len(body) || body[i] != ':' {
			return "", false
		}
		i = skipSpace(body, i+1)
		if key == member {
			if i >= len(body) || body[i] != '"' {
				return "", false
			}
			open = i
			break
		}
		var value json.RawMessage
		if n, ok = decodeAt(body, i, &value); !ok {
			return "", false
		}
		i = skipSpace(body, n)
		if i >= len(body) || body[i] != ',' {
			return "", false
		}
		i = skipSpace(body, i+1)
	}
	var strict string
	if n, ok := decodeAt(body, open, &strict); ok {
		if j := skipSpace(body, n); j < len(body) && (body[j] == ',' || body[j] == '}') {
			return "", false
		}
	}
	last := len(body) - 1
	closeQuote := strings.LastIndexByte(body[:last], '"')
	if closeQuote <= open || strings.TrimSpace(body[closeQuote+1:last]) != "" {
		return "", false
	}
	span := body[open+1 : closeQuote]
	if memberKey.MatchString(span) {
		return "", false
	}
	var b strings.Builder
	b.WriteString(body[:open+1])
	for k := 0; k < len(span); k++ {
		switch c := span[k]; {
		case c == '\\' && k+1 < len(span) && validEscape(span[k+1:]):
			b.WriteByte(c)
			b.WriteByte(span[k+1])
			k++
		case c == '\\':
			b.WriteString(`\\`)
		case c == '"':
			b.WriteString(`\"`)
		default:
			b.WriteByte(c)
		}
	}
	b.WriteString(body[closeQuote:])
	return b.String(), true
}

type Malformed struct {
	Start, Offset int
	Err           error
}

func MalformedObject(text, key string) (Malformed, bool) {
	keyRe := regexp.MustCompile(`(^|[^\\])"` + regexp.QuoteMeta(key) + `"\s*:`)
	var found Malformed
	ok := false
	seen := map[int]bool{}
	for _, m := range keyRe.FindAllStringIndex(text, -1) {
		q := m[0]
		if text[q] != '"' {
			q++
		}
		start, has := objectStart(text, q)
		if !has || seen[start] {
			continue
		}
		seen[start] = true
		var raw json.RawMessage
		err := json.NewDecoder(strings.NewReader(text[start:])).Decode(&raw)
		var f Malformed
		var se *json.SyntaxError
		switch {
		case errors.As(err, &se):
			f = Malformed{Start: start, Offset: start + int(se.Offset) - 1, Err: se}
		case errors.Is(err, io.ErrUnexpectedEOF):
			f = Malformed{Start: start, Offset: len(text), Err: err}
		default:
			continue
		}
		if !ok || f.Start > found.Start {
			found, ok = f, true
		}
	}
	return found, ok
}

func objectStart(text string, q int) (int, bool) {
	depth, inString := 0, false
	for i := q - 1; i >= 0; i-- {
		c := text[i]
		if c == '"' {
			n := 0
			for j := i - 1; j >= 0 && text[j] == '\\'; j-- {
				n++
			}
			if n%2 == 0 {
				inString = !inString
			}
			continue
		}
		if inString {
			continue
		}
		switch c {
		case '}':
			depth++
		case '{':
			if depth == 0 {
				return i, true
			}
			depth--
		}
	}
	return 0, false
}

func decodeAt(s string, i int, v any) (int, bool) {
	dec := json.NewDecoder(strings.NewReader(s[i:]))
	if dec.Decode(v) != nil {
		return 0, false
	}
	return i + int(dec.InputOffset()), true
}

func skipSpace(s string, i int) int {
	for i < len(s) && strings.IndexByte(" \t\r\n", s[i]) >= 0 {
		i++
	}
	return i
}

func repairMember(s, member string) (string, bool) {
	if s == "" || s[0] != '{' {
		return "", false
	}
	var b strings.Builder
	depth, repaired := 0, false
	expectValue, lastKey := false, ""
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '{', '[':
			depth++
			b.WriteByte(c)
		case '}', ']':
			depth--
			b.WriteByte(c)
			if depth == 0 {
				return b.String(), repaired
			}
		case ':':
			if depth == 1 {
				expectValue = true
			}
			b.WriteByte(c)
		case ',':
			if depth == 1 {
				expectValue = false
			}
			b.WriteByte(c)
		case '"':
			isValue := depth == 1 && expectValue
			target := isValue && lastKey == member
			start := i + 1
			b.WriteByte(c)
			i++
			closed := false
			for ; i < len(s); i++ {
				d := s[i]
				if d == '"' {
					b.WriteByte(d)
					closed = true
					break
				}
				if d != '\\' {
					b.WriteByte(d)
					continue
				}
				if i+1 >= len(s) {
					return "", false
				}
				if target && !validEscape(s[i+1:]) {
					b.WriteString(`\\`)
					repaired = true
					continue
				}
				b.WriteByte(d)
				b.WriteByte(s[i+1])
				i++
			}
			if !closed {
				return "", false
			}
			if depth == 1 {
				if isValue {
					expectValue = false
				} else {
					lastKey = s[start:i]
				}
			}
		default:
			b.WriteByte(c)
		}
	}
	return "", false
}

func validEscape(rest string) bool {
	switch rest[0] {
	case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
		return true
	case 'u':
		if len(rest) < 5 {
			return false
		}
		for _, h := range rest[1:5] {
			if !strings.ContainsRune("0123456789abcdefABCDEF", h) {
				return false
			}
		}
		return true
	}
	return false
}
