#!/usr/bin/env node
// Spawns tailwind-sidecar.mjs, sends two compile requests (cold + warm) plus protocol edge
// cases, and asserts the expected utilities are generated. Exit code 0 = pass.

import { spawn } from "node:child_process";
import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { createInterface } from "node:readline";
import { fileURLToPath } from "node:url";
import assert from "node:assert/strict";

const ROOT = dirname(fileURLToPath(import.meta.url));
const spawnedAt = performance.now();
const child = spawn(process.execPath, [join(ROOT, "tailwind-sidecar.mjs")], { stdio: ["pipe", "pipe", "inherit"] });

const waiting = new Map();
createInterface({ input: child.stdout }).on("line", line => {
  const msg = JSON.parse(line);
  const key = msg.id ?? "null";
  const resolve = waiting.get(key);
  assert.ok(resolve, `unexpected response: ${line.slice(0, 200)}`);
  waiting.delete(key);
  resolve(msg);
});

function request(payload, raw) {
  const key = payload?.id ?? "null";
  return new Promise(resolve => {
    waiting.set(key, resolve);
    child.stdin.write((raw ?? JSON.stringify(payload)) + "\n");
  });
}

function hasRule(css, selector) {
  return css.includes(`${selector} {`) || css.includes(`${selector}{`);
}

const fixture = name => readFileSync(join(ROOT, "fixture", "src", name), "utf8");

const app1 = `export function App() {
  return <main className="flex min-h-screen items-center gap-4 p-6">
    <div className="rounded-xl bg-emerald-600 px-4 py-2 text-white shadow-md hover:bg-emerald-700 md:grid-cols-3">Hi</div>
    <span className="decoration-fuchsia-950">only-in-request-1</span>
  </main>;
}`;

try {
  const t0 = performance.now();
  const cold = await request({ id: 1, files: [{ path: "src/App.tsx", content: app1 }] });
  const coldWall = Math.round(performance.now() - t0);
  assert.equal(cold.error, undefined, cold.error);
  for (const sel of [".flex", ".rounded-xl", ".bg-emerald-600", ".min-h-screen", ".gap-4", ".shadow-md"]) {
    assert.ok(hasRule(cold.css, sel), `missing ${sel} in cold build`);
  }
  assert.ok(cold.css.includes(".hover\\:bg-emerald-700"), "missing hover variant");
  assert.ok(cold.css.includes(".md\\:grid-cols-3"), "missing md variant");
  // Kit classes are always present even when the request does not mention them.
  for (const sel of [".bg-primary", ".text-muted-foreground", ".animate-pop-in", ".tabular-nums"]) {
    assert.ok(hasRule(cold.css, sel), `missing kit class ${sel}`);
  }
  assert.ok(cold.css.includes("--color-emerald-600"), "theme variable not emitted");
  assert.ok(cold.css.includes("--atoms-primary"), "base.css tokens missing");

  const t1 = performance.now();
  const warm = await request({
    id: 2,
    files: [
      { path: "src/App.tsx", content: fixture("App.tsx") },
      { path: "src/components/TaskBoard.tsx", content: fixture("components/TaskBoard.tsx") },
      { path: "src/extra.tsx", content: `<div className="grid grid-cols-[1fr_2fr] bg-rose-500/20 dark:bg-zinc-900" />` },
    ],
    extraCss: ".brand-title { @apply text-2xl font-bold tracking-tight; }",
  });
  const warmWall = Math.round(performance.now() - t1);
  assert.equal(warm.error, undefined, warm.error);
  assert.ok(hasRule(warm.css, ".grid-cols-\\[1fr_2fr\\]"), "missing arbitrary value class");
  assert.ok(warm.css.includes(".bg-rose-500\\/20"), "missing opacity modifier class");
  assert.ok(warm.css.includes(".dark\\:bg-zinc-900"), "missing dark variant");
  assert.ok(warm.css.includes(".brand-title"), "extraCss not compiled");
  assert.ok(hasRule(cold.css, ".decoration-fuchsia-950"), "missing decoration class");
  assert.ok(!warm.css.includes(".decoration-fuchsia-950"), "candidates leaked from the previous request");

  const minified = await request({ id: 3, files: [{ path: "a.html", content: '<p class="text-sm underline">x</p>' }], minify: true });
  assert.equal(minified.error, undefined, minified.error);
  assert.ok(minified.css.includes(".underline{"), "minified output not minified");

  const bad = await request(null, "{not json");
  assert.equal(bad.id, null);
  assert.match(bad.error, /invalid JSON/);

  const wrong = await request({ id: 4, files: "nope" });
  assert.match(wrong.error, /files must be an array/);

  const badCss = await request({ id: 5, files: [], extraCss: ".x { @apply not-a-real-utility; }" });
  assert.ok(badCss.error, "invalid @apply should return an error");

  // Still alive after errors.
  const after = await request({ id: 6, files: [{ path: "b.tsx", content: '<b className="italic" />' }] });
  assert.ok(hasRule(after.css, ".italic"));

  child.stdin.end();
  const code = await new Promise(resolve => child.on("exit", resolve));
  assert.equal(code, 0, "sidecar should exit 0 on EOF");

  const kb = n => `${(n / 1024).toFixed(1)} KiB`;
  console.log(`cold: ${cold.ms}ms compile, ${coldWall}ms round-trip (process spawned ${Math.round(t0 - spawnedAt)}ms earlier), ${kb(cold.css.length)}`);
  console.log(`warm: ${warm.ms}ms compile, ${warmWall}ms round-trip, ${kb(warm.css.length)}`);
  console.log(`minified: ${minified.ms}ms, ${kb(minified.css.length)}`);
  console.log("PASS: tailwind sidecar");
} catch (error) {
  child.kill();
  console.error("FAIL:", error.message);
  process.exit(1);
}
