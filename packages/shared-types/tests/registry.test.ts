import { describe, expect, it } from 'vitest';
import { NODE_TYPES, getNodeDescriptor, listNodeTypes } from '../src/registry.js';

describe('NODE_TYPES registry', () => {
  it('exposes the registered node types (Sprint 4 ten + Sprint 11 action.template)', () => {
    expect(listNodeTypes().sort()).toEqual([
      'action.delay',
      'action.http',
      'action.template',
      'action.transform',
      'ai.classify',
      'ai.extract',
      'ai.generate',
      'ai.summarize',
      'logic.branch',
      'trigger.manual',
      'trigger.webhook',
    ]);
  });

  it('action.template (Sprint 11 plugin proof) requires a non-empty template string', () => {
    const d = getNodeDescriptor('action.template')!;
    expect(d.category).toBe('action');
    expect(d.configSchema.safeParse({ template: 'Hello {{n1.name}}' }).success).toBe(true);
    expect(d.configSchema.safeParse({ template: '' }).success).toBe(false);
    expect(d.configSchema.safeParse({}).success).toBe(false);
    expect(d.configSchema.safeParse({ template: 'x', extra: 1 }).success).toBe(false); // strict
  });

  it('every type id is unique', () => {
    const ids = NODE_TYPES.map((d) => d.type);
    expect(new Set(ids).size).toBe(ids.length);
  });

  it('every category is one of trigger|action|logic|ai', () => {
    for (const d of NODE_TYPES) {
      expect(['trigger', 'action', 'logic', 'ai']).toContain(d.category);
    }
  });
});

describe('per-type config schemas', () => {
  it('action.http accepts a minimal valid config', () => {
    const d = getNodeDescriptor('action.http')!;
    const r = d.configSchema.safeParse({ method: 'GET', url: 'https://example.com' });
    expect(r.success).toBe(true);
  });

  it('action.http rejects unknown methods', () => {
    const d = getNodeDescriptor('action.http')!;
    expect(d.configSchema.safeParse({ method: 'TEAPOT', url: 'x' }).success).toBe(false);
  });

  it('action.http rejects extra properties (strict)', () => {
    const d = getNodeDescriptor('action.http')!;
    expect(
      d.configSchema.safeParse({ method: 'GET', url: 'x', secretKey: 'x' }).success,
    ).toBe(false);
  });

  it('ai.classify requires at least 2 labels', () => {
    const d = getNodeDescriptor('ai.classify')!;
    expect(
      d.configSchema.safeParse({ prompt: 'p', input: 'i', labels: ['only-one'] }).success,
    ).toBe(false);
    expect(
      d.configSchema.safeParse({ prompt: 'p', input: 'i', labels: ['a', 'b'] }).success,
    ).toBe(true);
  });

  it('logic.branch requires a condition', () => {
    const d = getNodeDescriptor('logic.branch')!;
    expect(d.configSchema.safeParse({}).success).toBe(false);
    expect(d.configSchema.safeParse({ condition: 'x > 0' }).success).toBe(true);
  });

  it('unknown type returns undefined', () => {
    expect(getNodeDescriptor('fictional.type')).toBeUndefined();
  });
});
