// Package sql parses and runs a small SQL dialect on top of package table.
package sql

import (
	"errors"
	"fmt"
	"strings"
)

// MaxQuerySize limits the length of a query text in bytes.
const MaxQuerySize = 1 << 20

// ErrIncomplete reports a query that ends inside a quoted string.
var ErrIncomplete = errors.New("unterminated quoted text")

type tokenKind int

const (
	tokenEnd    tokenKind = iota
	tokenWord             // identifier or keyword, folded to lower case
	tokenQuoted           // "identifier"
	tokenNumber
	tokenString // 'text'
	tokenSymbol
)

type token struct {
	kind tokenKind
	text string
	pos  int
}

func (t token) String() string {
	if t.kind == tokenEnd {
		return "end of query"
	}
	return fmt.Sprintf("%q", t.text)
}

// syntaxError adds the byte position, counted from 1.
func syntaxError(pos int, format string, args ...any) error {
	return fmt.Errorf("syntax error at position %d: %w", pos+1, fmt.Errorf(format, args...))
}

func isLetter(c byte) bool { return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
func isDigit(c byte) bool  { return c >= '0' && c <= '9' }

// tokenize splits a query into tokens. The last token has kind tokenEnd.
func tokenize(src string) ([]token, error) {
	if len(src) > MaxQuerySize {
		return nil, fmt.Errorf("query is longer than %d bytes", MaxQuerySize)
	}
	var out []token
	for i := 0; i < len(src); {
		c, start := src[i], i
		switch {
		case strings.IndexByte(" \t\r\n", c) >= 0:
			i++
		case strings.HasPrefix(src[i:], "--"):
			for i < len(src) && src[i] != '\n' {
				i++
			}
		case isLetter(c):
			for i < len(src) && (isLetter(src[i]) || isDigit(src[i])) {
				i++
			}
			out = append(out, token{tokenWord, strings.ToLower(src[start:i]), start})
		case isDigit(c):
			for i < len(src) && isDigit(src[i]) {
				i++
			}
			if i < len(src) && isLetter(src[i]) {
				return nil, syntaxError(start, "invalid number")
			}
			out = append(out, token{tokenNumber, src[start:i], start})
		case c == '\'' || c == '"':
			text, size, err := quoted(src[i:])
			if err != nil {
				return nil, syntaxError(start, "%w", err)
			}
			kind := tokenString
			if c == '"' {
				kind = tokenQuoted
			}
			out = append(out, token{kind, text, start})
			i += size
		default:
			size := 1
			if i+1 < len(src) {
				switch src[i : i+2] {
				case "<=", ">=", "<>", "!=":
					size = 2
				}
			}
			if size == 1 && strings.IndexByte("(),;*=<>+-/%?", c) < 0 {
				return nil, syntaxError(start, "unexpected character %q", c)
			}
			i += size
			out = append(out, token{tokenSymbol, src[start:i], start})
		}
	}
	return append(out, token{kind: tokenEnd, pos: len(src)}), nil
}

// quoted reads text up to the matching quote. A doubled quote stands for one.
func quoted(src string) (text string, size int, err error) {
	var b strings.Builder
	quote := src[0]
	for i := 1; i < len(src); i++ {
		if src[i] != quote {
			b.WriteByte(src[i])
			continue
		}
		if i+1 < len(src) && src[i+1] == quote {
			b.WriteByte(quote)
			i++
			continue
		}
		return b.String(), i + 1, nil
	}
	return "", 0, ErrIncomplete
}
