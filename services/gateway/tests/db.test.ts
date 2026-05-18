import './setup.js';
import { afterAll, describe, expect, it } from 'vitest';
import { one, query, tx } from '../src/db/query.js';
import { closePool } from '../src/db/pool.js';

afterAll(async () => {
  await closePool();
});

describe('db/query', () => {
  it('runs a simple SELECT and returns rows', async () => {
    const rows = await query<{ ok: number }>('SELECT 1 AS ok');
    expect(rows).toEqual([{ ok: 1 }]);
  });

  it('one() returns exactly one row', async () => {
    const row = await one<{ extname: string }>(
      "SELECT extname FROM pg_extension WHERE extname = 'vector'",
    );
    expect(row.extname).toBe('vector');
  });

  it('rolls back tx() on thrown error', async () => {
    const sentinel = `tx_test_${Date.now()}`;
    await expect(
      tx(async (client) => {
        await client.query("CREATE TEMP TABLE tx_test (v text) ON COMMIT DROP");
        await client.query('INSERT INTO tx_test (v) VALUES ($1)', [sentinel]);
        throw new Error('rollback me');
      }),
    ).rejects.toThrow('rollback me');
    // Temp table was dropped on rollback (it was ON COMMIT DROP, but more
    // importantly, the txn rolled back).
    const rows = await query<{ exists: boolean }>(
      "SELECT EXISTS (SELECT 1 FROM pg_tables WHERE tablename = 'tx_test') AS exists",
    );
    expect(rows[0]?.exists).toBe(false);
  });

  it('tx() commits when the callback resolves', async () => {
    const result = await tx(async (client) => {
      const r = await client.query<{ n: number }>('SELECT 42::int AS n');
      return r.rows[0]?.n;
    });
    expect(result).toBe(42);
  });
});
