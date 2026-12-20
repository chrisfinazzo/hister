// SPDX-License-Identifier: AGPL-3.0-or-later

import type { SearchCapabilities } from '#lib/search-schema.js';

export type QuerySyntax = Pick<SearchCapabilities, 'fields' | 'sort'>;

export interface QueryToken {
  start: number;
  end: number;
  text: string;
}

// Only unescaped delimiters outside quotes can end a term. Inside a
// regexp character class even a closing parenthesis is literal.
function* delimiters(query: string, start: number, regexp: boolean) {
  let quoted = false;
  let inClass = false;
  for (let pos = start; pos < query.length; pos++) {
    const char = query[pos];
    if (char === '\\') {
      pos++;
      continue;
    }
    if (!regexp && char === '"') quoted = !quoted;
    if (quoted) continue;
    if (char === '[') inClass = regexp;
    if (char === ']') inClass = false;
    if (/\s/.test(char) || (!inClass && '()|'.includes(char))) yield pos;
  }
}

// Filter chips keep a group intact. Completions edit one term at a time.
// Raw URLs and regular expressions can contain their own parentheses.
type TokenMode = 'group' | 'term' | 'url' | 'regexp';

function tokenEnd(query: string, start: number, mode: TokenMode) {
  let depth = 0;
  for (const pos of delimiters(query, start, mode === 'regexp')) {
    switch (query[pos]) {
      case '(':
        if (mode === 'term') return pos === start ? pos + 1 : pos;
        depth++;
        break;
      case ')':
        if (mode !== 'group' && depth === 0) return pos;
        depth--;
        break;
      case '|':
        if (depth === 0 && mode !== 'regexp') return pos;
        break;
      default:
        if (depth === 0 || mode !== 'group') return pos;
    }
  }
  return query.length;
}

function fieldPrefix(text: string, fields: Set<string>) {
  const prefix = text.match(/^-*([a-z_][\w.]*):\s*/);
  if (!prefix) return null;
  const name = prefix[1];
  if (!fields.has(name) && !/^metadata\..+/.test(name) && name !== 'url_re') return null;
  return { name, length: prefix[0].length };
}

function* scanQuery(query: string, syntax?: QuerySyntax, splitGroups = false) {
  const fields = new Set(syntax?.fields.map((field) => field.name));
  let start = 0;
  while (start < query.length) {
    if (/\s/.test(query[start])) {
      start++;
      continue;
    }
    const prefix = fieldPrefix(query.slice(start), fields);
    const field = prefix?.name ?? '';
    let valueStart = start + (prefix?.length ?? 0);
    let mode: TokenMode = 'group';
    if (field === 'url_re' && query[valueStart] !== '"') {
      mode = 'regexp';
    } else if (splitGroups) {
      while (query[valueStart] === '-') valueStart++;
      mode = (field === 'url' || field === 'id') && query[valueStart] !== '(' ? 'url' : 'term';
    }
    // A standalone pipe or closing parenthesis is itself a token.
    const end = Math.max(start + 1, tokenEnd(query, valueStart, mode));
    const opensGroup = mode === 'term' && query[valueStart] === '(';
    yield { start, end, text: query.slice(start, end), valueStart, field, opensGroup };
    start = end;
  }
}

export function queryTokens(query: string, syntax?: QuerySyntax): QueryToken[] {
  return Array.from(scanQuery(query, syntax), ({ start, end, text }) => ({ start, end, text }));
}

export interface CompletionToken {
  start: number;
  end: number;
  fragment: string;
  field: string;
  canSort: boolean;
}

function isLiteralOrOperator(text: string, value: string) {
  return /["\\]/.test(value) || ['AND', 'OR', 'NOT'].includes(text);
}

// Match what was typed before the cursor, but replace through the end
// of the term. The field prefix and any negation stay outside the edit.
export function queryTokenAt(
  query: string,
  cursor: number,
  syntax: QuerySyntax,
): CompletionToken | null {
  cursor = Math.max(0, Math.min(cursor, query.length));
  const scopes: string[] = [];
  let afterNot = false;
  for (const token of scanQuery(query, syntax, true)) {
    if (token.start > cursor) break;
    const field = token.field || scopes.at(-1) || '';
    if (token.opensGroup) {
      if (token.end > cursor) return null;
      scopes.push(field);
    } else if (token.text === ')') {
      if (token.end > cursor) break;
      if (token.end === cursor) return null;
      scopes.pop();
    } else if (token.text !== '|' && token.end >= cursor) {
      const value = query.slice(token.valueStart, token.end);
      if (cursor < token.valueStart || isLiteralOrOperator(token.text, value)) return null;
      const canSort = !scopes.length && !afterNot && token.start === token.valueStart;
      const fragment = query.slice(token.valueStart, cursor);
      return { start: token.valueStart, end: token.end, fragment, field, canSort };
    }
    afterNot = token.text === 'NOT';
  }
  return {
    start: cursor,
    end: cursor,
    fragment: '',
    field: scopes.at(-1) || '',
    canSort: !scopes.length && !afterNot,
  };
}

export function hasTopLevelOr(query: string, syntax?: QuerySyntax): boolean {
  return queryTokens(query, syntax).some(({ text }) => text === 'OR' || text === '|');
}
