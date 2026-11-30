const pending = new Map();
let nextID = 0;
// Identifies this document to the host, which revokes the capability when the frame's document changes.
const docID = Math.random().toString(36).slice(2) + Date.now().toString(36);
window.__atomsPending = 0;

function take(id) {
  const request = pending.get(id);
  if (request) {
    pending.delete(id);
    clearTimeout(request.timer);
    window.__atomsPending = pending.size;
  }
  return request;
}

function dbError(message, details) {
  const err = new Error(message);
  if (typeof details?.code === "string") err.code = details.code;
  if (Number.isInteger(details?.op_index)) err.op_index = details.op_index;
  // The bridge delivers application failures without a location in the injected script.
  err.stack = String(err);
  return err;
}

function dbRequest(op, fields) {
  const id = ++nextID;
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => take(id)?.reject(dbError("db: timeout")), 5000);
    pending.set(id, { resolve, reject, timer });
    window.__atomsPending = pending.size;
    try {
      parent.postMessage({ ch: "atoms-db", id, doc: docID, op, ...fields }, "*");
    } catch (error) {
      take(id)?.reject(dbError(error.message));
    }
  });
}

window.addEventListener("message", event => {
  if (event.source !== parent || event.data?.ch !== "atoms-db") return;
  const request = take(event.data.id);
  if (!request) return;
  if (event.data.ok) request.resolve(event.data.data);
  else request.reject(dbError(event.data.error, event.data));
});

window.db = {
  list: coll => dbRequest("list", { coll }),
  get: (coll, rid) => dbRequest("get", { coll, rid }),
  query: (coll, options = {}) => dbRequest("query", { coll, options }),
  count: (coll, where) => dbRequest("count", { coll, options: { where, limit: 0 } }),
  add: (coll, data) => dbRequest("add", { coll, data }),
  update: (coll, rid, data) => dbRequest("update", { coll, rid, data }),
  remove: (coll, rid) => dbRequest("remove", { coll, rid }),
  batch: ops => dbRequest("batch", { ops })
};

// srcdoc documents resolve "#id" against the parent URL, so a plain fragment
// link would navigate the frame away. Scroll in place instead.
document.addEventListener("click", event => {
  const link = event.target instanceof Element ? event.target.closest('a[href^="#"]') : null;
  if (!link) return;
  event.preventDefault();
  let id = link.getAttribute("href").slice(1);
  try { id = decodeURIComponent(id); } catch {}
  if (!id || id === "top") {
    window.scrollTo({ top: 0, behavior: "smooth" });
    return;
  }
  const target = document.getElementById(id) || document.getElementsByName(id)[0];
  if (target) target.scrollIntoView({ behavior: "smooth", block: "start" });
  else {
    // Hash routers ("#/settings") still observe hashchange.
    try { location.hash = id; } catch {}
  }
}, true);
