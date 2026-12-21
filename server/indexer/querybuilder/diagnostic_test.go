package querybuilder

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/blevesearch/bleve/v2/search/query"
)

func TestInvalidQueryDiagnostics(t *testing.T) {
	for _, tt := range []struct {
		input    string
		message  string
		position int
	}{
		{`"unfinished`, "unclosed quote", 1},
		{`世界 title:"unfinished`, "unclosed quote", 10},
		{`"escaped\"`, "unclosed quote", 1},
		{"(foo OR bar", "unclosed group", 1},
		{"foo)", "unexpected closing parenthesis", 4},
		{"()", "empty group", 1},
		{"foo OR", "expected a term after OR", 5},
		{"foo AND   ", "expected a term after AND", 5},
		{"NOT", "expected a term after NOT", 1},
		{"(foo|)", "expected a term after |", 5},
		{"AND foo", "expected a term", 1},
		{"foo AND OR bar", "expected a term after AND", 5},
		{"title:", "expected a value after title:", 1},
		{"(title:)", "expected a value after title:", 2},
		{"title:()", "empty group", 7},
		{`title:""`, "empty quoted value", 7},
		{"url_re:[", "invalid URL regexp", 8},
		{"type:pdf", "type:web", 6},
		{`世界 type:(file OR "pdf")`, "type:web", 18},
		{"* OR type:pdf", "type:web", 11},
		{"visits:many", "visits:2..4", 8},
		{"add_count:..", "add_count:2..4", 11},
		{"visits:1.5", "visits:2..4", 8},
		{"visits:-1", "-visits:1", 8},
		{"visits:1..-2", "visits:2..4", 8},
		{"visits:1..2..3", "visits:2..4", 8},
		{"visits:NaN", "visits:2..4", 8},
		{"visits:..Inf", "visits:2..4", 8},
		{"visits:(2 OR 8..3)", "lower bound", 14},
		{"visits:9007199254740993", "visits:2..4", 8},
		{"-user_id:abc", "user_id:3", 10},
		{"user_id:-1", "-user_id:1", 9},
		{`user_id:"-1"`, "user_id:3", 9},
		{"user_id:9007199254740993", "user_id:3", 9},
		{"added:90d", "added:<7d", 7},
		{"-updated:>1y", "updated:<7d", 10},
		{"added:>=2026-02-29", "added:>=2026-01-01", 7},
		{`updated:(<1d OR ">2026-04-31")`, "updated:>=2026-01-01", 17},
		{"updated:>999999999999999999999d", "updated:<7d", 9},
		{"added:2026-13", "added:2026-04", 7},
		{"added:2026-2", "added:2026-04", 7},
		{"updated:2026-02-29", "updated:2026-04", 9},
		{"updated:..", "updated:2026-04..2026-06", 9},
		{"added:2026-05..2026-04", "added:2026-04..2026-06", 7},
		{"-added:2026-05-01..2026-04-31", "added:2026-04..2026-06", 8},
		{"added:2026..2027..2028", "added:2026-04..2026-06", 7},
		{"* OR updated:..oops", "updated:2026-04..2026-06", 14},
		{"updated:2026-01..>7d", "updated:2026-04..2026-06", 9},
		{"has:processed", "has:label", 5},
		{"has:(title OR metadata.)", "has:metadata.author", 15},
		{"language:zz", "language:en", 10},
		{"language:(en OR fr_FR)", "language:en", 17},
		{"site:*.com", "site:example.com", 6},
		{"site:https://example.com", "site:example.com", 6},
		{"site:example.com:443", "site:example.com", 6},
		{"site:example.com/page", "site:example.com", 6},
		{`site:"example .com"`, "site:example.com", 6},
	} {
		t.Run(tt.input, func(t *testing.T) {
			q, err := BuildValidated(tt.input)
			if err == nil {
				t.Fatalf("BuildValidated(%q) = %T without an error", tt.input, q)
			}
			if q != nil || !strings.Contains(err.Error(), tt.message) || !strings.Contains(err.Error(), fmt.Sprintf("at character %d:", tt.position)) {
				t.Errorf("BuildValidated = %T, %v; want %q at character %d", q, err, tt.message, tt.position)
			}
			var diagnostic *QueryError
			if !errors.Is(err, ErrInvalidQuery) || !errors.As(err, &diagnostic) || diagnostic.Position != tt.position {
				t.Errorf("invalid query lacks a typed diagnostic: %v", err)
			}
			if _, ok := Build(tt.input).(*query.MatchNoneQuery); !ok {
				t.Error("Build must match nothing when it cannot report an invalid query")
			}
		})
	}
}

func TestQueryDiagnosticsPreserveLiteralSyntax(t *testing.T) {
	for _, input := range []string{
		`"AND"`, `\OR`, `\(foo\)`, `hello\|world`, `"say \"hello\""`,
		`https://example.com`, `unknown:value`, `title:OR`, `-`, `path\`,
		`url:https://example.com/wiki/Go_(language)`, `url_re:(foo|bar)`,
		`title:(foo OR bar) NOT archived`, "", "  ",
		`type:(web OR remote_file OR title:pdf)`, `type:"file"`, `type\:pdf`, `"type:pdf"`,
		`visits:(0 OR ..2 OR 3..3 OR 4..)`, `add_count:2..4`, `-user_id:0`,
		`-visits:1`, `visits:-(1 OR 3)`, `type:-web`,
		`title:(visits:3 OR type:remote)`, `title:type:pdf`,
		`added:>=2024-02-29 updated:(<1d OR >2w)`, `age:>1y`,
		`site:(localhost OR 192.0.2.1 OR ::1 OR bücher.example.)`,
		`has:(add_count OR metadata.author.name)`, `language:(unknown OR en-* OR no)`,
	} {
		if _, err := BuildValidated(input); err != nil {
			t.Errorf("BuildValidated(%q): %v", input, err)
		}
	}
}
