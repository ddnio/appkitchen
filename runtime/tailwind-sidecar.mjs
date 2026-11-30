#!/usr/bin/env node
// Long-lived Tailwind v4 compiler for generated apps.
//
// Protocol: newline-delimited JSON over stdin/stdout, one request per line, answered in order.
//   request:  {"id": 1, "files": [{"path": "src/App.tsx", "content": "..."}], "extraCss": "...", "minify": false}
//   response: {"id": 1, "css": "...", "ms": 12}   or   {"id": 1, "error": "..."}
//
// Request files are scanned in memory (nothing is written to disk). The prebuilt kit
// (kit/**/*.tsx|ts) is scanned once at startup and always included, so every class used by
// `@/components/ui` is present. The stylesheet is kit/styles/base.css followed by extraCss.
// Logs go to stderr only; stdout carries protocol lines exclusively. EOF on stdin exits 0.

import { readFileSync, readdirSync } from "node:fs";
import { dirname, extname, join } from "node:path";
import { createInterface } from "node:readline";
import { fileURLToPath } from "node:url";
import { compile, optimize } from "@tailwindcss/node";
import { Scanner } from "@tailwindcss/oxide";

const ROOT = dirname(fileURLToPath(import.meta.url));
const KIT = join(ROOT, "kit");
const STYLES = join(KIT, "styles");
const BASE_CSS = readFileSync(join(STYLES, "base.css"), "utf8");
const MAX_LINE = 16 * 1024 * 1024;

const log = (...args) => process.stderr.write(`[tailwind-sidecar] ${args.join(" ")}\n`);

function listSources(dir) {
  const out = [];
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const path = join(dir, entry.name);
    if (entry.isDirectory()) out.push(...listSources(path));
    else if (/\.(tsx|ts|jsx|js)$/.test(entry.name)) out.push(path);
  }
  return out;
}

function extensionOf(path) {
  return extname(String(path || "")).slice(1) || "tsx";
}

function scan(files) {
  // A fresh scanner per call keeps results independent of earlier requests.
  const scanner = new Scanner({ sources: [] });
  return scanner.scanFiles(files.map(f => ({ content: String(f.content ?? ""), extension: extensionOf(f.path) })));
}

const KIT_CANDIDATES = scan(listSources(KIT).map(path => ({ path, content: readFileSync(path, "utf8") })));

async function buildCss({ files = [], extraCss = "", minify = false }) {
  if (!Array.isArray(files)) throw new Error("files must be an array");
  if (typeof extraCss !== "string") throw new Error("extraCss must be a string");
  const css = extraCss ? `${BASE_CSS}\n${extraCss}` : BASE_CSS;
  // A compiler accumulates candidates across build() calls, so compile per request:
  // output depends only on this request's input.
  const compiler = await compile(css, { base: STYLES, onDependency: () => {} });
  const candidates = new Set(KIT_CANDIDATES);
  for (const c of scan(files)) candidates.add(c);
  const out = compiler.build([...candidates]);
  return minify ? optimize(out, { minify: true }).code : out;
}

function send(message) {
  process.stdout.write(JSON.stringify(message) + "\n");
}

async function handle(line) {
  if (!line.trim()) return;
  let request;
  try {
    request = JSON.parse(line);
  } catch (error) {
    send({ id: null, error: `invalid JSON: ${error.message}` });
    return;
  }
  const id = request && typeof request === "object" ? (request.id ?? null) : null;
  if (!request || typeof request !== "object" || Array.isArray(request)) {
    send({ id, error: "request must be a JSON object" });
    return;
  }
  const started = performance.now();
  try {
    const css = await buildCss(request);
    send({ id, css, ms: Math.round(performance.now() - started) });
  } catch (error) {
    send({ id, error: String(error?.message ?? error) });
  }
}

process.stdout.on("error", error => {
  // The parent went away; nothing left to answer.
  if (error.code === "EPIPE") process.exit(0);
  log("stdout error:", error.message);
  process.exit(1);
});

let queue = Promise.resolve();
const rl = createInterface({ input: process.stdin, crlfDelay: Infinity });
rl.on("line", line => {
  if (line.length > MAX_LINE) {
    queue = queue.then(() => send({ id: null, error: "request too large" }));
    return;
  }
  queue = queue.then(() => handle(line));
});
rl.on("close", () => {
  queue.then(() => process.exit(0));
});

process.on("uncaughtException", error => log("uncaught:", error?.stack ?? error));
process.on("unhandledRejection", error => log("unhandled:", error?.stack ?? error));

// Warm the module/resolver caches so the first real request is fast.
queue = queue.then(async () => {
  const started = performance.now();
  try {
    await buildCss({});
    log(`ready (${KIT_CANDIDATES.length} kit candidates, warmup ${Math.round(performance.now() - started)}ms)`);
  } catch (error) {
    log("warmup failed:", error?.message ?? error);
  }
});
