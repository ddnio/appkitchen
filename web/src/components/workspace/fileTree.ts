export type FileDiffStatus = "added" | "modified" | "deleted" | "unchanged";

export interface FileDiffSummary {
  path: string;
  status: FileDiffStatus;
  oldContent: string;
  newContent: string;
  lineCount: number;
}

export interface FileTreeNode {
  kind: "dir" | "file";
  name: string;
  path: string;
  depth: number;
  lineCount?: number;
  diffStatus?: FileDiffStatus;
  children?: FileTreeNode[];
}

export function normalizeFilePath(path: string): string {
  return path
    .trim()
    .replace(/\\/g, "/")
    .replace(/^(\.\/)+/, "")
    .replace(/^\/+/, "");
}

export function countLines(content: string): number {
  if (!content) return 0;
  return content.replace(/\r\n?/g, "\n").split("\n").length;
}

/**
 * Returns true when a version represents a multi-file workspace:
 * either >= 2 files, or any non-index.html path (e.g. src/App.tsx).
 * Absent, empty, or sole `index.html` stays in clean single-file mode.
 */
export function isMultiFileProject(files?: Record<string, string> | null): boolean {
  if (!files || typeof files !== "object") return false;
  const keys = Object.keys(files)
    .map(normalizeFilePath)
    .filter(Boolean);
  if (keys.length === 0) return false;
  if (keys.length === 1 && keys[0] === "index.html") return false;
  return true;
}

/**
 * Normalizes version files into a clean path -> content map.
 * Falls back gracefully to `{ "index.html": version.code }` when `files` is absent/empty.
 */
export function getNormalizedFiles(
  version?: { code?: string; files?: Record<string, string> | null } | null
): Record<string, string> {
  const out: Record<string, string> = {};
  if (version?.files && typeof version.files === "object") {
    for (const [rawPath, content] of Object.entries(version.files)) {
      const path = normalizeFilePath(rawPath);
      if (path && typeof content === "string") {
        out[path] = content;
      }
    }
  }
  if (Object.keys(out).length === 0 && typeof version?.code === "string" && version.code.length > 0) {
    out["index.html"] = version.code;
  }
  return out;
}

function compareSegments(a: string, b: string): number {
  const lowerCmp = a.toLowerCase().localeCompare(b.toLowerCase());
  if (lowerCmp !== 0) return lowerCmp;
  return a.localeCompare(b);
}

/**
 * Builds a deterministic hierarchical file tree grouped by directory.
 * At each level, folders appear before files, both sorted alphabetically.
 */
export function buildFileTree(
  files: Record<string, string>,
  diffMap?: Record<string, FileDiffSummary>
): FileTreeNode[] {
  interface MutableDir {
    name: string;
    path: string;
    dirs: Map<string, MutableDir>;
    files: Array<{
      name: string;
      path: string;
      lineCount: number;
      diffStatus?: FileDiffStatus;
    }>;
  }

  const root: MutableDir = {
    name: "",
    path: "",
    dirs: new Map(),
    files: [],
  };

  const allPaths = new Set<string>();
  for (const rawPath of Object.keys(files)) {
    const p = normalizeFilePath(rawPath);
    if (p) allPaths.add(p);
  }
  if (diffMap) {
    for (const rawPath of Object.keys(diffMap)) {
      const p = normalizeFilePath(rawPath);
      if (p) allPaths.add(p);
    }
  }

  for (const path of allPaths) {
    const parts = path.split("/").filter(Boolean);
    if (parts.length === 0) continue;

    let cursor = root;
    for (let i = 0; i < parts.length - 1; i++) {
      const seg = parts[i];
      const dirPath = cursor.path ? `${cursor.path}/${seg}` : seg;
      let next = cursor.dirs.get(seg);
      if (!next) {
        next = { name: seg, path: dirPath, dirs: new Map(), files: [] };
        cursor.dirs.set(seg, next);
      }
      cursor = next;
    }

    const fileName = parts[parts.length - 1];
    const diffEntry = diffMap?.[path];
    const content = files[path] ?? diffEntry?.newContent ?? diffEntry?.oldContent ?? "";
    cursor.files.push({
      name: fileName,
      path,
      lineCount: diffEntry ? diffEntry.lineCount : countLines(content),
      diffStatus: diffEntry?.status,
    });
  }

  const toNodes = (dir: MutableDir, depth: number): FileTreeNode[] => {
    const dirNodes: FileTreeNode[] = Array.from(dir.dirs.values())
      .sort((a, b) => compareSegments(a.name, b.name))
      .map((childDir) => ({
        kind: "dir" as const,
        name: childDir.name,
        path: childDir.path,
        depth,
        children: toNodes(childDir, depth + 1),
      }));

    const fileNodes: FileTreeNode[] = [...dir.files]
      .sort((a, b) => compareSegments(a.name, b.name))
      .map((f) => ({
        kind: "file" as const,
        name: f.name,
        path: f.path,
        depth,
        lineCount: f.lineCount,
        diffStatus: f.diffStatus,
      }));

    return [...dirNodes, ...fileNodes];
  };

  return toNodes(root, 0);
}

/**
 * Returns all file paths in the exact visual tree traversal order.
 */
export function flattenTreeFiles(nodes: FileTreeNode[]): string[] {
  const out: string[] = [];
  const walk = (list: FileTreeNode[]) => {
    for (const node of list) {
      if (node.kind === "file") {
        out.push(node.path);
      } else if (node.children) {
        walk(node.children);
      }
    }
  };
  walk(nodes);
  return out;
}

/**
 * Collects all directory paths in a tree (useful for default-expanded folder state).
 */
export function collectDirPaths(nodes: FileTreeNode[]): string[] {
  const out: string[] = [];
  const walk = (list: FileTreeNode[]) => {
    for (const node of list) {
      if (node.kind === "dir") {
        out.push(node.path);
        if (node.children) walk(node.children);
      }
    }
  };
  walk(nodes);
  return out;
}

/**
 * Picks the default active file: prefers `src/App.tsx` if present,
 * otherwise returns the first sorted file in tree order.
 */
export function pickDefaultFile(filesOrPaths: Record<string, string> | string[]): string {
  const fileMap: Record<string, string> = Array.isArray(filesOrPaths)
    ? Object.fromEntries(filesOrPaths.map((p) => [normalizeFilePath(p), ""]))
    : Object.fromEntries(
        Object.entries(filesOrPaths).map(([k, v]) => [normalizeFilePath(k), v])
      );

  if (Object.prototype.hasOwnProperty.call(fileMap, "src/App.tsx")) {
    return "src/App.tsx";
  }
  const sorted = flattenTreeFiles(buildFileTree(fileMap));
  return sorted[0] ?? "";
}

/**
 * Computes per-file diff status (`added` / `modified` / `deleted` / `unchanged`)
 * across two normalized file maps.
 */
export function computeFileDiffMap(
  prevFiles: Record<string, string>,
  nextFiles: Record<string, string>
): Record<string, FileDiffSummary> {
  const normPrev: Record<string, string> = {};
  for (const [k, v] of Object.entries(prevFiles)) {
    const p = normalizeFilePath(k);
    if (p) normPrev[p] = v;
  }
  const normNext: Record<string, string> = {};
  for (const [k, v] of Object.entries(nextFiles)) {
    const p = normalizeFilePath(k);
    if (p) normNext[p] = v;
  }

  const allPaths = new Set([...Object.keys(normPrev), ...Object.keys(normNext)]);
  const map: Record<string, FileDiffSummary> = {};

  for (const path of allPaths) {
    const inPrev = Object.prototype.hasOwnProperty.call(normPrev, path);
    const inNext = Object.prototype.hasOwnProperty.call(normNext, path);
    const oldContent = inPrev ? normPrev[path] : "";
    const newContent = inNext ? normNext[path] : "";

    let status: FileDiffStatus;
    if (!inPrev && inNext) {
      status = "added";
    } else if (inPrev && !inNext) {
      status = "deleted";
    } else if (oldContent !== newContent) {
      status = "modified";
    } else {
      status = "unchanged";
    }

    map[path] = {
      path,
      status,
      oldContent,
      newContent,
      lineCount: inNext ? countLines(newContent) : countLines(oldContent),
    };
  }

  return map;
}

/**
 * Picks the best initial file to show when entering Diff mode:
 * keeps `currentFile` if it changed, else prefers `src/App.tsx` if changed,
 * else picks the first changed file in tree order, else falls back to `currentFile`.
 */
export function pickDefaultDiffFile(
  diffMap: Record<string, FileDiffSummary>,
  tree: FileTreeNode[],
  currentFile?: string
): string {
  if (currentFile && diffMap[currentFile] && diffMap[currentFile].status !== "unchanged") {
    return currentFile;
  }
  if (diffMap["src/App.tsx"] && diffMap["src/App.tsx"].status !== "unchanged") {
    return "src/App.tsx";
  }
  const ordered = flattenTreeFiles(tree);
  const firstChanged = ordered.find((p) => diffMap[p]?.status !== "unchanged");
  return firstChanged ?? currentFile ?? ordered[0] ?? "";
}
