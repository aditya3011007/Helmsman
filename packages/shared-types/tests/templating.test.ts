import { describe, expect, it } from 'vitest';
import { collectTemplates, parseTemplates } from '../src/templating.js';

describe('parseTemplates', () => {
  it('parses a single token', () => {
    expect(parseTemplates('{{n1.body}}')).toEqual([
      { raw: '{{n1.body}}', nodeId: 'n1', path: ['body'] },
    ]);
  });

  it('parses multiple tokens in one string', () => {
    expect(parseTemplates('hi {{n1.body}} and {{n2.status.code}}')).toEqual([
      { raw: '{{n1.body}}', nodeId: 'n1', path: ['body'] },
      { raw: '{{n2.status.code}}', nodeId: 'n2', path: ['status', 'code'] },
    ]);
  });

  it('returns [] when no templates are present', () => {
    expect(parseTemplates('plain string')).toEqual([]);
  });

  it('tolerates whitespace inside the braces', () => {
    expect(parseTemplates('{{ n1.body }}')).toEqual([
      { raw: '{{ n1.body }}', nodeId: 'n1', path: ['body'] },
    ]);
  });

  it('rejects a token with no dot path', () => {
    expect(parseTemplates('{{n1}}')).toBeNull();
  });

  it('rejects a token with an invalid identifier', () => {
    expect(parseTemplates('{{1n.body}}')).toBeNull();
  });

  it('rejects an empty token', () => {
    expect(parseTemplates('{{}}')).toBeNull();
  });
});

describe('collectTemplates', () => {
  it('walks nested objects and arrays', () => {
    const value = {
      url: '{{n1.body.url}}',
      headers: { Authorization: 'Bearer {{n0.token}}' },
      items: ['{{n2.first}}', 42, null, true],
    };
    expect(collectTemplates(value)).toEqual([
      { raw: '{{n1.body.url}}', nodeId: 'n1', path: ['body', 'url'] },
      { raw: '{{n0.token}}', nodeId: 'n0', path: ['token'] },
      { raw: '{{n2.first}}', nodeId: 'n2', path: ['first'] },
    ]);
  });

  it('returns null on any malformed token', () => {
    expect(collectTemplates({ key: 'bad {{n1}}' })).toBeNull();
  });

  it('ignores non-string leaves', () => {
    expect(collectTemplates({ n: 1, b: true, x: null })).toEqual([]);
  });
});
