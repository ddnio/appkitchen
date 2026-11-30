// atoms-host.js — the parent-page side of the `atoms-db` postMessage bridge.
// Served at /atoms-host.js. One copy for every host page (published apps, the Studio preview).
//
//   const host = AtomsHost.attach(iframe, { appID: "live_abc", headers: { "X-Owner": owner } });
//   iframe.src = docURL;            // attach before the document loads
//   host.revoke();                  // on unmount / project switch
//
// The capability is bound to the iframe and its first document token. A subsequent load
// aborts in-flight requests without resetting that token. Call revoke() before re-attaching.
(() => {
  "use strict";
  const operations = {
    list: "GET", get: "GET", query: "POST", count: "POST",
    add: "POST", update: "PATCH", remove: "DELETE", batch: "POST"
  };
  const collectionPattern = /^[a-z][a-z0-9_]{0,31}$/;
  const appPattern = /^[A-Za-z0-9_-]{1,80}$/;

  function validRecordID(rid) {
    return typeof rid === "string" && rid !== "" && !/^(?:\.|\.\.)$|[\/\\]/.test(rid);
  }

  function attach(frame, options) {
    const appID = options && options.appID;
    if (!(frame instanceof HTMLIFrameElement)) throw new Error("AtomsHost.attach: 需要 iframe 元素");
    if (typeof appID !== "string" || !appPattern.test(appID)) throw new Error("AtomsHost.attach: appID 不合法");
    const headers = Object.assign({}, options.headers || {});
    const base = options.base || "";
    let generation = 0;
    let controller = new AbortController();
    let revoked = false;
    // The first bridge token stays bound for the lifetime of this attachment.
    let currentDoc = null;
    let loads = 0;

    function nextDocument() {
      generation++;
      controller.abort();
      controller = new AbortController();
    }

    async function serve(msg, source, gen, signal) {
      const reply = { ch: "atoms-db", id: msg.id };
      try {
        const method = Object.hasOwn(operations, msg.op) ? operations[msg.op] : undefined;
        const isBatch = msg.op === "batch";
        const isQuery = msg.op === "query" || msg.op === "count";
        const usesID = msg.op === "get" || method === "PATCH" || method === "DELETE";
        const collection = typeof msg.coll === "string" && collectionPattern.test(msg.coll);
        if (!method || (isBatch ? !Array.isArray(msg.ops) : !collection) || (usesID && !validRecordID(msg.rid))) {
          throw new Error("db: 请求参数不合法");
        }
        let url = base + "/api/db/" + encodeURIComponent(appID) + "/" + (isBatch ? "_batch" : encodeURIComponent(msg.coll));
        if (usesID) url += "/" + encodeURIComponent(msg.rid);
        if (isQuery) url += "/_query";
        const init = { method, signal, headers: Object.assign({}, headers), credentials: "same-origin" };
        if (method === "POST" || method === "PATCH") {
          init.headers["Content-Type"] = "application/json";
          init.body = JSON.stringify(isBatch ? { ops: msg.ops } : isQuery ? msg.options : msg.data);
        }
        const response = await fetch(url, init);
        const body = await response.json();
        if (msg.op === "get" && response.status === 404) {
          reply.ok = true;
          reply.data = null;
        } else if (!response.ok) {
          reply.ok = false;
          reply.error = body.error || "db: HTTP " + response.status;
          reply.code = body.code;
          reply.op_index = body.op_index;
        } else {
          reply.ok = true;
          switch (msg.op) {
            case "batch": reply.data = body.results; break;
            case "list":
            case "query": reply.data = body.items; break;
            case "count": reply.data = body.total; break;
            case "remove": reply.data = true; break;
            default: reply.data = body.item;
          }
        }
      } catch (error) {
        reply.ok = false;
        reply.error = error && error.message ? error.message : String(error);
      }
      // Answer only the document that asked, and only while the capability is live.
      if (revoked || gen !== generation || signal.aborted || source !== frame.contentWindow) return;
      source.postMessage(reply, "*");
    }

    function onMessage(event) {
      if (revoked || event.source === null || event.source !== frame.contentWindow) return;
      const msg = event.data;
      if (!msg || msg.ch !== "atoms-db") return;
      if (currentDoc === null && typeof msg.doc === "string") currentDoc = msg.doc;
      if (currentDoc !== null && msg.doc !== currentDoc) return;
      void serve(msg, event.source, generation, controller.signal);
    }

    function onLoad() {
      if (++loads > 1) nextDocument();
    }

    function revoke() {
      if (revoked) return;
      revoked = true;
      controller.abort();
      removeEventListener("message", onMessage);
      removeEventListener("pagehide", revoke);
      frame.removeEventListener("load", onLoad);
    }

    addEventListener("message", onMessage);
    addEventListener("pagehide", revoke);
    frame.addEventListener("load", onLoad);
    return { revoke, get revoked() { return revoked; } };
  }

  window.AtomsHost = Object.freeze({ attach });
})();
