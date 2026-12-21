package querybuilder

import (
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/asciimoo/nogon/server/indexer/searchschema"
	"github.com/asciimoo/nogon/server/languages"
)

type expressionKind uint8

const (
	expressionTerm expressionKind = iota
	expressionPhrase
	expressionField
	expressionAnd
	expressionOr
	expressionNot
	expressionAll
	expressionNone
)

// expression represents matching requirements independently of Bleve scoring.
// Field nodes supply a default field to their descendants; an explicit nested
// field overrides that default.
type expression struct {
	kind             expressionKind
	value            string
	field            string
	literalWildcards []int
	numeric          *numericFilter
	children         []*expression
}

// Numeric filters are resolved before Boolean simplification so an invalid
// value cannot disappear from a branch or fall back to a text search.
type numericFilter struct {
	field                      string
	min, max                   *float64
	inclusiveMin, inclusiveMax bool
}

const maxExpressionDepth = 128

var errExpressionDepth = errors.New("query nesting exceeds 128 levels")

type expressionParser struct {
	tokens []Token
	pos    int
	depth  int
	now    time.Time
}

func parseExpression(tokens []Token) (*expression, error) {
	if len(tokens) == 0 {
		return &expression{kind: expressionNone}, nil
	}
	p := expressionParser{tokens: tokens, now: time.Now()}
	root, err := p.parseOr("")
	if err != nil {
		return nil, err
	}
	if p.pos != len(tokens) {
		return nil, diagnostic(p.current(), "unexpected closing parenthesis; remove it or add an opening parenthesis")
	}
	return root, nil
}

func (p *expressionParser) current() Token {
	if p.pos == len(p.tokens) {
		end := p.tokens[len(p.tokens)-1].end
		return Token{Type: TokenEOF, start: end, end: end}
	}
	return p.tokens[p.pos]
}

func (p *expressionParser) parseOr(field string) (*expression, error) {
	first, err := p.parseAnd(field)
	if err != nil {
		return nil, err
	}
	children := []*expression{first}
	for p.current().Type == TokenOr {
		operator := p.current()
		p.pos++
		if err := p.requireOperand(operator); err != nil {
			return nil, err
		}
		next, err := p.parseAnd(field)
		if err != nil {
			return nil, err
		}
		children = append(children, next)
	}
	return compoundExpression(expressionOr, children), nil
}

func (p *expressionParser) parseAnd(field string) (*expression, error) {
	first, err := p.parseUnary(field)
	if err != nil {
		return nil, err
	}
	children := []*expression{first}
	for {
		switch p.current().Type {
		case TokenEOF, TokenRightParen, TokenOr:
			return compoundExpression(expressionAnd, children), nil
		case TokenAnd:
			operator := p.current()
			p.pos++
			if err := p.requireOperand(operator); err != nil {
				return nil, err
			}
		}
		next, err := p.parseUnary(field)
		if err != nil {
			return nil, err
		}
		children = append(children, next)
	}
}

func (p *expressionParser) requireOperand(operator Token) error {
	switch p.current().Type {
	case TokenEOF, TokenRightParen, TokenAnd, TokenOr:
		if operator.Type == TokenField {
			return diagnostic(operator, "expected a value after %s:", operator.Value)
		}
		return diagnostic(operator, "expected a term after %s", operator.Value)
	default:
		return nil
	}
}

func (p *expressionParser) parseUnary(field string) (*expression, error) {
	if p.depth >= maxExpressionDepth {
		return nil, diagnostic(p.current(), "%w", errExpressionDepth)
	}
	p.depth++
	defer func() { p.depth-- }()
	token := p.current()
	if token.Type == TokenEOF {
		return nil, diagnostic(token, "expected a term at end of query")
	}
	p.pos++
	switch token.Type {
	case TokenWord, TokenQuoted:
		if token.Value == "" {
			return nil, diagnostic(token, "empty quoted value; add text between the quotes")
		}
		return p.parseValue(field, token)
	case TokenNot, TokenField:
		if err := p.requireOperand(token); err != nil {
			return nil, err
		}
		kind := expressionNot
		if token.Type == TokenField {
			kind = expressionField
			field = token.Value
		} else if token.Value == "-" && field != "" && p.current().Type == TokenWord {
			// A negative number must not turn into a broad exclusion.
			definition, _ := searchschema.Field(field)
			if definition.Kind == searchschema.FieldKindInteger || definition.Kind == searchschema.FieldKindNumericRange {
				return nil, diagnostic(token, "expected a nonnegative value for %s. To exclude a value, use -%s:1", field, field)
			}
		}
		child, err := p.parseUnary(field)
		if err != nil {
			return nil, err
		}
		return &expression{kind: kind, value: token.Value, children: []*expression{child}}, nil
	case TokenLeftParen:
		if p.current().Type == TokenEOF {
			return nil, diagnostic(token, "unclosed group; add a term and a closing parenthesis")
		}
		if p.current().Type == TokenRightParen {
			return nil, diagnostic(token, "empty group; add a term between the parentheses")
		}
		child, err := p.parseOr(field)
		if err != nil {
			return nil, err
		}
		if p.current().Type != TokenRightParen {
			return nil, diagnostic(token, "unclosed group; add a closing parenthesis")
		}
		p.pos++
		return child, nil
	default:
		return nil, diagnostic(token, "expected a term, found %q", token.Value)
	}
}

func (p *expressionParser) parseValue(name string, token Token) (*expression, error) {
	e := &expression{kind: expressionTerm, field: name, value: token.Value, literalWildcards: token.literalWildcards}
	if token.Type == TokenQuoted {
		e.kind = expressionPhrase
	}
	if name == "" {
		return e, nil
	}
	field, _ := searchschema.Field(name)
	switch field.Kind {
	case searchschema.FieldKindSite:
		if !validSite(token.Value) {
			return nil, diagnostic(token, "expected a hostname without a scheme, port, path or wildcard, such as site:example.com")
		}
	case searchschema.FieldKindExists:
		resolved, ok := searchschema.PresenceField(token.Value)
		if !ok {
			return nil, diagnostic(token, "unsupported presence filter. Try has:label or has:metadata.author")
		}
		e.value = resolved
	case searchschema.FieldKindText:
		if field.Name == "language" && !strings.ContainsAny(token.Value, "*?") {
			resolved, err := languages.Resolve(token.Value)
			if err != nil {
				return nil, diagnostic(token, "invalid language tag. Try language:en, language:en-US or language:unknown")
			}
			e.value = resolved.Tag
		}
	case searchschema.FieldKindTime:
		filter, ok := parseTimeFilter(name, token.Value, p.now)
		if !ok {
			if strings.Contains(token.Value, "..") {
				return nil, diagnostic(token, "expected a calendar range in date order. Try %s:2026-04..2026-06", name)
			}
			return nil, diagnostic(token, "expected a date or time comparison. Try %s:2026-04, %s:<7d or %s:>=2026-01-01", name, name, name)
		}
		e.numeric = filter
	case searchschema.FieldKindEnum:
		v, ok := searchschema.Value(field.ValueSet, token.Value)
		if !ok {
			return nil, diagnostic(token, "invalid document type. Use type:web, type:file, type:local or type:remote")
		}
		e.numeric = &numericFilter{field: field.IndexField, min: v.Min, max: v.Max, inclusiveMin: true}
	case searchschema.FieldKindInteger:
		v, ok := parseCount(token.Value)
		if !ok {
			return nil, diagnostic(token, "expected a nonnegative integer for %s, such as %s:3", name, name)
		}
		e.numeric = &numericFilter{field: field.IndexField, min: v, max: v, inclusiveMin: true, inclusiveMax: true}
	case searchschema.FieldKindNumericRange:
		lower, upper, ranged := strings.Cut(token.Value, "..")
		if !ranged {
			upper = lower
		}
		min, validMin := parseCount(lower)
		max, validMax := parseCount(upper)
		if !validMin || !validMax || (min == nil && max == nil) {
			return nil, diagnostic(token, "expected a nonnegative visit count or range, such as %s:3, %s:2..4 or %s:5..", name, name, name)
		}
		if min != nil && max != nil && *min > *max {
			return nil, diagnostic(token, "the lower bound of %s exceeds the upper bound. Try %s:%s..%s", name, name, upper, lower)
		}
		e.numeric = &numericFilter{field: field.IndexField, min: min, max: max, inclusiveMin: true, inclusiveMax: true}
	}
	return e, nil
}

// Bleve indexes numbers as float64. Reject integers that could round to a
// different count or owner, and leave open range bounds unset.
func parseCount(s string) (*float64, bool) {
	if s == "" {
		return nil, true
	}
	n, err := strconv.ParseUint(s, 10, 53)
	if err != nil {
		return nil, false
	}
	return new(float64(n)), true
}

func compoundExpression(kind expressionKind, children []*expression) *expression {
	if len(children) == 1 {
		return children[0]
	}
	return &expression{kind: kind, children: children}
}

func simplifyExpression(e *expression) *expression {
	for i, child := range e.children {
		e.children[i] = simplifyExpression(child)
	}
	switch e.kind {
	case expressionTerm:
		if e.field == "" && e.value == "*" && len(e.literalWildcards) == 0 {
			return &expression{kind: expressionAll}
		}
	case expressionNot:
		child := e.children[0]
		switch child.kind {
		case expressionAll:
			return &expression{kind: expressionNone}
		case expressionNone:
			return &expression{kind: expressionAll}
		case expressionNot:
			return child.children[0]
		}
	case expressionAnd, expressionOr:
		identity, absorbing := expressionAll, expressionNone
		if e.kind == expressionOr {
			identity, absorbing = absorbing, identity
		}
		var children []*expression
		for _, child := range e.children {
			if child.kind == absorbing {
				return &expression{kind: absorbing}
			}
			if child.kind != identity {
				children = append(children, child)
			}
		}
		if len(children) == 0 {
			return &expression{kind: identity}
		}
		return compoundExpression(e.kind, children)
	}
	return e
}

// Only positive free text can be satisfied by similarity. A mixed OR group
// must stay intact: removing a term could detach a filter from its branch.
func (e *expression) splitSemantic(terms []string) ([]string, *expression) {
	switch e.kind {
	case expressionTerm:
		if e.requiresLiteralText() || strings.Contains(e.value, "*") || strings.TrimSpace(e.value) == "" {
			return terms, e
		}
		return append(terms, e.value), nil
	case expressionAnd, expressionOr:
		before := terms
		var filters []*expression
		for _, child := range e.children {
			var filter *expression
			terms, filter = child.splitSemantic(terms)
			if filter == nil {
				continue
			}
			if e.kind == expressionOr {
				return before, e
			}
			filters = append(filters, filter)
		}
		if len(filters) == 0 {
			return terms, nil
		}
		return terms, compoundExpression(expressionAnd, filters)
	default:
		return terms, e
	}
}

// embeddingText formats a simplified query for RemoveStandaloneWildcards.
func (e *expression) embeddingText() string {
	switch e.kind {
	case expressionTerm, expressionPhrase:
		return e.value
	case expressionField:
		return e.value + ":" + e.children[0].embeddingText()
	case expressionNot:
		return "-" + e.children[0].embeddingText()
	case expressionAnd, expressionOr:
		parts := make([]string, len(e.children))
		for i, child := range e.children {
			parts[i] = child.embeddingText()
		}
		separator := " "
		if e.kind == expressionOr {
			separator = " | "
		}
		return strings.Join(parts, separator)
	default:
		return ""
	}
}
