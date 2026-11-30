import { describe, expect, it } from "vitest";
import { detectLangFromFile } from "../../utils/highlighter";
import { formatCompileMs } from "../../utils/format";
import {
  buildFileTree,
  computeFileDiffMap,
  countLines,
  flattenTreeFiles,
  getNormalizedFiles,
  isMultiFileProject,
  pickDefaultDiffFile,
  pickDefaultFile,
} from "./fileTree";

describe("fileTree grouping, sorting, and fallback", () => {
  it("groups nested directories cleanly and sorts folders before files alphabetically", () => {
    const files: Record<string, string> = {
      "src/main.tsx": "import './index.css';\nimport App from './App';\n",
      "src/App.tsx": "export default function App() {\n  return <main />;\n}",
      "src/components/Board.tsx": "export function Board() {\n  return <div />;\n}\n",
      "src/components/Stats.tsx": "export function Stats() { return null; }",
      "src/lib/db.ts": "export const db = {};",
      "src/index.css": "@import 'tailwindcss';",
      "index.html": "<!doctype html><html><body><div id='root'></div></body></html>",
    };

    const tree = buildFileTree(files);

    // Top level: `src` folder first, then `index.html` file
    expect(tree.map((n) => `${n.kind}:${n.name}`)).toEqual(["dir:src", "file:index.html"]);

    const srcDir = tree[0];
    expect(srcDir.children?.map((n) => `${n.kind}:${n.name}`)).toEqual([
      "dir:components",
      "dir:lib",
      "file:App.tsx",
      "file:index.css",
      "file:main.tsx",
    ]);

    const componentsDir = srcDir.children?.[0];
    expect(componentsDir?.children?.map((n) => n.path)).toEqual([
      "src/components/Board.tsx",
      "src/components/Stats.tsx",
    ]);

    // Line counts preserved accurately
    const appNode = srcDir.children?.find((n) => n.path === "src/App.tsx");
    expect(appNode?.lineCount).toBe(3);
    expect(countLines("")).toBe(0);
    expect(countLines("a\nb\nc")).toBe(3);

    // Flattened traversal order matches tree display order
    expect(flattenTreeFiles(tree)).toEqual([
      "src/components/Board.tsx",
      "src/components/Stats.tsx",
      "src/lib/db.ts",
      "src/App.tsx",
      "src/index.css",
      "src/main.tsx",
      "index.html",
    ]);
  });

  it("picks src/App.tsx by default when present, otherwise first sorted file", () => {
    expect(
      pickDefaultFile({
        "src/main.tsx": "x",
        "src/components/Board.tsx": "y",
        "src/App.tsx": "z",
      })
    ).toBe("src/App.tsx");

    expect(
      pickDefaultFile({
        "src/lib/utils.ts": "a",
        "src/components/Card.tsx": "b",
      })
    ).toBe("src/components/Card.tsx");
  });

  it("falls back gracefully to single-file mode when files is absent, empty, or only index.html", () => {
    expect(isMultiFileProject(undefined)).toBe(false);
    expect(isMultiFileProject(null)).toBe(false);
    expect(isMultiFileProject({})).toBe(false);
    expect(isMultiFileProject({ "index.html": "<html></html>" })).toBe(false);

    // Single non-index.html or >= 2 files activates multi-file tree
    expect(isMultiFileProject({ "src/App.tsx": "export default () => null;" })).toBe(true);
    expect(
      isMultiFileProject({ "index.html": "<html></html>", "src/App.tsx": "export {};" })
    ).toBe(true);

    // getNormalizedFiles falls back to { "index.html": code } when files is absent
    expect(getNormalizedFiles({ code: "<!doctype html><p>hi</p>" })).toEqual({
      "index.html": "<!doctype html><p>hi</p>",
    });
    expect(getNormalizedFiles({ code: "<html>compiled</html>", files: {} })).toEqual({
      "index.html": "<html>compiled</html>",
    });
    expect(getNormalizedFiles(null)).toEqual({});
  });

  it("computes per-file diff statuses (added, modified, deleted, unchanged) and selects changed file", () => {
    const prevFiles = {
      "src/App.tsx": "export function App() { return <h1>v1</h1>; }",
      "src/components/OldPanel.tsx": "export function OldPanel() { return null; }",
      "src/index.css": "@import 'tailwindcss';",
    };
    const nextFiles = {
      "src/App.tsx": "export function App() { return <h1>v2</h1>; }",
      "src/components/NewBoard.tsx": "export function NewBoard() { return <div />; }",
      "src/index.css": "@import 'tailwindcss';",
    };

    const diffMap = computeFileDiffMap(prevFiles, nextFiles);
    expect(diffMap["src/App.tsx"].status).toBe("modified");
    expect(diffMap["src/components/NewBoard.tsx"].status).toBe("added");
    expect(diffMap["src/components/OldPanel.tsx"].status).toBe("deleted");
    expect(diffMap["src/index.css"].status).toBe("unchanged");

    const diffTree = buildFileTree(nextFiles, diffMap);
    const allDiffPaths = flattenTreeFiles(diffTree);
    // Deleted file remains visible in diff tree so users can inspect removals
    expect(allDiffPaths).toContain("src/components/OldPanel.tsx");

    // If currentFile is unchanged, pickDefaultDiffFile jumps to src/App.tsx (changed)
    expect(pickDefaultDiffFile(diffMap, diffTree, "src/index.css")).toBe("src/App.tsx");
    // If currentFile is already changed, keep it selected
    expect(pickDefaultDiffFile(diffMap, diffTree, "src/components/NewBoard.tsx")).toBe(
      "src/components/NewBoard.tsx"
    );
  });
});

describe("detectLangFromFile & formatCompileMs", () => {
  it("detects Shiki language accurately by extension", () => {
    expect(detectLangFromFile("src/App.tsx")).toBe("tsx");
    expect(detectLangFromFile("src/components/Board.jsx")).toBe("tsx");
    expect(detectLangFromFile("src/lib/types.ts")).toBe("typescript");
    expect(detectLangFromFile("src/index.css")).toBe("css");
    expect(detectLangFromFile("package.json")).toBe("json");
    expect(detectLangFromFile("index.html")).toBe("html");
    expect(detectLangFromFile("script.js")).toBe("javascript");
    expect(detectLangFromFile(undefined)).toBe("html");
  });

  it("formats sub-second compile metrics cleanly", () => {
    expect(formatCompileMs(undefined)).toBeNull();
    expect(formatCompileMs({})).toBeNull();
    expect(formatCompileMs({ esbuild_ms: 120, tailwind_ms: 60 })).toEqual({
      label: "编译 180ms",
      detail: "esbuild 120ms · Tailwind 60ms",
      totalMs: 180,
    });
  });
});
