package querybuilder

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/asciimoo/nogon/server/indexer/searchschema"
)

type TokenType int

const (
	TokenWord TokenType = iota
	TokenQuoted
	TokenField
	TokenAnd
	TokenOr
	TokenNot
	TokenLeftParen
	TokenRightParen
	TokenEOF
)

type Token struct {
	Type  TokenType
	Value string
	start int
	end   int
	// Byte offsets in Value, independent of the source rune positions.
	literalWildcards []int
}

type tokenValue struct {
	strings.Builder
	literalWildcards []int
}

func (v *tokenValue) writeEscaped(ch rune) {
	if ch == '*' || ch == '?' {
		v.literalWildcards = append(v.literalWildcards, v.Len())
	}
	v.WriteRune(ch)
}

func (v *tokenValue) token(kind TokenType) Token {
	return Token{Type: kind, Value: v.String(), literalWildcards: v.literalWildcards}
}

type Lexer struct {
	input        []rune
	pos          int
	depth        int
	pendingField string
}

func New(input string) *Lexer {
	return &Lexer{input: []rune(input)}
}

func (t Token) String() string {
	return fmt.Sprintf("[%d: %q]", t.Type, t.Value)
}

func (l *Lexer) NextToken() (Token, error) {
	for l.pos < len(l.input) && unicode.IsSpace(l.input[l.pos]) {
		l.pos++
	}
	start := l.pos
	if start == len(l.input) {
		return Token{Type: TokenEOF, start: start, end: start}, nil
	}
	field := l.pendingField
	l.pendingField = ""
	var token Token
	var err error
	switch ch := l.input[l.pos]; {
	case ch == '"':
		token, err = l.readQuoted(field == "url_re")
	case field == "url_re":
		token = l.readRawValue(true)
	case ch == '-' && l.pos+1 < len(l.input) && !unicode.IsSpace(l.input[l.pos+1]) && !strings.ContainsRune(")|", l.input[l.pos+1]):
		l.pos++
		token = Token{Type: TokenNot, Value: "-"}
		l.pendingField = field
	case ch == '(':
		l.pos++
		l.depth++
		token = Token{Type: TokenLeftParen, Value: "("}
	case ch == ')':
		l.pos++
		l.depth--
		token = Token{Type: TokenRightParen, Value: ")"}
	case ch == '|':
		l.pos++
		token = Token{Type: TokenOr, Value: "|"}
	case field == "url" || field == "id":
		token = l.readRawValue(false)
	default:
		token = l.readWord(field != "")
	}
	token.start, token.end = start, l.pos
	return token, err
}

func (l *Lexer) readQuoted(regexp bool) (Token, error) {
	start := l.pos
	l.pos++
	var value tokenValue
	for l.pos < len(l.input) {
		ch := l.input[l.pos]
		l.pos++
		if ch == '"' {
			return value.token(TokenQuoted), nil
		}
		if ch == '\\' && l.pos < len(l.input) {
			next := l.input[l.pos]
			l.pos++
			if !regexp && (next == '*' || next == '?') {
				value.writeEscaped(next)
				continue
			}
			if next != '"' && (next != '\\' || regexp) {
				value.WriteRune(ch)
			}
			ch = next
		}
		value.WriteRune(ch)
	}
	return Token{}, diagnostic(Token{start: start}, "unclosed quote; add a closing double quote")
}

// URL and regexp values keep their own parentheses. An unmatched closing
// parenthesis ends the surrounding query group. Pipes in an unquoted regexp
// belong to the regexp; quote the pattern to separate it from a Boolean pipe.
func (l *Lexer) readRawValue(regexp bool) Token {
	var value tokenValue
	depth := 0
	inClass := false
	for l.pos < len(l.input) && !unicode.IsSpace(l.input[l.pos]) {
		ch := l.input[l.pos]
		if ch == '\\' && l.pos+1 < len(l.input) {
			l.pos++
			if regexp {
				value.WriteRune(ch)
				value.WriteRune(l.input[l.pos])
			} else {
				value.writeEscaped(l.input[l.pos])
			}
			l.pos++
			continue
		}
		if regexp && ch == '[' {
			inClass = true
		} else if ch == ']' {
			inClass = false
		}
		if !inClass {
			if ch == '(' {
				depth++
			} else if ch == ')' {
				if depth == 0 && l.depth > 0 {
					break
				}
				depth--
			} else if ch == '|' && depth == 0 && !regexp {
				break
			}
		}
		value.WriteRune(ch)
		l.pos++
	}
	return value.token(TokenWord)
}

func (l *Lexer) readWord(fieldValue bool) Token {
	var value tokenValue
	escaped := false
	for l.pos < len(l.input) {
		ch := l.input[l.pos]
		if unicode.IsSpace(ch) || strings.ContainsRune("()|\"", ch) {
			break
		}
		l.pos++
		if ch == '\\' && l.pos < len(l.input) {
			escaped = true
			value.writeEscaped(l.input[l.pos])
			l.pos++
			continue
		}
		if ch == ':' && !fieldValue && !escaped && isQueryField(value.String()) {
			l.pendingField = value.String()
			return Token{Type: TokenField, Value: value.String()}
		}
		value.WriteRune(ch)
	}
	token := value.token(TokenWord)
	if !escaped && !fieldValue {
		switch token.Value {
		case "AND":
			token.Type = TokenAnd
		case "OR":
			token.Type = TokenOr
		case "NOT":
			token.Type = TokenNot
		}
	}
	return token
}

func isQueryField(name string) bool {
	_, ok := searchschema.Field(name)
	return ok || (strings.HasPrefix(name, "metadata.") && len(name) > len("metadata."))
}

func Tokenize(input string) ([]Token, error) {
	lexer := New(input)
	var tokens []Token
	for {
		token, err := lexer.NextToken()
		if err != nil {
			return tokens, err
		}
		if token.Type == TokenEOF {
			return tokens, nil
		}
		tokens = append(tokens, token)
	}
}
