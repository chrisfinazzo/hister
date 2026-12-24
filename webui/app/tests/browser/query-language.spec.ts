import { expect, test } from '@playwright/test';
import { mockAPI } from './fixtures';
import { queryFilters, removeQueryFilters, toggleQueryFilter } from '../../src/lib/query-filters';
import { customDatesFromQuery, replaceTimeFilters, timeFilters } from '../../src/lib/time-filters';
import { sortDirectiveFromQuery } from '../../src/lib/sort-directive';
import { emptySearchCapabilities } from '../../src/lib/search-schema';
import { queryTokenAt } from '../../src/lib/query-tokens';
import {
  applyQuerySuggestion,
  buildQuerySuggestions,
  facetSuggestionContext,
} from '../../src/lib/query-suggestions';

function suggestionOptions(query: string, cursor: number) {
  const capabilities = emptySearchCapabilities();
  capabilities.fields = [
    { name: 'type', label: 'Type', description: '', kind: 'enum', valueSet: 'document_types' },
    { name: 'title', label: 'Title', description: '', kind: 'text' },
    { name: 'domain', label: 'Domain', description: '', kind: 'keyword', facet: 'domains' },
    { name: 'url', label: 'URL', description: '', kind: 'keyword' },
    { name: 'url_re', label: 'URL regexp', description: '', kind: 'regexp' },
  ];
  capabilities.sort = {
    field: 'sort',
    label: 'Sort',
    description: '',
    options: [{ value: 'date', label: 'Date', visible: true }],
  };
  capabilities.facets = [
    { name: 'domains', label: 'Domains', queryField: 'domain', kind: 'terms', defaultSize: 10 },
  ];
  capabilities.valueSets.document_types = [
    { value: 'web' },
    { value: 'local' },
    { value: 'remote' },
  ];
  return { query, cursor, capabilities, aliases: { reading: 'label:reading' }, recentSearches: [] };
}

test('completing a field in a group preserves adjacent alternatives and negation', () => {
  const query = '🔎 (notes|-ty|guide) sort:date';
  const cursor = query.indexOf('|guide');
  const suggestions = buildQuerySuggestions(suggestionOptions(query, cursor));
  const field = suggestions.find((item) => item.label === 'Type');
  expect(field).toBeDefined();
  expect(applyQuerySuggestion(query, field!)).toEqual({
    query: '🔎 (notes|-type:|guide) sort:date',
    cursor: '🔎 (notes|-type:'.length,
  });
});

test('grouped values inherit their field and leave surrounding syntax untouched', () => {
  for (const [prefix, suffix] of [
    ['type:(web|', ') notes'],
    ['NOT type: (web OR (-', '|local))'],
    ['type:(web OR ', ''],
    ['(title:guide|type:  ', ')'],
    ['title:(notes OR type:', ')'],
    ['-type:', '  guide'],
  ]) {
    const query = prefix + 're' + suffix;
    const cursor = prefix.length + 2;
    const suggestions = buildQuerySuggestions(suggestionOptions(query, cursor));
    expect(
      suggestions.map((item) => item.label),
      query,
    ).toEqual(['remote']);
    const inserted = prefix + 'remote' + (suffix ? '' : ' ');
    expect(applyQuerySuggestion(query, suggestions[0]), query).toEqual({
      query: inserted + suffix,
      cursor: inserted.length + (suffix.startsWith(' ') ? 1 : 0),
    });
  }
});

test('editing the middle of a value matches the typed prefix and replaces the whole value', () => {
  const query = 'type:(web|reold) notes';
  const [option] = buildQuerySuggestions(suggestionOptions(query, query.indexOf('old')));
  expect(option?.label).toBe('remote');
  expect(applyQuerySuggestion(query, option).query).toBe('type:(web|remote) notes');
});

test('only top level terms offer sort completions', () => {
  for (const prefix of ['', '(guide|notes) ', 'title:(notes OR guide) ']) {
    const query = prefix + 'sort:da';
    const [option] = buildQuerySuggestions(suggestionOptions(query, query.length));
    expect(applyQuerySuggestion(query, option).query).toBe(prefix + 'sort:date ');
  }
  for (const query of ['(sort:da', '(sor', 'NOT sort:da', '-sort:da', 'NOT sor', '-sor']) {
    expect(buildQuerySuggestions(suggestionOptions(query, query.length)), query).toEqual([]);
  }
});

test('literal content and completed groups never start a new completion', () => {
  for (const query of [
    '"literal (ty',
    'title:(notes OR re',
    'title:  re',
    'metadata.author: re',
    'notes\\|ty',
    'notes\\ re',
    'url:https://example.org/(ty',
    'url_re:(title|ty',
    'url_re:[(]domain:ex',
    'domain:"word ex"',
    'domain:ex\\|ty',
    'type:(web|local)',
    'domain:(example.com OR',
    'type:("local" | "re',
  ]) {
    const options = suggestionOptions(query, query.length);
    expect(buildQuerySuggestions(options), query).toEqual([]);
    expect(facetSuggestionContext(query, query.length, options.capabilities), query).toBeNull();
  }
});

test('an unquoted URL regexp ends at whitespace even when it contains a double quote', () => {
  const query = 'url_re:[^"]+ type:(web|re)';
  const { capabilities } = suggestionOptions(query, query.length - 1);
  expect(queryTokenAt(query, query.length - 1, capabilities)).toMatchObject({
    field: 'type',
    fragment: 're',
    start: query.lastIndexOf('re'),
    end: query.length - 1,
  });
});

test('a suggested facet value cannot introduce operators or wildcard matches', () => {
  const query = 'domain:(old.test|)';
  const options = suggestionOptions(query, query.length - 1);
  for (const [term, expected] of [
    ['a|b', '"a|b"'],
    ['OR', '"OR"'],
    ['test*', 'test\\*'],
    ['title:a', '"title:a"'],
  ]) {
    const [option] = buildQuerySuggestions({
      ...options,
      facets: { terms: { domains: { terms: [{ term, count: 1 }] } } },
    });
    expect(applyQuerySuggestion(query, option).query).toBe(`domain:(old.test|${expected})`);
  }
});

test('facet lookups omit the edited clause without leaving unfinished operators', () => {
  for (const [query, expected] of [
    ['domain:ex', '*'],
    ['"a  b" AND NOT domain: ex sort:date', '"a  b" sort:date'],
    ['guide -(type:web|domain:ex) title:notes', 'guide title:notes'],
    ['domain:(old.test OR ex) AND notes', 'notes'],
    ['guide domain:(old.test|ex', 'guide'],
    ['title:notes OR domain:ex', '*'],
  ]) {
    const cursor = query.indexOf('ex') + 2;
    const { capabilities } = suggestionOptions(query, cursor);
    expect(facetSuggestionContext(query, cursor, capabilities), query).toMatchObject({
      facetName: 'domains',
      baseQuery: expected,
    });
  }
});

test('moving the cursor into a domain group completes only its current value', async ({ page }) => {
  const { capabilities } = suggestionOptions('', 0);
  await mockAPI(page, { config: { showSuggestions: true, search: capabilities } });
  const lookups: string[] = [];
  await page.route('**/api/facets?**', async (route) => {
    const params = new URL(route.request().url()).searchParams;
    if (params.has('size_domains')) lookups.push(params.get('q') ?? '');
    await route.fulfill({
      json: { terms: { domains: { terms: [{ term: 'example.com', count: 2 }] } } },
    });
  });
  await page.goto('/?q=notes');
  const input = page.getByRole('searchbox');
  await input.fill('notes domain:(old.test|ex)');
  await input.press('ArrowLeft');
  await expect(page.getByRole('option').filter({ hasText: 'example.com' })).toBeVisible();
  expect(lookups.at(-1)).toBe('notes');
  await input.press('Tab');
  await expect(input).toHaveValue('notes domain:(old.test|example.com)');
  await expect(input).toHaveJSProperty(
    'selectionStart',
    'notes domain:(old.test|example.com'.length,
  );
});

test('facet filters constrain every OR branch', () => {
  for (const query of ['privacy OR security', 'privacy|security']) {
    expect(toggleQueryFilter(query, 'domain', 'example.com')).toBe(`(${query}) domain:example.com`);
  }
  expect(queryFilters('domain:example.com OR security', ['domain'])).toEqual([]);
  expect(toggleQueryFilter('title:(privacy OR security)', 'domain', 'example.com')).toBe(
    'title:(privacy OR security) domain:example.com',
  );
  expect(toggleQueryFilter('privacy', 'label', 'a|b')).toBe('privacy label:"a|b"');
});

test('removing filters preserves Boolean syntax', () => {
  for (const query of [
    'privacy AND domain:example.com',
    'domain:example.com AND privacy',
    'privacy AND NOT domain:example.com',
  ]) {
    const filters = queryFilters(query, ['domain']);
    expect(filters).toHaveLength(1);
    expect(removeQueryFilters(query, filters)).toBe('privacy');
  }
  expect(queryFilters('NOT domain:example.com', ['domain'])[0].negated).toBe(true);
});

test('calendar filters fill the inclusive date controls and can be replaced as a unit', () => {
  for (const [value, from, to] of [
    ['2024', '2024-01-01', '2024-12-31'],
    ['2024-02', '2024-02-01', '2024-02-29'],
    ['2024-02-29', '2024-02-29', '2024-02-29'],
    ['2024-02-29..2024-03', '2024-02-29', '2024-03-31'],
    ['..2024-02', '', '2024-02-29'],
    ['2024-12..', '2024-12-01', ''],
  ]) {
    const query = `guide AND updated:${value} added:2023`;
    expect(customDatesFromQuery(query, 'updated'), query).toEqual({ from, to });
    expect(replaceTimeFilters(query, 'updated', ['<7d'])).toBe('guide added:2023 updated:<7d');
  }
  for (const query of [
    'updated:2023-02-29',
    'updated:2024-05..2024-04',
    'updated:..',
    '-updated:2024-02',
    'updated:(2024 OR 2025)',
  ]) {
    expect(customDatesFromQuery(query, 'updated'), query).toEqual({ from: '', to: '' });
    expect(replaceTimeFilters(query, 'updated', ['<7d'])).toBe(`${query} updated:<7d`);
  }
});

test('editing a named UTC date range keeps both endpoints inclusive', async ({ page }) => {
  await page.clock.setFixedTime(new Date('2024-03-01T23:15:00Z'));
  const search = emptySearchCapabilities();
  search.fields = [
    { name: 'updated', label: 'Updated', description: '', kind: 'time', facet: 'updated' },
  ];
  search.facets = [
    {
      name: 'updated',
      label: 'Updated',
      queryField: 'updated',
      kind: 'date_ranges',
      defaultSize: 5,
    },
  ];
  await mockAPI(page, { config: { search } });
  await page.goto('/?q=guide%20updated:yesterday..today');
  await page.getByRole('button', { name: /^Filters/ }).click();
  await page.getByText('Custom', { exact: true }).click();
  const from = page.getByLabel('From', { exact: true });
  const to = page.getByLabel('To', { exact: true });
  await expect(from).toHaveValue('2024-02-29');
  await expect(to).toHaveValue('2024-03-01');
  await to.fill('2024-02-27');
  await expect(page.getByRole('searchbox')).toHaveValue('guide updated:yesterday..today');
  await expect(page.getByRole('alert')).toContainText(
    'End date must be on or after the start date',
  );
  await to.fill('2024-03-04');
  await expect(page.getByRole('searchbox')).toHaveValue('guide updated:2024-02-29..2024-03-04');
  await expect(to).toBeFocused();
});

test('date filters respect groups and Boolean alternatives', () => {
  expect(timeFilters('title:privacy OR updated:<7d', 'updated')).toEqual([]);
  expect(timeFilters('(privacy updated:<7d security)', 'updated')).toEqual([]);
  expect(replaceTimeFilters('privacy OR security', 'updated', ['<7d'])).toBe(
    '(privacy OR security) updated:<7d',
  );
  expect(replaceTimeFilters('privacy AND updated:<7d', 'updated', ['<30d'])).toBe(
    'privacy updated:<30d',
  );
});

test('sort directives inside groups remain search text', () => {
  const sort = {
    field: 'sort',
    label: 'Sort',
    description: '',
    options: [{ value: 'date', label: 'Date', visible: true }],
  };
  const syntax = { ...emptySearchCapabilities(), sort };
  expect(sortDirectiveFromQuery('(privacy sort:date security)', syntax)).toBeNull();
  expect(sortDirectiveFromQuery('NOT sort:date', syntax)).toBeNull();
  expect(sortDirectiveFromQuery('(privacy OR security) sort:date', syntax)).toBe('date');
  expect(toggleQueryFilter('privacy OR security sort:date', 'domain', 'example.com', syntax)).toBe(
    '(privacy OR security) domain:example.com sort:date',
  );
  expect(replaceTimeFilters('privacy OR security sort:date', 'updated', ['<7d'], syntax)).toBe(
    '(privacy OR security) updated:<7d sort:date',
  );
});

test('quoted operators and regexp pipes are not Boolean alternatives', () => {
  for (const query of [
    '"privacy OR security"',
    'url_re:privacy|security',
    'title:(privacy|security)',
  ]) {
    expect(toggleQueryFilter(query, 'domain', 'example.com')).toBe(`${query} domain:example.com`);
  }
  expect(toggleQueryFilter('privacy', 'label', '-archived')).toBe('privacy label:"-archived"');
});

test('spaces after field names preserve scope when editing filters', () => {
  const syntax = emptySearchCapabilities();
  syntax.fields = ['title', 'domain', 'updated', 'url_re'].map((name) => ({
    name,
    label: name,
    description: '',
    kind: 'text',
  }));
  syntax.sort = {
    field: 'sort',
    label: 'Sort',
    description: '',
    options: [{ value: 'date', label: 'Date', visible: true }],
  };
  expect(queryFilters('title: domain:example.com', ['domain'], syntax)).toEqual([]);
  expect(queryFilters('domain: example.com', ['domain'], syntax)[0].value).toBe('example.com');
  expect(sortDirectiveFromQuery('title: sort:date', syntax)).toBeNull();
  for (const query of ['title: OR security', 'url_re: privacy|security']) {
    expect(toggleQueryFilter(query, 'domain', 'example.com', syntax)).toBe(
      `${query} domain:example.com`,
    );
  }
  expect(toggleQueryFilter('unknown: OR security', 'domain', 'example.com', syntax)).toBe(
    '(unknown: OR security) domain:example.com',
  );
});

test('negation inside field values produces the correct filter chip', () => {
  for (const query of ['domain:-example.com', 'NOT domain:--example.com']) {
    expect(queryFilters(query, ['domain'])[0]).toMatchObject({
      value: 'example.com',
      negated: true,
    });
  }
  expect(queryFilters('NOT domain:-example.com', ['domain'])[0]).toMatchObject({
    value: 'example.com',
    negated: false,
  });
  expect(queryFilters('domain:"-example.com"', ['domain'])[0]).toMatchObject({
    value: '-example.com',
    negated: false,
  });
  expect(queryFilters('domain:--(example.com OR example.org)', ['domain'])).toEqual([]);
});
