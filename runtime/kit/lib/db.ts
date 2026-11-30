/**
 * Typed wrapper over the injected `window.db` runtime.
 */

/** Fields the server adds to every stored record. */
export interface DbMeta {
  id: string;
  created_at: string;
  updated_at: string;
}

export type DbRecord<T> = T & DbMeta;

/** Strict-equality field filter, e.g. `{ status: "done", owner_id: "r_1" }`. */
export type Where<T> = { [K in keyof T]?: T[K] } & Partial<Record<keyof DbMeta, string>>;

export type SortDirection = "asc" | "desc";

/** Applied in key order: `{ priority: "desc", created_at: "asc" }`. */
export type Sort<T> = { [K in keyof DbRecord<T>]?: SortDirection };

export interface QueryOptions<T> {
  where?: Where<T>;
  sort?: Sort<T>;
  limit?: number;
}

type BatchData = Record<string, unknown>;
type BatchComparison = "eq" | "ne" | "gt" | "gte" | "lt" | "lte";
export type BatchCondition = Record<string, string | number | boolean | null | unknown[] | Partial<Record<BatchComparison, unknown>>>;

export type BatchOp =
  | { op: "add"; collection: string; data: BatchData; ref?: string }
  | ({ op: "update"; collection: string; id: string; if?: BatchCondition } &
     ({ data: BatchData; inc?: Record<string, number> } | { data?: BatchData; inc: Record<string, number> }))
  | { op: "remove"; collection: string; id: string; if?: BatchCondition };

export interface DbConditionFailedError extends Error {
  code: "condition_failed";
  op_index: number;
}

export type BatchResult =
  | { op: "add" | "update"; collection: string; id: string; item: DbRecord<Record<string, unknown>> }
  | { op: "remove"; collection: string; id: string };

/** Shape of the raw injected runtime. */
export interface AtomsBridge {
  list(collection: string): Promise<unknown[]>;
  add(collection: string, data: object): Promise<unknown>;
  update(collection: string, id: string, patch: object): Promise<unknown>;
  remove(collection: string, id: string): Promise<unknown>;
  batch(ops: BatchOp[]): Promise<BatchResult[]>;
  get(collection: string, id: string): Promise<unknown>;
  query(collection: string, options?: object): Promise<unknown[]>;
  count(collection: string, where?: object): Promise<number>;
}

declare global {
  interface Window {
    db: AtomsBridge;
  }
}

function bridge(): AtomsBridge {
  const b = typeof window !== "undefined" ? window.db : undefined;
  if (!b) throw new Error("db: window.db bridge is not available");
  return b;
}

export const db = {
  /** All records of a collection. */
  list<T = Record<string, unknown>>(collection: string): Promise<DbRecord<T>[]> {
    return bridge().list(collection) as Promise<DbRecord<T>[]>;
  },

  /** One record by id, or `null`. */
  get<T = Record<string, unknown>>(collection: string, id: string): Promise<DbRecord<T> | null> {
    return bridge().get(collection, id) as Promise<DbRecord<T> | null>;
  },

  /** Filter (strict equality), sort and limit. */
  query<T = Record<string, unknown>>(collection: string, options: QueryOptions<T> = {}): Promise<DbRecord<T>[]> {
    return bridge().query(collection, options) as Promise<DbRecord<T>[]>;
  },

  /** Number of records, optionally matching `where`. */
  count<T = Record<string, unknown>>(collection: string, where?: Where<T>): Promise<number> {
    return bridge().count(collection, where);
  },

  /** Insert; the server generates `id`, `created_at`, `updated_at`. */
  add<T = Record<string, unknown>>(collection: string, data: T): Promise<DbRecord<T>> {
    return bridge().add(collection, data as object) as Promise<DbRecord<T>>;
  },

  /** Shallow-merge `patch` into an existing record. */
  update<T = Record<string, unknown>>(collection: string, id: string, patch: Partial<T>): Promise<DbRecord<T>> {
    return bridge().update(collection, id, patch as object) as Promise<DbRecord<T>>;
  },

  /** Delete by id. */
  async remove(collection: string, id: string): Promise<void> {
    await bridge().remove(collection, id);
  },

  /** Run add/update/remove ops in order inside one transaction; any failure rolls back all. */
  batch(ops: BatchOp[]): Promise<BatchResult[]> {
    return bridge().batch(ops);
  },
};

export type Db = typeof db;
export default db;
