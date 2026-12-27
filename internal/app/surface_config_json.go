package app

import (
	"bytes"
	"encoding/json"
	"io"
	"strconv"
	"strings"

	"github.com/tdewolff/parse/v2"
	"github.com/tdewolff/parse/v2/js"
)

// Use the JS lexer for Unicode identifiers, comments, escaped quotes and
// continued lines, but accept only data. Never parse or evaluate expressions.
type extendedJSON struct {
	*configReader
	lexer *js.Lexer
	kind  js.TokenType
	raw   []byte
	five  bool
}

func (r *configReader) readExtendedJSON(format string) bool {
	j := extendedJSON{configReader: r, lexer: js.NewLexer(parse.NewInputString(r.text[r.pos:])), five: format == "JSON5"}
	j.next()
	if j.kind != js.ErrorToken && !j.value(-1, 0, format) {
		return false
	}
	return j.kind == js.ErrorToken && j.lexer.Err() == io.EOF && j.pos == len(j.text)
}

func (j *extendedJSON) next() {
	for {
		j.pos += len(j.raw)
		j.kind, j.raw = j.lexer.Next()
		switch j.kind {
		case js.WhitespaceToken, js.LineTerminatorToken:
			if !j.five && len(bytes.Trim(j.raw, " \t\r\n")) != 0 {
				return
			}
		case js.CommentToken, js.CommentLineTerminatorToken:
			if len(j.raw) == 0 || j.raw[0] != '/' {
				return
			}
		default:
			return
		}
	}
}

func (j *extendedJSON) value(parent, depth int, name string) bool {
	id := j.addNode(parent, depth, name)
	if id < 0 {
		return false
	}
	switch j.kind {
	case js.OpenBraceToken, js.OpenBracketToken:
		end := js.CloseBraceToken
		if j.kind == js.OpenBracketToken {
			end = js.CloseBracketToken
			j.nodes[id].array = true
		}
		j.next()
		for j.kind != end {
			key := ""
			if end == js.CloseBraceToken {
				key = string(j.raw)
				if j.kind == js.StringToken {
					if !j.validString() {
						return false
					}
					if inner := key[1 : len(key)-1]; !strings.Contains(inner, "\\") && strings.TrimSpace(inner) == inner {
						key = inner
					}
				} else if !j.five || !js.IsIdentifierName(j.kind) || !validJSON5Key(j.raw) {
					return false
				}
				j.next()
				if j.kind != js.ColonToken {
					return false
				}
				j.next()
			}
			if !j.value(id, depth+1, key) {
				return false
			}
			if j.kind == end {
				break
			}
			if j.kind != js.CommaToken {
				return false
			}
			j.next() // Both dialects allow a trailing comma.
		}
	case js.NullToken, js.TrueToken, js.FalseToken:
	case js.StringToken:
		if !j.validString() {
			return false
		}
	default:
		if j.kind == js.SubToken || j.kind == js.AddToken {
			if j.kind == js.AddToken && !j.five {
				return false
			}
			j.next()
			if j.pos != j.nodes[id].start+1 {
				return false
			}
		}
		switch j.kind {
		case js.IntegerToken, js.DecimalToken, js.HexadecimalToken:
			if !j.five && !json.Valid(j.raw) || bytes.ContainsAny(j.raw, "_n") {
				return false
			}
		default:
			if !j.five || (string(j.raw) != "NaN" && string(j.raw) != "Infinity") {
				return false
			}
		}
	}
	j.nodes[id].end = j.pos + len(j.raw)
	j.next()
	return true
}

func (j *extendedJSON) validString() bool {
	if !j.five {
		return json.Valid(j.raw)
	}
	// The lexer checks delimiters and line continuations but allows JS-only
	// escapes. JSON5 hex and Unicode escapes have fixed lengths.
	for i := 1; i < len(j.raw)-1; i++ {
		if j.raw[i] != '\\' {
			continue
		}
		i++
		var n int
		switch j.raw[i] {
		case 'x':
			n = 2
		case 'u':
			n = 4
		case '0':
			if i+1 < len(j.raw) && j.raw[i+1] >= '0' && j.raw[i+1] <= '9' {
				return false
			}
		default:
			if j.raw[i] >= '1' && j.raw[i] <= '9' {
				return false
			}
		}
		for ; n > 0; n-- {
			i++
			if i >= len(j.raw) || strings.IndexByte("0123456789abcdefABCDEF", j.raw[i]) < 0 {
				return false
			}
		}
	}
	return true
}

// The JavaScript lexer treats a backslash as a possible identifier character.
// JSON5 accepts only fixed-length Unicode escapes here. Test the character
// they stand for, retaining the original spelling in the tree.
func validJSON5Key(raw []byte) bool {
	first := true
	for {
		i := bytes.IndexByte(raw, '\\')
		if i < 0 {
			return true
		}
		if i+6 > len(raw) || raw[i+1] != 'u' {
			return false
		}
		value, err := strconv.ParseUint(string(raw[i+2:i+6]), 16, 16)
		if err != nil || value == '\\' {
			return false
		}
		char := []byte(string(rune(value)))
		if first && i == 0 {
			if !js.IsIdentifierStart(char) {
				return false
			}
		} else if !js.IsIdentifierContinue(char) {
			return false
		}
		first = false
		raw = raw[i+6:]
	}
}
