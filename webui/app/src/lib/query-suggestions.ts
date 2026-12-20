// SPDX-FileContributor: Adam Tauber <asciimoo@gmail.com>
//
// SPDX-License-Identifier: AGPL-3.0-or-later

import type { FacetsResult, TermCount } from '#lib/search.js';
import { literalQueryValue, removeQueryFilters } from './query-filters.js';
import { queryTokenAt, queryTokens, type CompletionToken } from './query-tokens.js';
import { valuesForField } from './search-schema.js';
import type { SearchCapabilities, SearchFieldDefinition } from './search-schema.js';

export type QuerySuggestionKind = 'alias' | 'facet' | 'field' | 'recent' | 'sort' | 'spelling';

export interface QuerySuggestion {
  id: string;
  group: string;
  kind: QuerySuggestionKind;
  label: string;
  detail: string;
  insertText: string;
  replacement: 'query' | Pick<CompletionToken, 'start' | 'end'>;
  appendSpace?: boolean;
  keepOpen?: boolean;
}

interface QuerySuggestionOptions {
  query: string;
  cursor: number;
  aliases: Record<string, string>;
  recentSearches: string[];
  capabilities: SearchCapabilities;
  facets?: FacetsResult | null;
  serverSuggestion?: string;
  limit?: number;
}

export interface FacetSuggestionContext {
  baseQuery: string;
  facetName: string;
  key: string;
}

export function facetSuggestionContext(
  query: string,
  cursor: number,
  capabilities: SearchCapabilities,
): FacetSuggestionContext | null {
  const token = queryTokenAt(query, cursor, capabilities);
  if (!token?.field) return null;
  const field = token.field;
  const facetName = capabilities.fields.find((definition) => definition.name === field)?.facet;
  const facet = capabilities.facets.find((definition) => definition.name === facetName);
  if (!facetName || !facet || facet.kind === 'date_ranges') return null;
  // Only top level conjunctions constrain every match. Omit the whole
  // group being edited, since a partial group can have an incomplete OR.
  const clauses = queryTokens(query, capabilities);
  const index = clauses.findIndex(({ start, end }) => start <= token.start && end >= token.end);
  let baseQuery = '*';
  if (index >= 0 && !clauses.some(({ text }) => text === 'OR' || text === '|')) {
    let first = index;
    while (clauses[first - 1]?.text === 'NOT') first--;
    const range = { start: clauses[first].start, end: clauses[index].end };
    baseQuery = removeQueryFilters(query, [range], capabilities) || '*';
  }
  return {
    baseQuery,
    facetName,
    key: `${field}:${baseQuery}`,
  };
}

function fieldValueSuggestions(
  field: SearchFieldDefinition,
  token: CompletionToken,
  capabilities: SearchCapabilities,
  facets?: FacetsResult | null,
): QuerySuggestion[] {
  const facetValues = field.facet ? (facets?.terms?.[field.facet]?.terms ?? []) : [];
  const configuredValues: TermCount[] = valuesForField(capabilities, field).map((value) => ({
    term: value.value,
    count: 0,
    label: value.label,
  }));
  const values = mergeDefaultValues(facetValues, configuredValues);

  const normalizedFragment = token.fragment.toLowerCase();
  return values
    .filter(
      ({ term, label }) =>
        term.toLowerCase().includes(normalizedFragment) ||
        (label ?? '').toLowerCase().includes(normalizedFragment),
    )
    .slice(0, 10)
    .map(({ term, count, label }) => ({
      id: `facet:${field.name}:${term}`,
      group: `${field.label} values`,
      kind: 'facet' as const,
      label: label ?? term,
      detail: count > 0 ? `${count} results` : `${field.name}:${term}`,
      insertText: literalQueryValue(
        term,
        term.includes(':') || ['AND', 'OR', 'NOT'].includes(term),
      ),
      replacement: token,
      appendSpace: true,
    }));
}

function mergeDefaultValues(values: TermCount[], defaults: TermCount[]): TermCount[] {
  const merged = new Map(defaults.map((value) => [value.term, value]));
  for (const value of values) merged.set(value.term, value);
  return [...merged.values()];
}

function contextualValueSuggestions(
  token: CompletionToken,
  capabilities: SearchCapabilities,
  facets?: FacetsResult | null,
): QuerySuggestion[] | null {
  const sortPrefix = capabilities.sort.field + ':';
  if (token.canSort && capabilities.sort.field && token.fragment.startsWith(sortPrefix)) {
    const normalizedFragment = token.fragment.slice(sortPrefix.length).toLowerCase();
    return capabilities.sort.options
      .filter((option) => option.visible)
      .filter(
        ({ value, label }) =>
          value.toLowerCase().includes(normalizedFragment) ||
          label.toLowerCase().includes(normalizedFragment),
      )
      .map(({ value, label }) => ({
        id: `sort:${value}`,
        group: `${capabilities.sort.label} values`,
        kind: 'sort' as const,
        label,
        detail: `${capabilities.sort.field}:${value}`,
        insertText: `${sortPrefix}${value}`,
        replacement: token,
        appendSpace: true,
      }));
  }

  if (!token.field) return token.fragment.includes(':') ? [] : null;
  const definition = capabilities.fields.find((candidate) => candidate.name === token.field);
  if (definition && (definition.facet || definition.valueSet)) {
    return fieldValueSuggestions(definition, token, capabilities, facets);
  }
  return [];
}

export function buildQuerySuggestions(options: QuerySuggestionOptions): QuerySuggestion[] {
  const {
    query,
    cursor,
    aliases,
    recentSearches,
    capabilities,
    facets,
    serverSuggestion = '',
    limit = 12,
  } = options;
  const suggestions: QuerySuggestion[] = [];
  const normalizedQuery = query.trim().toLowerCase();
  const normalizedServerSuggestion = serverSuggestion.trim().toLowerCase();

  if (normalizedServerSuggestion && normalizedServerSuggestion !== normalizedQuery) {
    suggestions.push({
      id: `spelling:${serverSuggestion}`,
      group: 'Suggested query',
      kind: 'spelling',
      label: serverSuggestion,
      detail: 'Server suggestion',
      insertText: serverSuggestion,
      replacement: 'query',
    });
  }

  const token = queryTokenAt(query, cursor, capabilities);
  if (!token) return suggestions.slice(0, limit);
  const contextual = contextualValueSuggestions(token, capabilities, facets);
  if (contextual !== null) return [...suggestions, ...contextual].slice(0, limit);

  const recentMatches = recentSearches
    .filter((recent, index, all) => all.indexOf(recent) === index)
    .filter((recent) => {
      const normalizedRecent = recent.trim().toLowerCase();
      return (
        normalizedRecent !== normalizedQuery && normalizedRecent !== normalizedServerSuggestion
      );
    })
    .filter((recent) => !normalizedQuery || recent.toLowerCase().includes(normalizedQuery))
    .slice(0, normalizedQuery ? 3 : 5)
    .map((recent): QuerySuggestion => ({
      id: `recent:${recent}`,
      group: 'Recent searches',
      kind: 'recent',
      label: recent,
      detail: 'Run this query again',
      insertText: recent,
      replacement: 'query',
    }));
  suggestions.push(...recentMatches);

  const tokenFragment = token.fragment.toLowerCase();
  const aliasMatches = Object.entries(aliases)
    .filter(([keyword]) => !tokenFragment || keyword.toLowerCase().includes(tokenFragment))
    .slice(0, 4)
    .map(([keyword, expansion]): QuerySuggestion => ({
      id: `alias:${keyword}`,
      group: 'Aliases',
      kind: 'alias',
      label: keyword,
      detail: expansion,
      insertText: keyword,
      replacement: token,
      appendSpace: true,
    }));
  suggestions.push(...aliasMatches);

  const searchFields = [
    ...capabilities.fields,
    {
      name: token.canSort ? capabilities.sort.field : '',
      label: capabilities.sort.label,
      description: capabilities.sort.description,
    },
  ].filter((field) => field.name);
  const fieldMatches = searchFields
    .filter(
      ({ name, label }) =>
        !tokenFragment ||
        name.startsWith(tokenFragment) ||
        label.toLowerCase().startsWith(tokenFragment),
    )
    .slice(0, tokenFragment ? 8 : 6)
    .map(({ name, label, description }): QuerySuggestion => ({
      id: `field:${name}`,
      group: 'Search fields',
      kind: 'field',
      label,
      detail: description,
      insertText: `${name}:`,
      replacement: token,
      keepOpen: true,
    }));
  suggestions.push(...fieldMatches);
  return suggestions.slice(0, limit);
}

export function applyQuerySuggestion(
  query: string,
  suggestion: QuerySuggestion,
): { cursor: number; query: string } {
  if (suggestion.replacement === 'query') {
    return { query: suggestion.insertText, cursor: suggestion.insertText.length };
  }

  const { start, end } = suggestion.replacement;
  const after = query.slice(end);
  let insertion = suggestion.insertText;
  if (suggestion.appendSpace && !after) insertion += ' ';
  return {
    query: query.slice(0, start) + insertion + after,
    cursor: start + insertion.length + (suggestion.appendSpace && /^\s/.test(after) ? 1 : 0),
  };
}
