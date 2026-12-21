package querybuilder

import (
	"errors"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/asciimoo/nogon/files"
	"github.com/asciimoo/nogon/server/indexer/searchschema"
	"github.com/asciimoo/nogon/server/languages"

	"github.com/blevesearch/bleve/v2"
	"github.com/blevesearch/bleve/v2/search/query"
)

var (
	relativeTimeFilterPattern = regexp.MustCompile(`^(<=|>=|<|>)([0-9]+)([smhdw])$`)
	absoluteDateFilterPattern = regexp.MustCompile(`^(<=|>=|<|>)([0-9]{4}-[0-9]{2}-[0-9]{2})$`)
	ErrInvalidRegexp          = errors.New("invalid URL regexp")
)

const MaxURLRegexpLength = 4096

// BuildValidated rejects malformed syntax and invalid filter values before
// compiling the query. It never falls back to a different query language.
func BuildValidated(s string) (query.Query, error) {
	plan, err := BuildSearch(s, false)
	return plan.Keyword, err
}

// SearchPlan keeps keyword matching and semantic candidate selection tied to
// the same validated expression and reference time for relative date filters.
type SearchPlan struct {
	Keyword        query.Query
	SemanticText   string
	SemanticFilter query.Query
}

func BuildSearch(s string, semantic bool) (SearchPlan, error) {
	tokens, err := Tokenize(s)
	if err != nil {
		return SearchPlan{}, err
	}
	if err := validateURLRegexps(tokens); err != nil {
		return SearchPlan{}, err
	}
	root, err := parseExpression(tokens)
	if err != nil {
		return SearchPlan{}, err
	}
	root = simplifyExpression(root)
	plan := SearchPlan{Keyword: buildExpression(root, false)}
	if semantic && !hasDocumentID(tokens) {
		terms, filter := root.splitSemantic(nil)
		plan.SemanticText = strings.Join(terms, " ")
		if plan.SemanticText != "" && filter != nil {
			plan.SemanticFilter = buildExpression(filter, true)
		}
	}
	return plan, nil
}

func validateURLRegexps(tokens []Token) error {
	for i, token := range tokens {
		if token.Type != TokenField || token.Value != "url_re" {
			continue
		}
		pattern := ""
		location := token
		if i+1 < len(tokens) && (tokens[i+1].Type == TokenWord || tokens[i+1].Type == TokenQuoted) {
			pattern = tokens[i+1].Value
			location = tokens[i+1]
		}
		if pattern == "" {
			return diagnostic(location, "%w: expression is empty", ErrInvalidRegexp)
		}
		if len(pattern) > MaxURLRegexpLength {
			return diagnostic(location, "%w: expression exceeds %d bytes", ErrInvalidRegexp, MaxURLRegexpLength)
		}
		if _, err := regexp.Compile(pattern); err != nil {
			return diagnostic(location, "%w: %v", ErrInvalidRegexp, err)
		}
	}
	return nil
}

// Build matches nothing on invalid input. Use BuildValidated to report errors.
func Build(s string) query.Query {
	q, err := BuildValidated(s)
	if err != nil {
		return query.NewMatchNoneQuery()
	}
	return q
}

// Exact document lookups always bypass semantic search.
func hasDocumentID(tokens []Token) bool {
	for _, token := range tokens {
		if token.Type == TokenField && token.Value == "id" {
			return true
		}
	}
	return false
}

// RemoveStandaloneWildcards preserves the legacy text representation of a
// query. Use BuildSearch for embedding input and mandatory filters.
func RemoveStandaloneWildcards(s string) string {
	tokens, err := Tokenize(s)
	if err != nil {
		return s
	}
	if hasDocumentID(tokens) {
		return ""
	}
	root, err := parseExpression(tokens)
	if err != nil {
		return s
	}
	return simplifyExpression(root).embeddingText()
}

func createCombinedMatchQuery(s string, boost float64) query.Query {
	q := bleve.NewDisjunctionQuery(
		createMatchPhraseQuery(s, boost*10),
		createMatchQuery(s, boost),
	)
	q.SetBoost(boost)
	return q
}

// Matches all terms from the query (AND semantics per field)
func createMatchQuery(s string, boost float64) query.Query {
	queries := make([]query.Query, 0)
	for _, field := range searchschema.Fields() {
		if !field.DefaultSearch {
			continue
		}
		match := bleve.NewMatchQuery(s)
		match.SetField(field.IndexField)
		match.SetBoost(field.Weight)
		match.Operator = query.MatchQueryOperatorAnd
		queries = append(queries, match)
	}
	q := bleve.NewDisjunctionQuery(queries...)
	q.SetBoost(boost)
	return q
}

// buildFieldQuery creates the appropriate Bleve query for a named field and value.
// It uses a case insensitive RegexpQuery for URL wildcards, WildcardQuery for
// other wildcard fields, TermQuery for URL and domain fields, and MatchQuery
// for all other fields.
func buildFieldQuery(field, v string) query.Query {
	definition, ok := searchschema.Field(field)
	if !ok {
		return bleve.NewQueryStringQuery(v)
	}
	if definition.Name == "language" {
		return buildLanguageQuery(definition, v)
	}
	if strings.Contains(v, "*") {
		if definition.NormalizeFilePath {
			q := bleve.NewRegexpQuery(caseInsensitiveWildcardRegexp(v))
			q.SetField(definition.IndexField)
			q.SetBoost(definition.Weight)
			return q
		}
		q := bleve.NewWildcardQuery(strings.ToLower(v))
		q.SetField(definition.IndexField)
		q.SetBoost(definition.Weight)
		return q
	}
	if definition.Kind == searchschema.FieldKindKeyword {
		if definition.NormalizeFilePath {
			v = normalizeFileURL(v)
		}
		q := bleve.NewTermQuery(v)
		q.SetField(definition.IndexField)
		q.SetBoost(definition.Weight)
		return q
	}
	q := bleve.NewMatchQuery(v)
	q.SetField(definition.IndexField)
	q.SetBoost(definition.Weight)
	return q
}

func caseInsensitiveWildcardRegexp(value string) string {
	pattern, _ := wildcardRegexp(value, nil, ".")
	return "(?i)" + pattern
}

// Bleve's wildcard syntax cannot distinguish a literal star from a wildcard.
// Quote the literal runs and translate only unescaped operators.
func wildcardRegexp(value string, literal []int, anyChar string) (string, bool) {
	var pattern strings.Builder
	start := 0
	hasStar := false
	for i, r := range value {
		if len(literal) > 0 && i == literal[0] {
			literal = literal[1:]
			continue
		}
		if r != '*' && r != '?' {
			continue
		}
		pattern.WriteString(regexp.QuoteMeta(value[start:i]))
		pattern.WriteString(anyChar)
		if r == '*' {
			pattern.WriteByte('*')
			hasStar = true
		}
		start = i + 1
	}
	pattern.WriteString(regexp.QuoteMeta(value[start:]))
	return pattern.String(), hasStar
}

func buildEscapedFieldQuery(field searchschema.FieldDefinition, e *expression) query.Query {
	pattern, wildcard := wildcardRegexp(e.value, e.literalWildcards, ".")
	if !wildcard {
		// In an exact URL the question mark separates the query string.
		value := e.value
		if field.NormalizeFilePath {
			value = normalizeFileURL(value)
		}
		q := bleve.NewTermQuery(value)
		q.SetField(field.IndexField)
		q.SetBoost(field.Weight)
		return q
	}
	if field.NormalizeFilePath || field.Name == "language" {
		pattern = "(?i)" + pattern
	}
	q := bleve.NewRegexpQuery(pattern)
	q.SetField(field.IndexField)
	q.SetBoost(field.Weight)
	return q
}

// Language filters use normalized tags, include more specific tags, and keep
// historical aliases searchable without requiring an index rebuild.
func buildLanguageQuery(field searchschema.FieldDefinition, value string) query.Query {
	var tags []string
	wildcard := strings.ContainsAny(value, "*?")
	if wildcard {
		// Normalize the base alias when it is specified, preserving the pattern.
		base, suffix, hasSuffix := strings.Cut(strings.ToLower(value), "-")
		if resolved, err := languages.Resolve(base); err == nil {
			tags = languages.StoredTags(resolved.Tag)
			if hasSuffix {
				for i := range tags {
					tags[i] += "-" + suffix
				}
			}
		} else {
			tags = []string{value}
		}
	} else {
		tags = languages.StoredTags(value)
	}
	queries := make([]query.Query, 0, len(tags))
	for _, tag := range tags {
		pattern := "(?i)" + regexp.QuoteMeta(tag) + "(-.*)?"
		if wildcard {
			pattern = caseInsensitiveWildcardRegexp(tag)
		}
		q := bleve.NewRegexpQuery(pattern)
		q.SetField(field.IndexField)
		q.SetBoost(field.Weight)
		queries = append(queries, q)
	}
	return bleve.NewDisjunctionQuery(queries...)
}

// buildQuotedFieldQuery preserves phrase semantics for analyzed text fields.
// URL and other fields retain their existing query behavior.
func buildQuotedFieldQuery(field, v string) query.Query {
	definition, ok := searchschema.Field(field)
	if ok && definition.Kind == searchschema.FieldKindRegexp {
		return buildURLRegexpQuery(definition, v)
	}
	if ok && definition.Phrase {
		q := bleve.NewMatchPhraseQuery(v)
		q.SetField(definition.IndexField)
		q.SetBoost(definition.Weight)
		return q
	}
	return buildFieldQuery(field, v)
}

func parseRelativeTimeFilter(v string) (string, int64, bool) {
	parts := relativeTimeFilterPattern.FindStringSubmatch(strings.ToLower(v))
	if parts == nil {
		return "", 0, false
	}
	amount, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil {
		return "", 0, false
	}
	var unitSeconds int64
	switch parts[3] {
	case "s":
		unitSeconds = 1
	case "m":
		unitSeconds = 60
	case "h":
		unitSeconds = 60 * 60
	case "d":
		unitSeconds = 24 * 60 * 60
	case "w":
		unitSeconds = 7 * 24 * 60 * 60
	default:
		return "", 0, false
	}
	if amount > (1<<63-1)/unitSeconds {
		return "", 0, false
	}
	return parts[1], amount * unitSeconds, true
}

func parseAbsoluteDateFilter(v string) (string, int64, bool) {
	parts := absoluteDateFilterPattern.FindStringSubmatch(v)
	if parts == nil {
		return "", 0, false
	}
	date, err := time.Parse("2006-01-02", parts[2])
	if err != nil {
		return "", 0, false
	}
	return parts[1], date.Unix(), true
}

// calendarPeriod returns the start of a UTC calendar period and the first
// instant after it. Use calendar arithmetic for leap days and month lengths.
func calendarPeriod(value string, now time.Time) (time.Time, time.Time, bool) {
	if value == "today" || value == "yesterday" {
		start := now.UTC().Truncate(24 * time.Hour)
		if value == "yesterday" {
			start = start.AddDate(0, 0, -1)
		}
		return start, start.AddDate(0, 0, 1), true
	}
	var layout string
	var years, months, days int
	switch len(value) {
	case len("2006"):
		layout, years = "2006", 1
	case len("2006-01"):
		layout, months = "2006-01", 1
	case len(time.DateOnly):
		layout, days = time.DateOnly, 1
	default:
		return time.Time{}, time.Time{}, false
	}
	start, err := time.Parse(layout, value)
	if err != nil {
		return time.Time{}, time.Time{}, false
	}
	return start, start.AddDate(years, months, days), true
}

func calendarFilter(field, value string, now time.Time) (*numericFilter, bool) {
	first, last, ranged := strings.Cut(value, "..")
	var min, max *int64
	if first != "" {
		start, end, ok := calendarPeriod(first, now)
		if !ok {
			return nil, false
		}
		min = new(start.Unix())
		if !ranged {
			max = new(end.Unix())
		}
	}
	if last != "" {
		_, end, ok := calendarPeriod(last, now)
		if !ok {
			return nil, false
		}
		max = new(end.Unix())
	}
	if min != nil && max != nil && *min >= *max {
		return nil, false
	}
	return timestampFilter(field, min, max, true, false)
}

// BuildTimestampRange creates a numeric timestamp range for an indexed time
// field. It is shared by query syntax and legacy structured API parameters.
func BuildTimestampRange(field string, min, max *int64, minInclusive, maxInclusive bool) (query.Query, bool) {
	filter, ok := timestampFilter(field, min, max, minInclusive, maxInclusive)
	if !ok {
		return nil, false
	}
	return filter.query(), true
}

func timestampFilter(field string, min, max *int64, minInclusive, maxInclusive bool) (*numericFilter, bool) {
	definition, ok := searchschema.Field(field)
	if !ok || definition.Kind != searchschema.FieldKindTime || (min == nil && max == nil) {
		return nil, false
	}
	filter := &numericFilter{field: definition.IndexField, inclusiveMin: minInclusive, inclusiveMax: maxInclusive}
	if min != nil {
		filter.min = new(float64(*min))
	}
	if max != nil {
		filter.max = new(float64(*max))
	}
	return filter, true
}

func (f *numericFilter) query() query.Query {
	q := bleve.NewNumericRangeInclusiveQuery(f.min, f.max, &f.inclusiveMin, &f.inclusiveMax)
	q.SetField(f.field)
	return q
}

func parseTimeFilter(fieldName, v string, now time.Time) (*numericFilter, bool) {
	if !strings.HasPrefix(v, "<") && !strings.HasPrefix(v, ">") {
		return calendarFilter(fieldName, v, now)
	}
	comparison, durationSeconds, relative := parseRelativeTimeFilter(v)
	var cutoff int64
	if relative {
		cutoff = now.Unix() - durationSeconds
		switch comparison {
		case ">":
			comparison = "<"
		case ">=":
			comparison = "<="
		case "<":
			comparison = ">"
		case "<=":
			comparison = ">="
		}
	} else {
		var timestamp int64
		var ok bool
		comparison, timestamp, ok = parseAbsoluteDateFilter(v)
		if !ok {
			return nil, false
		}
		cutoff = timestamp
	}
	var min, max *int64
	minInclusive := true
	maxInclusive := true
	switch comparison {
	case ">":
		min = &cutoff
		minInclusive = false
	case ">=":
		min = &cutoff
	case "<":
		max = &cutoff
		maxInclusive = false
	case "<=":
		max = &cutoff
	default:
		return nil, false
	}
	return timestampFilter(fieldName, min, max, minInclusive, maxInclusive)
}

// Matches exact phrases without stopwords
func createMatchPhraseQuery(s string, boost float64) query.Query {
	queries := make([]query.Query, 0)
	for _, field := range searchschema.Fields() {
		if !field.DefaultSearch {
			continue
		}
		match := bleve.NewMatchPhraseQuery(s)
		match.SetField(field.IndexField)
		match.SetBoost(field.Weight)
		queries = append(queries, match)
	}
	q := bleve.NewDisjunctionQuery(queries...)
	q.SetBoost(boost)
	return q
}

func buildValueQuery(e *expression) query.Query {
	if e.numeric != nil {
		return e.numeric.query()
	}
	fieldName, value, phrase := e.field, e.value, e.kind == expressionPhrase
	if strings.HasPrefix(fieldName, "metadata.") {
		q := bleve.NewTermQuery(value)
		q.SetField(fieldName)
		return q
	}
	if fieldName != "" {
		field, _ := searchschema.Field(fieldName)
		switch field.Kind {
		case searchschema.FieldKindDocumentID:
			return bleve.NewDocIDQuery([]string{value})
		case searchschema.FieldKindSite:
			return buildSiteQuery(field, value)
		case searchschema.FieldKindExists:
			return &presenceQuery{Field: value}
		case searchschema.FieldKindRegexp:
			return buildURLRegexpQuery(field, value)
		case searchschema.FieldKindText, searchschema.FieldKindKeyword:
			if field.Phrase && e.requiresLiteralText() {
				return buildLiteralTextQuery(field.IndexField, e)
			}
			if len(e.literalWildcards) > 0 {
				return buildEscapedFieldQuery(field, e)
			}
			if phrase {
				return buildQuotedFieldQuery(field.Name, value)
			}
			return buildFieldQuery(field.Name, value)
		}
		return query.NewMatchNoneQuery()
	}
	if e.requiresLiteralText() {
		return buildLiteralTextQuery("", e)
	}
	if phrase {
		return createMatchPhraseQuery(value, 1)
	}
	wildcard := value
	if !strings.HasPrefix(wildcard, "*") {
		wildcard = "*" + wildcard
	}
	if !strings.HasSuffix(wildcard, "*") {
		wildcard += "*"
	}
	var queries []query.Query
	for _, field := range searchschema.Fields() {
		switch {
		case field.DefaultSearch:
			queries = append(queries, buildFieldQuery(field.Name, value))
		case field.DefaultWildcard:
			queries = append(queries, buildFieldQuery(field.Name, wildcard))
		}
	}
	return bleve.NewDisjunctionQuery(queries...)
}

func normalizeFileURL(v string) string {
	if strings.HasPrefix(v, "*") {
		return v
	}
	if strings.Contains(v, "://") {
		return v
	}
	if abs, err := filepath.Abs(v); err == nil {
		v = abs
	}
	return files.PathToFileURL(v)
}
