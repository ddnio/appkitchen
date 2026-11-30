const { appID, seed } = JSON.parse(document.currentScript.previousElementSibling.textContent);
const storageKey = "appkitchen:export:v1:" + appID;
const collPattern = /^[a-z][a-z0-9_]{0,31}$/;
const refPattern = /^[$]([$]?)([A-Za-z][A-Za-z0-9_]{0,31})[.]id$/;
const refName = /^[A-Za-z][A-Za-z0-9_]{0,31}$/;
const metadata = new Set(["id", "created_at", "updated_at", "_origin"]);
const operators = new Set(["eq", "ne", "gt", "gte", "lt", "lte"]);
const encoder = new TextEncoder();

function isObject(value) {
  return value !== null && typeof value === "object" && !Array.isArray(value);
}

function checkCollection(coll) {
  if (typeof coll !== "string" || !collPattern.test(coll)) throw new Error("db: invalid collection");
}

function validID(id) {
  return typeof id === "string" && id !== "" && !/^(?:\.|\.\.)$|[\/\\]/.test(id);
}

function newID() {
  const bytes = crypto.getRandomValues(new Uint8Array(6));
  return "r_" + Array.from(bytes, byte => byte.toString(16).padStart(2, "0")).join("");
}

function itemData(data) {
  return Object.fromEntries(Object.entries(data).filter(([key]) => !metadata.has(key)));
}

function checkRecordSize(item) {
  if (encoder.encode(JSON.stringify(item)).length > 256 * 1024) throw new Error("db: record is too large");
}

function insert(state, coll, id, data) {
  const now = new Date().toISOString();
  const item = { ...itemData(data), id, created_at: now, updated_at: now };
  checkRecordSize(item);
  if (!Object.hasOwn(state.collections, coll)) state.collections[coll] = [];
  state.collections[coll].push(item);
  return item;
}

function write(state) {
  localStorage.setItem(storageKey, JSON.stringify(state));
}

function read() {
  const current = localStorage.getItem(storageKey);
  const state = current === null ? { seeded: false, collections: {} } : JSON.parse(current);
  if (!state.seeded && seed.length) {
    for (const row of seed) insert(state, row.collection, row.id, row.data);
    state.seeded = true;
    write(state);
  }
  return state;
}

function rows(state, coll) {
  return Object.hasOwn(state.collections, coll) ? state.collections[coll] : [];
}

function resolveValue(value, refs, index) {
  if (typeof value === "string") {
    const match = refPattern.exec(value);
    if (!match) return value;
    if (match[1]) return value.slice(1);
    if (!refs.has(match[2])) throw invalidOp(index, "unknown or forward reference " + value);
    return refs.get(match[2]);
  }
  if (Array.isArray(value)) return value.map(field => resolveValue(field, refs, index));
  if (isObject(value)) {
    return Object.fromEntries(Object.entries(value).map(([key, field]) => [key, resolveValue(field, refs, index)]));
  }
  return value;
}

function invalidOp(index, message) {
  return new Error("db: invalid batch operation " + (index + 1) + ": " + message);
}

function prepareOps(ops) {
  if (!Array.isArray(ops) || ops.length > 200) throw new Error("db: batch requires at most 200 operations");
  if (encoder.encode(JSON.stringify({ ops })).length > 1024 * 1024) throw new Error("db: batch is too large");
  const refs = new Map();
  return ops.map((op, index) => {
    if (!isObject(op)) throw invalidOp(index, "expected an object");
    const { op: kind, collection, id, data, ref, if: predicate, inc } = op;
    checkCollection(collection);
    const hasData = data != null;
    const hasIf = predicate != null;
    const hasInc = inc != null;
    if ((hasData && !isObject(data)) || (hasIf && !isObject(predicate)) || (hasInc && !isObject(inc))) {
      throw invalidOp(index, "data, if and inc require objects");
    }
    if ((kind === "add" && (!hasData || hasIf || hasInc)) ||
        (kind !== "add" && (ref || !validID(id))) ||
        (kind === "update" && !hasData && (!hasInc || Object.keys(inc).length === 0)) ||
        (kind === "remove" && hasInc) ||
        (kind !== "add" && kind !== "update" && kind !== "remove")) {
      throw invalidOp(index, "operation or fields");
    }
    for (const condition of Object.values(predicate ?? {})) {
      if (isObject(condition)) {
        const keys = Object.keys(condition);
        if (!keys.length || keys.some(key => !operators.has(key))) throw invalidOp(index, "invalid comparison");
      }
    }
    for (const [field, delta] of Object.entries(inc ?? {})) {
      if (!Number.isFinite(delta) || metadata.has(field) || (hasData && Object.hasOwn(data, field))) {
        throw invalidOp(index, "invalid or conflicting increment " + field);
      }
    }
    const resolved = {
      ...op,
      data: resolveValue(data, refs, index),
      id: resolveValue(id, refs, index)
    };
    if (kind === "add") {
      resolved.id = newID();
      if (ref != null && ref !== "") {
        if (typeof ref !== "string" || !refName.test(ref) || refs.has(ref)) {
          throw invalidOp(index, "invalid or duplicate reference");
        }
        refs.set(ref, resolved.id);
      }
    }
    return resolved;
  });
}

function equal(a, b) {
  if (a === b) return true;
  if (Array.isArray(a)) return Array.isArray(b) && a.length === b.length && a.every((value, i) => equal(value, b[i]));
  if (!isObject(a) || !isObject(b)) return false;
  const keys = Object.keys(a);
  return keys.length === Object.keys(b).length && keys.every(key => Object.hasOwn(b, key) && equal(a[key], b[key]));
}

function conditionMatches(actual, condition) {
  if (!isObject(condition)) return equal(actual, condition);
  return Object.entries(condition).every(([operator, expected]) => {
    if (operator === "eq") return equal(actual, expected);
    if (operator === "ne") return !equal(actual, expected);
    if (typeof actual !== typeof expected || (typeof actual !== "number" && typeof actual !== "string")) return false;
    switch (operator) {
      case "gt": return actual > expected;
      case "gte": return actual >= expected;
      case "lt": return actual < expected;
      case "lte": return actual <= expected;
    }
    return false;
  });
}

function apply(state, op, index, allowMissingRemove = false) {
  const { op: kind, collection, id, data, if: predicate, inc } = op;
  const result = { op: kind, collection, id };
  if (kind === "add") {
    result.item = insert(state, collection, id, data);
    return result;
  }
  const items = rows(state, collection);
  const position = items.findIndex(row => row.id === id);
  const item = items[position];
  if (predicate != null && (!item || !Object.entries(predicate).every(([field, value]) =>
    Object.hasOwn(item, field) && conditionMatches(item[field], value)))) {
    throw Object.assign(new Error("db: condition failed at operation " + (index + 1)), {
      code: "condition_failed", op_index: index
    });
  }
  if (!item) {
    if (allowMissingRemove) return result;
    throw new Error("db: record not found");
  }
  if (kind === "remove") {
    items.splice(position, 1);
    return result;
  }
  const updated = { ...item, ...itemData(data ?? {}), updated_at: new Date().toISOString() };
  for (const [field, delta] of Object.entries(inc ?? {})) {
    const sum = item[field] + delta;
    if (!Object.hasOwn(item, field) || !Number.isFinite(item[field]) || !Number.isFinite(sum)) {
      throw invalidOp(index, "missing or non-numeric increment field " + field);
    }
    updated[field] = sum;
  }
  checkRecordSize(updated);
  items[position] = result.item = updated;
  return result;
}

function single(op, collection, id, data) {
  checkCollection(collection);
  if (!validID(id) || (op !== "remove" && !isObject(data))) throw new Error("db: invalid parameters");
  const state = read();
  const result = apply(state, { op, collection, id, data }, 0, op === "remove");
  write(state);
  return op === "remove" ? true : result.item;
}

function filtered(collection, where) {
  checkCollection(collection);
  if (where != null && !isObject(where)) throw new Error("db: invalid filter");
  const entries = Object.entries(where ?? {}).filter(([, value]) => value !== undefined);
  return rows(read(), collection).filter(item => entries.every(([field, value]) =>
    Object.hasOwn(item, field) && equal(item[field], value)));
}

function rank(value) {
  if (value == null) return 0;
  switch (typeof value) {
    case "number": return 1;
    case "boolean": return 2;
    case "string": return 3;
    default: return 4;
  }
}

function compare(a, b) {
  const aRank = rank(a);
  const delta = aRank - rank(b);
  if (delta) return delta;
  if (aRank === 4) {
    a = JSON.stringify(a);
    b = JSON.stringify(b);
  }
  return a < b ? -1 : a > b ? 1 : 0;
}

window.db = {
  async list(collection) {
    checkCollection(collection);
    return rows(read(), collection);
  },
  async get(collection, id) {
    checkCollection(collection);
    if (!validID(id)) throw new Error("db: invalid record id");
    return rows(read(), collection).find(row => row.id === id) ?? null;
  },
  async query(collection, { where, sort = {}, limit } = {}) {
    if (!isObject(sort) || (limit !== undefined && (!Number.isInteger(limit) || limit < 0))) {
      throw new Error("db: invalid query");
    }
    const order = Object.entries(sort);
    if (order.some(([, direction]) => direction !== "asc" && direction !== "desc")) throw new Error("db: invalid sort");
    const items = filtered(collection, where);
    items.sort((a, b) => {
      for (const [field, direction] of order) {
        const delta = compare(Object.hasOwn(a, field) ? a[field] : null, Object.hasOwn(b, field) ? b[field] : null);
        if (delta) return direction === "desc" ? -delta : delta;
      }
      return 0;
    });
    return items.slice(0, limit);
  },
  async count(collection, where) { return filtered(collection, where).length; },
  async add(collection, data) { return single("add", collection, newID(), data); },
  async update(collection, id, data) { return single("update", collection, id, data); },
  async remove(collection, id) { return single("remove", collection, id); },
  async batch(ops) {
    const prepared = prepareOps(ops);
    const state = read();
    const results = prepared.map((op, index) => apply(state, op, index));
    if (results.length) write(state);
    return results;
  }
};

document.addEventListener("click", event => {
  const link = event.target instanceof Element ? event.target.closest('a[href^="#"]') : null;
  if (!link) return;
  let id = link.getAttribute("href").slice(1);
  try { id = decodeURIComponent(id); } catch {}
  const target = document.getElementById(id) || document.getElementsByName(id)[0];
  if (target || !id || id === "top") {
    event.preventDefault();
    if (target) target.scrollIntoView({ behavior: "smooth", block: "start" });
    else window.scrollTo({ top: 0, behavior: "smooth" });
  }
}, true);

if (seed.length) read();
