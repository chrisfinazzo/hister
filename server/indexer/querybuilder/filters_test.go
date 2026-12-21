package querybuilder

import (
	"testing"
	"time"

	"github.com/blevesearch/bleve/v2"
)

func TestCalendarFilters(t *testing.T) {
	idx, err := bleve.NewMemOnly(bleve.NewIndexMapping())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = idx.Close() })
	for id, timestamp := range map[string]string{
		"a": "2023-12-31T23:59:59Z",
		"b": "2024-02-01T00:00:00Z",
		"c": "2024-02-29T00:00:00Z",
		"d": "2024-02-29T23:59:59Z",
		"e": "2024-03-01T00:00:00Z",
		"f": "2025-01-01T00:00:00Z",
	} {
		date, err := time.Parse(time.RFC3339, timestamp)
		if err != nil {
			t.Fatal(err)
		}
		if err := idx.Index(id, map[string]int64{"added": date.Unix(), "updated": date.AddDate(0, 0, 1).Unix()}); err != nil {
			t.Fatal(err)
		}
	}
	for _, tt := range []struct {
		input string
		want  []string
	}{
		{"added:2024-02", []string{"b", "c", "d"}},
		{"added:2024-02-29", []string{"c", "d"}},
		{"added:2024", []string{"b", "c", "d", "e"}},
		{"updated:2024-03-01", []string{"c", "d"}},
		{"added:2024 -updated:2024-03", []string{"b"}},
		{"added:(2024-02 OR 2025)", []string{"b", "c", "d", "f"}},
		{"added:2024-02-01..2024-02-29", []string{"b", "c", "d"}},
		{"added:2024-02-29..2024-02-29", []string{"c", "d"}},
		{"updated:2024-02..2024-03", []string{"b", "c", "d", "e"}},
		{"added:2023-12-31..2024-02", []string{"a", "b", "c", "d"}},
		{"added:..2024-02", []string{"a", "b", "c", "d"}},
		{"added:2024-03..", []string{"e", "f"}},
		{"-added:2024..2025", []string{"a"}},
	} {
		t.Run(tt.input, func(t *testing.T) { assertGroupMatches(t, idx, tt.input, tt.want) })
	}
}

func TestConvenienceFiltersCannotBeSatisfiedByQueryText(t *testing.T) {
	for _, input := range []string{"needle site:example.com", "needle has:label"} {
		t.Run(input, func(t *testing.T) {
			mapping := bleve.NewIndexMapping()
			for _, name := range []string{"domain", "label"} {
				field := bleve.NewTextFieldMapping()
				field.Analyzer = "keyword"
				mapping.DefaultMapping.AddFieldMappingsAt(name, field)
			}
			idx, err := bleve.NewMemOnly(mapping)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := idx.Close(); err != nil {
					t.Errorf("Close index: %v", err)
				}
			})
			for id, doc := range map[string]map[string]string{
				"selected": {"title": "needle", "domain": "example.com", "label": "research"},
				"literal":  {"title": input, "domain": "other.test", "label": ""},
			} {
				if err := idx.Index(id, doc); err != nil {
					t.Fatal(err)
				}
			}
			q, err := BuildValidated(input)
			if err != nil {
				t.Fatal(err)
			}
			result, err := idx.Search(bleve.NewSearchRequest(q))
			if err != nil {
				t.Fatal(err)
			}
			if len(result.Hits) != 1 || result.Hits[0].ID != "selected" {
				t.Fatalf("Search(%q) = %v, want only selected document", input, result.Hits)
			}
		})
	}
}

func TestDocumentIDFilter(t *testing.T) {
	const shared = "https://example.org/Go_(language)"
	const personal = "7:" + shared
	const special = `7:file:///Notes/"Café"\draft*? (OR) | end`
	idx := newRankingTestIndex(t, map[string]map[string]string{
		shared:   {"title": "shared"},
		personal: {"title": "personal"},
		special:  {"title": "draft"},
		"decoy":  {"title": special, "text": "needle id:" + personal},
	})
	for _, tc := range []struct {
		input string
		want  []string
	}{
		{"id:" + personal, []string{personal}},
		{`id:"7:file:///Notes/\"Café\"\\draft*? (OR) | end"`, []string{special}},
		{"id:" + shared + " OR id:" + personal, []string{personal, shared}},
		{"id:https://example.org/go_(language)", nil},
		{"id:*", nil},
		{`needle id:"` + personal + `"`, nil},
	} {
		t.Run(tc.input, func(t *testing.T) { assertGroupMatches(t, idx, tc.input, tc.want) })
	}
	for _, input := range []string{"id:" + personal, "needle AND (id:" + personal + " OR id:" + shared + ")"} {
		if got := RemoveStandaloneWildcards(input); got != "" {
			t.Errorf("exact ID query %q produced semantic search input %q", input, got)
		}
	}
}
