import type { PoolClient, QueryResultRow } from 'pg';
import { getPool } from './pool.js';

export type QueryParams = ReadonlyArray<unknown>;

export async function query<T extends QueryResultRow = QueryResultRow>(
  sql: string,
  params: QueryParams = [],
): Promise<T[]> {
  const result = await getPool().query<T>(sql, params as unknown[]);
  return result.rows;
}

/** Run a query expecting exactly one row. Throws if the result has zero or >1 rows. */
export async function one<T extends QueryResultRow = QueryResultRow>(
  sql: string,
  params: QueryParams = [],
): Promise<T> {
  const rows = await query<T>(sql, params);
  if (rows.length !== 1) {
    throw new Error(`Expected exactly 1 row, got ${rows.length}`);
  }
  return rows[0] as T;
}

/** Run a query expecting zero or one row; returns undefined if zero. Throws if >1. */
export async function maybeOne<T extends QueryResultRow = QueryResultRow>(
  sql: string,
  params: QueryParams = [],
): Promise<T | undefined> {
  const rows = await query<T>(sql, params);
  if (rows.length > 1) {
    throw new Error(`Expected at most 1 row, got ${rows.length}`);
  }
  return rows[0];
}

/**
 * Run a function inside a transaction. The client passed in shares the txn;
 * use it for queries that must be part of the same atomic unit. Auto-commits
 * on success, rolls back on any thrown error.
 */
export async function tx<T>(fn: (client: PoolClient) => Promise<T>): Promise<T> {
  const client = await getPool().connect();
  try {
    await client.query('BEGIN');
    const result = await fn(client);
    await client.query('COMMIT');
    return result;
  } catch (err) {
    await client.query('ROLLBACK');
    throw err;
  } finally {
    client.release();
  }
}
