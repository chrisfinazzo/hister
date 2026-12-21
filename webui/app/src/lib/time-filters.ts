import { appendQueryFilters, queryFilters, removeQueryFilters } from './query-filters.js';
import type { QuerySyntax } from './query-tokens.js';

interface TimeFilter {
  comparison: string;
  value: string;
  calendar?: { from: string; to: string };
}

export function shiftISODate(value: string, days: number): string {
  if (!/^\d{4}-\d{2}-\d{2}$/.test(value)) return '';
  const date = new Date(`${value}T00:00:00Z`);
  if (Number.isNaN(date.getTime()) || date.toISOString().slice(0, 10) !== value) return '';
  date.setUTCDate(date.getUTCDate() + days);
  return date.toISOString().slice(0, 10);
}

function calendarDate(value: string, last: boolean, today: string): string {
  if (value === 'today') return today;
  if (value === 'yesterday') return shiftISODate(today, -1);
  if (/^\d{4}$/.test(value)) return value + (last ? '-12-31' : '-01-01');
  if (!/^\d{4}-\d{2}$/.test(value)) return shiftISODate(value, 0);
  const first = shiftISODate(value + '-01', 0);
  if (!last || !first) return first;
  const date = new Date(first + 'T00:00:00Z');
  date.setUTCMonth(date.getUTCMonth() + 1, 0);
  return date.toISOString().slice(0, 10);
}

function parseTimeValue(value: string, today: string): TimeFilter | null {
  const match = value.match(/^(<=|>=|<|>)(\d+[smhdwSMHDW]|\d{4}-\d{2}-\d{2})$/);
  if (match) {
    if (match[2].includes('-') && !shiftISODate(match[2], 0)) return null;
    return { comparison: match[1], value: match[2] };
  }
  const [first, last = first, extra] = value.split('..');
  if (extra !== undefined || (!first && !last)) return null;
  const from = calendarDate(first, false, today);
  const to = calendarDate(last, true, today);
  if ((first && !from) || (last && !to) || (to && from > to)) return null;
  return { comparison: '', value, calendar: { from, to } };
}

function validTimeFilters(text: string, field: string, syntax?: QuerySyntax) {
  const today = new Date().toISOString().slice(0, 10);
  return queryFilters(text, [field], syntax).flatMap((filter) => {
    const parsed = !filter.negated && parseTimeValue(filter.value, today);
    return parsed ? [{ filter, ...parsed }] : [];
  });
}

export function timeFilters(text: string, field: string, syntax?: QuerySyntax): TimeFilter[] {
  return validTimeFilters(text, field, syntax).map(({ comparison, value }) => ({
    comparison,
    value,
  }));
}

export function removeTimeFilters(text: string, field: string, syntax?: QuerySyntax): string {
  return removeQueryFilters(
    text,
    validTimeFilters(text, field, syntax).map(({ filter }) => filter),
    syntax,
  );
}

export function replaceTimeFilters(
  text: string,
  field: string,
  filters: string[],
  syntax?: QuerySyntax,
): string {
  if (!field) return text;
  const remaining = removeTimeFilters(text, field, syntax);
  const tokens = filters.map((filter) => `${field}:${filter}`);
  return appendQueryFilters(remaining, tokens, syntax);
}

export function customDatesFromQuery(
  text: string,
  field: string,
  syntax?: QuerySyntax,
): { from: string; to: string } {
  let from = '';
  let to = '';
  for (const filter of validTimeFilters(text, field, syntax)) {
    if (filter.calendar) {
      if (filter.calendar.from) from = filter.calendar.from;
      if (filter.calendar.to) to = filter.calendar.to;
      continue;
    }
    if (!/^\d{4}-\d{2}-\d{2}$/.test(filter.value)) continue;
    if (filter.comparison === '>=') from = filter.value;
    if (filter.comparison === '<') to = shiftISODate(filter.value, -1);
  }
  return { from, to };
}
