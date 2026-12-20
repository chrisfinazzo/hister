package querybuilder

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/blevesearch/bleve/v2/search/query"
)

func TestSearchPlanSemanticText(t *testing.T) {
	for _, tt := range []struct {
		input, want string
	}{
		{"solar (wind OR tide) power sort:date", "solar wind tide power"},
		{"energy * (domain:a.test OR site:b.test) NOT (coal OR gas)", "energy"},
		{`energy title:guide text:"solar cells" -label:archived metadata.author:alice`, "energy"},
		{`energy "solar cells" sun* \* project\? url_re:/docs/`, "energy"},
		{"energy (wind OR domain:a.test) cost", "energy cost"},
		{"(wind domain:a.test) OR (solar domain:b.test)", ""},
		{"domain:a.test -coal", ""},
		{"energy id:123", ""},
		{`"solar cells"`, ""},
		{`\*`, ""},
		{"wind*", ""},
		{"sort:date", ""},
	} {
		t.Run(tt.input, func(t *testing.T) {
			plan, err := BuildSearch(ParseSearch(tt.input).QueryText(), true)
			if err != nil {
				t.Fatal(err)
			}
			if plan.SemanticText != tt.want {
				t.Errorf("embedding input = %q, want %q", plan.SemanticText, tt.want)
			}
		})
	}
}

func TestSuggestFieldCorrection(t *testing.T) {
	aliases := map[string]string{"work": "domain:work.test", "labl:mine": "label:saved"}
	for _, tt := range []struct{ input, want string }{
		{"domian:example.org", "domain:example.org"},
		{"doman:example.org", "domain:example.org"},
		{"dommain:example.org", "domain:example.org"},
		{"domxin:example.org", "domain:example.org"},
		{"work 世界\t(-langauge:en|language:fr)  sort:date", "work 世界\t(-language:en|language:fr)  sort:date"},
		{"NOT titel:\"hello world\" other", "NOT title:\"hello world\" other"},
		{"lable:project\\**", "label:project\\**"},
		{"doman:(example.com OR example.org)", "domain:(example.com OR example.org)"},
		{"visis: 2..4", "visits: 2..4"},
		{"labl:mine titel:guide", "labl:mine title:guide"},
		{"doman:example.org titel:guide", "domain:example.org titel:guide"},
		{"tite:guide", ""}, // Both title and site are one edit away.
		{"unknown:value", ""},
		{"labl:mine", ""},
		{"\"doman:literal\" doman\\:literal \\doman:literal", ""},
		{"title:doman:example.org title:(guide OR doman:example.org)", ""},
		{"url:https://example.com/doman:x url_re:foo|titel:guide", ""},
		{"metadata.titel:guide add_count:2 sort:date", ""},
		{"https://example.com doman://example.org C:\\docs", ""},
		{"urn:example:animal", ""},
		{"ulr:https://example.org/a", "url:https://example.org/a"},
		{"url_er:[", ""},
		{"typ:pdf", ""},
		{"-visis:9..2", ""},
		{"doman:", ""},
		{"titel:\"unfinished", ""},
	} {
		t.Run(tt.input, func(t *testing.T) {
			if got := SuggestFieldCorrection(tt.input, aliases); got != tt.want {
				t.Errorf("suggestion = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestExpandAliases(t *testing.T) {
	aliases := map[string]string{
		"work":      "domain:a.test OR domain:b.test",
		"personal":  "domain:c.test",
		"docs":      "work title:guide",
		"go":        "(go|golang)",
		"spaced":    "  domain:c.test ",
		"OR":        "wrong",
		"sort:date": "wrong",
		"*":         "wrong",
	}
	idx := newRankingTestIndex(t, map[string]map[string]string{
		"a": {"domain": "a.test", "title": "Notes on go"},
		"b": {"domain": "b.test", "title": "Golang guide"},
		"c": {"domain": "c.test", "title": "Personal guide"},
	})
	for _, tt := range []struct {
		input string
		want  []string
	}{
		{"work title:guide", []string{"b"}},
		{"-work", []string{"c"}},
		{"-spaced", []string{"a", "b"}},
		{"(docs|personal)", []string{"b", "c"}},
		{"NOT docs", []string{"a", "c"}},
		{"go", []string{"a", "b"}},
		{"(work OR work) -docs", []string{"a"}},
	} {
		expanded, err := ExpandAliases(tt.input, aliases)
		if err != nil {
			t.Fatalf("ExpandAliases(%q): %v", tt.input, err)
		}
		assertGroupMatches(t, idx, expanded, tt.want)
	}
	for _, literal := range []string{
		`"my  work notes"`, `\work`, `title: work`, `title:-(work OR (personal|docs))`,
		`metadata.author:work`, `id:work`, `url_re:work|personal`, `WORK`, `sort:date`, `*`,
	} {
		input := "世界  personal\t" + literal
		if got, err := ExpandAliases(input, aliases); err != nil || got != "世界  domain:c.test\t"+literal {
			t.Errorf("ExpandAliases(%q) = %q, %v", input, got, err)
		}
	}
}

func TestAliasBoundaries(t *testing.T) {
	idx := newRankingTestIndex(t, map[string]map[string]string{
		"a": {"title": "Article", "url": "https://a.test/docs/"},
		"b": {"title": "Guide", "url": "https://b.test/"},
		"c": {"title": "News", "url": "https://c.test/"},
	})
	aliases := map[string]string{
		"docs":   "url_re:/docs/|/manual/",
		"latest": "title:article OR title:guide sort:date",
	}
	for _, tt := range []struct {
		input, sort string
		want        []string
	}{
		{"docs|title:guide", "", []string{"a", "b"}},
		{"latest", "date", []string{"a", "b"}},
		{"latest sort:visits -title:article", "visits", []string{"b"}},
		{"(latest|title:news)", "", []string{"a", "b", "c"}},
	} {
		t.Run(tt.input, func(t *testing.T) {
			expanded, err := ExpandAliases(tt.input, aliases)
			if err != nil {
				t.Fatal(err)
			}
			search := ParseSearch(expanded)
			if search.Sort != tt.sort {
				t.Errorf("sort for %q = %q, want %q", expanded, search.Sort, tt.sort)
			}
			assertGroupMatches(t, idx, search.QueryText(), tt.want)
		})
	}
}

func TestInvalidAliases(t *testing.T) {
	aliases := map[string]string{
		"self":   "self",
		"first":  "second",
		"second": "first",
		"empty":  "  ",
		"broken": "title:",
		"large":  "part part",
		"part":   strings.Repeat("x", 33000),
	}
	for i := range 17 {
		aliases[fmt.Sprintf("step%d", i)] = fmt.Sprintf("step%d", i+1)
	}
	for _, input := range []string{"self", "first", "empty", "broken", "large", "step0"} {
		_, err := ExpandAliases("世界 "+input+" needle", aliases)
		var problem *QueryError
		if !errors.As(err, &problem) || problem.Position != 4 || !strings.Contains(problem.Message, "alias") {
			t.Errorf("expected an alias error at character 4 for %q, got %v", input, err)
		}
	}
}

func TestParseSearch(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		text    string
		sort    string
		hasSort bool
	}{
		{
			name:    "directive among terms",
			input:   "golang sort:date documentation",
			text:    "golang documentation",
			sort:    "date",
			hasSort: true,
		},
		{
			name:    "directive only",
			input:   "sort:visits",
			text:    "*",
			sort:    "visits",
			hasSort: true,
		},
		{
			name:    "reverse directive",
			input:   "golang sort:-date",
			text:    "golang",
			sort:    "-date",
			hasSort: true,
		},
		{
			name:    "last directive wins",
			input:   "sort:date golang sort:domain",
			text:    "golang",
			sort:    "domain",
			hasSort: true,
		},
		{
			name:    "relevance clears legacy sorting",
			input:   "golang sort:relevance",
			text:    "golang",
			hasSort: true,
		},
		{
			name:  "invalid directive remains text",
			input: "golang sort:unknown",
			text:  "golang sort:unknown",
		},
		{
			name:  "quoted directive remains text",
			input: `golang "sort:date reference"`,
			text:  `golang "sort:date reference"`,
		},
		{
			name:    "quoted text is preserved when directive is removed",
			input:   `"golang documentation" sort:date`,
			text:    `"golang documentation"`,
			sort:    "date",
			hasSort: true,
		},
		{
			name:  "field value remains text",
			input: `text:"sort:date"`,
			text:  `text:"sort:date"`,
		},
		{
			name:  "negated directive remains text",
			input: "golang -sort:date",
			text:  "golang -sort:date",
		},
		{
			name:    "unicode text preserves source ranges",
			input:   "سلام sort:date világ",
			text:    "سلام világ",
			sort:    "date",
			hasSort: true,
		},
		{
			name:    "Boolean group is preserved",
			input:   `title:("privacy policy" OR (security -archived)) sort:date`,
			text:    `title:("privacy policy" OR (security -archived))`,
			sort:    "date",
			hasSort: true,
		},
		{
			name:    "top level OR is preserved",
			input:   `sort:date title:privacy OR title:security`,
			text:    `title:privacy OR title:security`,
			sort:    "date",
			hasSort: true,
		},
		{
			name:  "sort inside a group remains text",
			input: `(sort:date OR privacy)`,
			text:  `(sort:date OR privacy)`,
		},
		{
			name:    "sort inside a field remains text",
			input:   `title:sort:date sort:domain`,
			text:    `title:sort:date`,
			sort:    "domain",
			hasSort: true,
		},
		{
			name:  "NOT applies to text instead of a directive",
			input: `NOT sort:date`,
			text:  `NOT sort:date`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := ParseSearch(test.input)
			if got.Text != test.text || got.Sort != test.sort || got.HasSort != test.hasSort {
				t.Fatalf("ParseSearch(%q) = %#v, want text %q, sort %q, hasSort %v", test.input, got, test.text, test.sort, test.hasSort)
			}
		})
	}
}

func TestParseReverseSortDirectives(t *testing.T) {
	for _, sortMode := range []string{"-relevance", "-date", "-domain", "-visits"} {
		expression := ParseSearch("sort:" + sortMode)
		if expression.Text != "*" || expression.Sort != sortMode || !expression.HasSort {
			t.Errorf("ParseSearch for %q = %#v", sortMode, expression)
		}
	}
}

func TestBuildDoesNotTreatSortAsASearchDirective(t *testing.T) {
	if _, ok := Build("sort:date").(*query.MatchAllQuery); ok {
		t.Fatal("Build treated sort:date as a match all query")
	}
}
