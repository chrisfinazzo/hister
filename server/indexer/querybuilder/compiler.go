package querybuilder

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/blevesearch/bleve/v2"
	"github.com/blevesearch/bleve/v2/search/query"
)

func buildExpression(root *expression, anchored bool) query.Query {
	compiled := rankedExpression(root, nil)
	if anchored || containsPhraseOrGroup(root) {
		return &languageQuery{Query: compiled, root: root, anchored: anchored}
	}
	return compiled
}

func containsPhraseOrGroup(e *expression) bool {
	if e.kind == expressionPhrase || e.kind == expressionAnd || e.kind == expressionOr {
		return true
	}
	return slices.ContainsFunc(e.children, containsPhraseOrGroup)
}

func rankedExpression(root *expression, checks map[*expression]storedTextCheck) query.Query {
	compiled := compileExpression(root, checks)
	switch compiled.(type) {
	case *query.MatchAllQuery, *query.MatchNoneQuery:
		return compiled
	}
	q, ok := compiled.(*query.BooleanQuery)
	if !ok {
		q = query.NewBooleanQuery([]query.Query{compiled}, nil, nil)
	}
	// Bonuses only apply to positive free text. Boolean operators and field
	// syntax are matching instructions, not relevance text.
	if text, ok := rankingText(root); ok {
		switch root.kind {
		case expressionAnd:
			q.AddShould(createCombinedMatchQuery(text, 2))
		case expressionTerm:
			uq := bleve.NewRegexpQuery(fmt.Sprintf("https?://(www\\.)?%s[^/]*/", regexp.QuoteMeta(strings.ToLower(text))))
			uq.SetField("url")
			uq.SetBoost(100)
			q.AddShould(uq)
		}
	}
	return q
}

func compileExpression(e *expression, checks map[*expression]storedTextCheck) query.Query {
	switch e.kind {
	case expressionAll:
		return query.NewMatchAllQuery()
	case expressionNone:
		return query.NewMatchNoneQuery()
	case expressionTerm, expressionPhrase:
		q := buildValueQuery(e)
		if check, ok := checks[e]; ok {
			if !check.hasIndexedWords {
				q = nil
			}
			return &storedTextQuery{candidate: q, checks: []storedTextCheck{check}, leaf: true}
		}
		return q
	case expressionField:
		return compileExpression(e.children[0], checks)
	case expressionNot:
		return query.NewBooleanQuery(nil, nil, []query.Query{compileExpression(e.children[0], checks)})
	case expressionOr:
		children := make([]query.Query, len(e.children))
		for i, child := range e.children {
			children[i] = compileExpression(child, checks)
		}
		return bleve.NewDisjunctionQuery(children...)
	case expressionAnd:
		return compileConjunction(e, checks)
	default:
		return query.NewMatchNoneQuery()
	}
}

func compileConjunction(e *expression, checks map[*expression]storedTextCheck) query.Query {
	var required, excluded []query.Query
	var verify []storedTextCheck
	for _, child := range e.children {
		negative := child.kind == expressionNot
		if negative {
			child = child.children[0]
		}
		q := compileExpression(child, checks)
		// Check stored text only after the other required clauses have selected
		// candidates. Combine checks so each candidate document is loaded once.
		if stored, ok := q.(*storedTextQuery); ok {
			if !negative {
				verify = append(verify, stored.checks...)
				q = stored.candidate
			} else if stored.leaf {
				check := stored.checks[0]
				check.negative = true
				verify = append(verify, check)
				q = nil
			}
		}
		if q != nil {
			if negative {
				excluded = append(excluded, q)
			} else {
				required = append(required, q)
			}
		}
	}
	var candidate query.Query
	if len(required)+len(excluded) > 0 {
		candidate = query.NewBooleanQuery(required, nil, excluded)
	}
	if len(verify) > 0 {
		return &storedTextQuery{candidate: candidate, checks: verify}
	}
	return candidate
}

func rankingText(e *expression) (string, bool) {
	switch e.kind {
	case expressionTerm, expressionPhrase:
		return e.value, true
	case expressionAnd:
		parts := make([]string, len(e.children))
		for i, child := range e.children {
			var ok bool
			parts[i], ok = rankingText(child)
			if !ok {
				return "", false
			}
		}
		return strings.Join(parts, " "), true
	default:
		return "", false
	}
}
