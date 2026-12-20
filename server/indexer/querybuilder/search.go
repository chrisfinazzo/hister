package querybuilder

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/asciimoo/nogon/server/indexer/searchschema"
)

const (
	maxAliasDepth = 16
	maxAliasBytes = 64 << 10
)

type aliasExpander struct {
	aliases map[string]string
	budget  int
}

// ExpandAliases replaces bare words, preserving the original spelling and
// spacing of everything else, including quoted phrases and escaped operators.
func ExpandAliases(input string, aliases map[string]string) (string, error) {
	if len(aliases) == 0 {
		return input, nil
	}
	// Charge every use, including repeated branches of a nested definition.
	expander := aliasExpander{aliases: aliases, budget: maxAliasBytes}
	return expander.expand(input, nil)
}

// ExpandMutationAliases ignores ordering introduced by aliases. A sort alone
// must leave an empty filter, never the implicit match all used by searches.
func ExpandMutationAliases(input string, aliases map[string]string) (string, error) {
	expanded, err := ExpandAliases(input, aliases)
	if err != nil || expanded == input {
		return expanded, err
	}
	return splitDirectives(expanded).QueryText(), nil
}

// Only bare words are eligible for aliases and field name suggestions.
// Skip entire field groups, including quoted and negated values.
func (lexer *Lexer) nextBareWord() (Token, bool) {
	fieldDepth := 0
	for {
		field := lexer.pendingField != ""
		token, err := lexer.NextToken()
		if err != nil || token.Type == TokenEOF {
			return Token{}, false
		}
		if fieldDepth > 0 {
			if lexer.depth < fieldDepth {
				fieldDepth = 0
			}
			continue
		}
		if field && token.Type == TokenLeftParen {
			fieldDepth = lexer.depth
		}
		if !field && token.Type == TokenWord && token.Value != "*" {
			return token, true
		}
	}
}

func (a *aliasExpander) expand(input string, path []string) (string, error) {
	lexer := New(input)
	var out strings.Builder
	consumed := 0
	for token, ok := lexer.nextBareWord(); ok; token, ok = lexer.nextBareWord() {
		value, ok := a.aliases[token.Value]
		if !ok || string(lexer.input[token.start:token.end]) != token.Value {
			continue
		}
		if _, directive := sortDirective(token); directive {
			continue
		}
		// A synonym definition such as go = (go|golang) keeps its own word.
		if len(path) > 0 && path[len(path)-1] == token.Value {
			continue
		}
		replacement, err := a.replacement(token.Value, value, path, lexer.depth > 0)
		if err != nil {
			if len(path) > 0 {
				return "", err
			}
			return "", diagnostic(token, "invalid alias %q: %w", token.Value, err)
		}
		out.WriteString(string(lexer.input[consumed:token.start]))
		out.WriteString(replacement)
		consumed = token.end
	}
	if consumed == 0 {
		return input, nil
	}
	out.WriteString(string(lexer.input[consumed:]))
	return out.String(), nil
}

// SuggestFieldCorrection offers a correction in the original query without
// changing the expression used for matching or expanding the user's aliases.
func SuggestFieldCorrection(input string, aliases map[string]string) string {
	if !strings.Contains(input, ":") {
		return ""
	}
	var fields []searchschema.FieldDefinition
	lexer := New(input)
	for token, ok := lexer.nextBareWord(); ok; token, ok = lexer.nextBareWord() {
		if _, alias := aliases[token.Value]; alias {
			continue
		}
		if !strings.Contains(token.Value, ":") {
			continue
		}
		raw := string(lexer.input[token.start:token.end])
		name, value, _ := strings.Cut(raw, ":")
		if len(name) < 3 || strings.Trim(name, "abcdefghijklmnopqrstuvwxyz_") != "" || strings.HasPrefix(value, "//") {
			continue
		}
		if fields == nil {
			fields = searchschema.Fields()
		}
		var correction string
		for _, field := range fields {
			if !field.Visible || !oneFieldEdit(name, field.Name) {
				continue
			}
			if correction != "" {
				correction = "" // More than one equally close field.
				break
			}
			correction = field.Name
		}
		if correction == "" {
			continue
		}
		suggestion := string(lexer.input[:token.start]) + correction + string(lexer.input[token.start+len(name):])
		// Changing a word into a field can make its value invalid. Validate
		// at most one candidate per request, without running another search.
		expanded, err := ExpandAliases(suggestion, aliases)
		if err != nil {
			return ""
		}
		if _, err := BuildValidated(ParseSearch(expanded).QueryText()); err != nil {
			return ""
		}
		return suggestion
	}
	return ""
}

// Field names are ASCII. Accept a single insertion, deletion, substitution
// or adjacent transposition without allocating an edit distance matrix.
func oneFieldEdit(a, b string) bool {
	// For short names, only accept transpositions. For example, "urn:"
	// is a common URI scheme one substitution away from "url:".
	short := len(b) <= 3
	if len(a) > len(b) {
		a, b = b, a
	}
	if len(b)-len(a) > 1 {
		return false
	}
	for len(a) > 0 && a[0] == b[0] {
		a, b = a[1:], b[1:]
	}
	if len(a) != len(b) {
		return !short && a == b[1:]
	}
	return !short && len(a) > 0 && a[1:] == b[1:] ||
		len(a) > 1 && a[0] == b[1] && a[1] == b[0] && a[2:] == b[2:]
}

// Parse definitions independently so an incomplete alias cannot consume the
// next search term and negation always applies to the whole replacement.
func (a *aliasExpander) replacement(name, value string, path []string, inGroup bool) (string, error) {
	if len(path) >= maxAliasDepth {
		return "", fmt.Errorf("alias nesting exceeds %d levels", maxAliasDepth)
	}
	a.budget -= len(value)
	if a.budget < 0 {
		return "", fmt.Errorf("alias expansion exceeds %d KiB", maxAliasBytes>>10)
	}
	value = strings.TrimSpace(value)
	if value == name || slices.Contains(path, name) {
		return "", fmt.Errorf("alias cycle through %q", name)
	}
	if value == "" {
		return "", errors.New("empty definition")
	}
	value, err := a.expand(value, append(path, name))
	if err != nil {
		return "", err
	}
	// Ordering belongs outside the group. Preserve the final directive at
	// this point in the query so a later explicit sort can still override it.
	var order string
	if strings.Contains(value, "sort:") {
		search := splitDirectives(value)
		if search.HasSort {
			if search.Text == "" {
				return value, nil
			}
			value = search.Text
			if !inGroup {
				order = " sort:" + searchschema.Sort(search.Sort).Value
			}
		}
	}
	tokens, err := Tokenize(value)
	if err != nil {
		return "", err
	}
	root, err := parseExpression(tokens)
	if err != nil {
		return "", err
	}
	// Unquoted URL regexps would otherwise absorb an adjacent Boolean pipe.
	if root.kind == expressionAnd || root.kind == expressionOr || strings.Contains(value, "url_re:") {
		value = "(" + value + ")"
	}
	return value + order, nil
}

// SearchExpression separates search directives from text matched by Bleve.
type SearchExpression struct {
	Text    string
	Sort    string
	HasSort bool
	source  string
}

// QueryText excludes search directives while keeping source positions intact
// for diagnostics. Text remains the compact form for display.
func (e SearchExpression) QueryText() string {
	if e.HasSort {
		return e.source
	}
	return e.Text
}

// ParseSearch separates supported search directives while preserving the
// remaining tokens for normal query building. Invalid directives remain
// searchable text.
func ParseSearch(input string) SearchExpression {
	expression := splitDirectives(input)
	if expression.HasSort && expression.Text == "" {
		expression.Text = "*"
		expression.source = "*"
	}
	return expression
}

func splitDirectives(input string) SearchExpression {
	expression := SearchExpression{Text: input}
	tokens, err := Tokenize(input)
	if err != nil {
		return expression
	}

	runes := []rune(input)
	parts := make([]string, 0, len(tokens))
	depth, consumed := 0, 0
	for i, token := range tokens {
		switch token.Type {
		case TokenLeftParen:
			depth++
		case TokenRightParen:
			depth--
		}
		if depth != 0 || (i > 0 && (tokens[i-1].Type == TokenNot || tokens[i-1].Type == TokenField)) {
			continue
		}
		if sortMode, ok := sortDirective(token); ok {
			if before := strings.TrimSpace(string(runes[consumed:token.start])); before != "" {
				parts = append(parts, before)
			}
			consumed = token.end
			expression.Sort = sortMode
			expression.HasSort = true
			for j := token.start; j < token.end; j++ {
				runes[j] = ' '
			}
		}
	}
	if !expression.HasSort {
		return expression
	}

	if after := strings.TrimSpace(string(runes[consumed:])); after != "" {
		parts = append(parts, after)
	}
	expression.Text = strings.Join(parts, " ")
	expression.source = string(runes)
	return expression
}

func sortDirective(token Token) (string, bool) {
	if token.Type != TokenWord {
		return "", false
	}
	value, ok := strings.CutPrefix(token.Value, "sort:")
	if !ok {
		return "", false
	}
	definition, ok := searchschema.LookupSort(value)
	if !ok {
		return "", false
	}
	if definition.Default {
		return "", true
	}
	return definition.Value, true
}
