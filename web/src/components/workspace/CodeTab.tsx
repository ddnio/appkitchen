import { useEffect, useMemo, useState } from "react";
import {
  Check,
  ChevronDown,
  ChevronRight,
  Code2,
  Copy,
  Download,
  FileCode2,
  FileDiff,
  FileText,
  Folder,
  FolderOpen,
  Loader2,
  PanelLeftClose,
  PanelLeftOpen,
  WrapText,
  Zap,
} from "lucide-react";
import { resolveExportableHtmlResult } from "../../api/client";
import type { ProjectEngine, Version } from "../../types";
import { computeLineDiff } from "../../utils/diff";
import { formatBytes, formatCompileMs } from "../../utils/format";
import { detectLangFromFile, highlightCodeToHtml } from "../../utils/highlighter";
import { useToast } from "../Toast";
import {
  buildFileTree,
  collectDirPaths,
  computeFileDiffMap,
  getNormalizedFiles,
  isMultiFileProject,
  pickDefaultDiffFile,
  pickDefaultFile,
  type FileDiffStatus,
  type FileTreeNode,
} from "./fileTree";

interface CodeTabProps {
  projectId: string;
  projectName: string;
  projectEngine?: ProjectEngine;
  version: Version | null;
  prevVersion: Version | null;
  loading: boolean;
  loadingPrev: boolean;
  openDiffNonce?: number;
}

function FileIcon({ fileName, active }: { fileName: string; active: boolean }) {
  const lower = fileName.toLowerCase();
  const isCode =
    lower.endsWith(".tsx") ||
    lower.endsWith(".ts") ||
    lower.endsWith(".jsx") ||
    lower.endsWith(".js") ||
    lower.endsWith(".html") ||
    lower.endsWith(".css");
  const colorClass = active
    ? "text-[var(--color-accent-text)]"
    : lower.endsWith(".tsx") || lower.endsWith(".ts")
      ? "text-sky-400/85"
      : lower.endsWith(".css")
        ? "text-violet-400/85"
        : lower.endsWith(".json")
          ? "text-amber-400/85"
          : "text-[var(--color-text-muted)]";

  if (isCode) {
    return <FileCode2 className={`h-3.5 w-3.5 shrink-0 ${colorClass}`} aria-hidden="true" />;
  }
  return <FileText className={`h-3.5 w-3.5 shrink-0 ${colorClass}`} aria-hidden="true" />;
}

function DiffStatusBadge({ status }: { status?: FileDiffStatus }) {
  if (!status || status === "unchanged") return null;
  if (status === "added") {
    return (
      <span
        className="shrink-0 rounded bg-emerald-500/15 px-1 font-mono text-[10px] font-semibold text-emerald-300"
        title="新增文件"
      >
        +
      </span>
    );
  }
  if (status === "deleted") {
    return (
      <span
        className="shrink-0 rounded bg-rose-500/15 px-1 font-mono text-[10px] font-semibold text-rose-300"
        title="已删除文件"
      >
        -
      </span>
    );
  }
  return (
    <span
      className="shrink-0 rounded bg-amber-500/15 px-1 font-mono text-[10px] font-semibold text-amber-300"
      title="已修改文件"
    >
      ~
    </span>
  );
}

function FileTreeList({
  nodes,
  activeFile,
  collapsedDirs,
  onToggleDir,
  onSelectFile,
  showDiffBadges,
  onlyChangedFiles,
}: {
  nodes: FileTreeNode[];
  activeFile: string;
  collapsedDirs: Set<string>;
  onToggleDir: (dirPath: string) => void;
  onSelectFile: (path: string) => void;
  showDiffBadges: boolean;
  onlyChangedFiles: boolean;
}) {
  const hasVisibleDescendant = (node: FileTreeNode): boolean => {
    if (node.kind === "file") {
      if (!onlyChangedFiles) return true;
      return Boolean(node.diffStatus && node.diffStatus !== "unchanged");
    }
    return Boolean(node.children?.some(hasVisibleDescendant));
  };

  return (
    <>
      {nodes.map((node) => {
        if (!hasVisibleDescendant(node)) return null;

        if (node.kind === "dir") {
          const isCollapsed = collapsedDirs.has(node.path);
          return (
            <div key={`dir:${node.path}`}>
              <button
                type="button"
                onClick={() => onToggleDir(node.path)}
                aria-expanded={!isCollapsed}
                style={{ paddingLeft: `${8 + node.depth * 12}px` }}
                className="flex w-full items-center gap-1.5 rounded-md py-1 pr-2 text-left text-[11.5px] font-medium text-[var(--color-text-secondary)] transition-colors hover:bg-white/[0.04] hover:text-[var(--color-text-primary)] focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-[var(--color-accent)]"
              >
                {isCollapsed ? (
                  <ChevronRight className="h-3 w-3 shrink-0 text-[var(--color-text-muted)]" aria-hidden="true" />
                ) : (
                  <ChevronDown className="h-3 w-3 shrink-0 text-[var(--color-text-muted)]" aria-hidden="true" />
                )}
                {isCollapsed ? (
                  <Folder className="h-3.5 w-3.5 shrink-0 text-[var(--color-text-muted)]" aria-hidden="true" />
                ) : (
                  <FolderOpen className="h-3.5 w-3.5 shrink-0 text-[var(--color-text-secondary)]" aria-hidden="true" />
                )}
                <span translate="no" className="truncate font-mono">
                  {node.name}
                </span>
              </button>
              {!isCollapsed && node.children && (
                <FileTreeList
                  nodes={node.children}
                  activeFile={activeFile}
                  collapsedDirs={collapsedDirs}
                  onToggleDir={onToggleDir}
                  onSelectFile={onSelectFile}
                  showDiffBadges={showDiffBadges}
                  onlyChangedFiles={onlyChangedFiles}
                />
              )}
            </div>
          );
        }

        const isActive = node.path === activeFile;
        const isDeleted = showDiffBadges && node.diffStatus === "deleted";

        return (
          <button
            key={`file:${node.path}`}
            type="button"
            onClick={() => onSelectFile(node.path)}
            title={node.path}
            style={{ paddingLeft: `${20 + node.depth * 12}px` }}
            className={`group flex w-full items-center justify-between gap-1.5 rounded-md py-1 pr-2 text-left text-[11.5px] transition-colors focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-[var(--color-accent)] ${
              isActive
                ? "bg-[var(--color-accent-soft)] text-[var(--color-accent-text)]"
                : "text-[var(--color-text-secondary)] hover:bg-white/[0.04] hover:text-[var(--color-text-primary)]"
            }`}
          >
            <span className="flex min-w-0 items-center gap-1.5">
              <FileIcon fileName={node.name} active={isActive} />
              <span
                translate="no"
                className={`truncate font-mono ${isDeleted ? "line-through opacity-70" : ""}`}
              >
                {node.name}
              </span>
            </span>

            <span className="flex shrink-0 items-center gap-1">
              {showDiffBadges && <DiffStatusBadge status={node.diffStatus} />}
              {typeof node.lineCount === "number" && (
                <span className="font-mono text-[10px] tabular-nums text-[var(--color-text-muted)]">
                  {node.lineCount}
                </span>
              )}
            </span>
          </button>
        );
      })}
    </>
  );
}

export function CodeTab({
  projectId,
  projectName,
  projectEngine,
  version,
  prevVersion,
  loading,
  loadingPrev,
  openDiffNonce = 0,
}: CodeTabProps) {
  const { notify } = useToast();
  const [mode, setMode] = useState<"source" | "diff">("source");
  const [wrap, setWrap] = useState(false);
  const [onlyChanges, setOnlyChanges] = useState(false);
  const [onlyChangedTreeFiles, setOnlyChangedTreeFiles] = useState(false);
  const [copied, setCopied] = useState(false);
  const [exporting, setExporting] = useState(false);
  const [highlightedHtml, setHighlightedHtml] = useState<string>("");
  const [activeFile, setActiveFile] = useState<string>("");
  const [sidebarOpen, setSidebarOpen] = useState(true);
  const [collapsedDirs, setCollapsedDirs] = useState<Set<string>>(() => new Set());

  const canDiff = Boolean(version && (version.parent_n > 0 || version.n > 1));

  // Switch into diff mode when requested externally (e.g., from VersionsTab)
  useEffect(() => {
    if (openDiffNonce > 0 && canDiff) {
      setMode("diff");
    }
  }, [openDiffNonce, canDiff]);

  useEffect(() => {
    if (!canDiff && mode === "diff") {
      setMode("source");
    }
  }, [canDiff, mode]);

  const versionFiles = useMemo(() => getNormalizedFiles(version), [version]);
  const prevVersionFiles = useMemo(() => getNormalizedFiles(prevVersion), [prevVersion]);

  const isMultiFile = useMemo(() => {
    if (isMultiFileProject(version?.files)) return true;
    if (mode === "diff" && isMultiFileProject(prevVersion?.files)) return true;
    return false;
  }, [version?.files, prevVersion?.files, mode]);

  const diffMap = useMemo(() => {
    if (mode !== "diff" || !version) return undefined;
    return computeFileDiffMap(prevVersionFiles, versionFiles);
  }, [mode, version, prevVersionFiles, versionFiles]);

  const fileTree = useMemo(
    () => buildFileTree(versionFiles, diffMap),
    [versionFiles, diffMap]
  );

  const changedFileCount = useMemo(() => {
    if (!diffMap) return 0;
    return Object.values(diffMap).filter((d) => d.status !== "unchanged").length;
  }, [diffMap]);

  // Keep collapsedDirs clean when version changes
  useEffect(() => {
    const validDirs = new Set(collectDirPaths(fileTree));
    setCollapsedDirs((prev) => {
      let changed = false;
      const next = new Set<string>();
      for (const d of prev) {
        if (validDirs.has(d)) {
          next.add(d);
        } else {
          changed = true;
        }
      }
      return changed ? next : prev;
    });
  }, [fileTree]);

  // Keep activeFile synchronized across version / mode changes
  useEffect(() => {
    if (!version) {
      setActiveFile("");
      return;
    }
    if (!isMultiFile) {
      setActiveFile("index.html");
      return;
    }

    if (mode === "diff" && diffMap) {
      setActiveFile((prev) => pickDefaultDiffFile(diffMap, fileTree, prev));
      return;
    }

    setActiveFile((prev) => {
      if (prev && Object.prototype.hasOwnProperty.call(versionFiles, prev)) {
        return prev;
      }
      return pickDefaultFile(versionFiles);
    });
  }, [version, isMultiFile, mode, diffMap, fileTree, versionFiles]);

  const resolvedFile = isMultiFile
    ? activeFile || pickDefaultFile(versionFiles) || "index.html"
    : "index.html";

  const activeContent = useMemo(() => {
    if (!version) return "";
    if (!isMultiFile) return version.code ?? "";
    if (Object.prototype.hasOwnProperty.call(versionFiles, resolvedFile)) {
      return versionFiles[resolvedFile];
    }
    return "";
  }, [version, isMultiFile, versionFiles, resolvedFile]);

  const activeLang = useMemo(() => detectLangFromFile(resolvedFile), [resolvedFile]);

  const lines = useMemo(() => {
    if (!activeContent) return [];
    return activeContent.replace(/\r\n?/g, "\n").split("\n");
  }, [activeContent]);

  const byteSize = useMemo(() => {
    if (!activeContent) return 0;
    return new Blob([activeContent]).size;
  }, [activeContent]);

  const compileInfo = useMemo(() => formatCompileMs(version?.compile_ms), [version?.compile_ms]);

  // Lazy-load Shiki syntax highlighting for active file using detected language
  useEffect(() => {
    if (mode !== "source" || !activeContent) {
      setHighlightedHtml("");
      return;
    }
    let cancelled = false;
    void highlightCodeToHtml(activeContent, activeLang)
      .then((html) => {
        if (!cancelled) setHighlightedHtml(html);
      })
      .catch(() => {
        if (!cancelled) setHighlightedHtml("");
      });
    return () => {
      cancelled = true;
    };
  }, [mode, activeContent, activeLang]);

  const diffResult = useMemo(() => {
    if (mode !== "diff" || !version) return null;
    if (isMultiFile && diffMap) {
      const entry = diffMap[resolvedFile];
      if (!entry) return computeLineDiff("", "");
      return computeLineDiff(entry.oldContent, entry.newContent);
    }
    return computeLineDiff(prevVersion?.code ?? "", version.code);
  }, [mode, version, isMultiFile, diffMap, resolvedFile, prevVersion?.code]);

  const visibleDiffLines = useMemo(() => {
    if (!diffResult) return [];
    if (!onlyChanges) return diffResult.lines;
    const keep = new Set<number>();
    diffResult.lines.forEach((line, idx) => {
      if (line.type !== "equal") {
        for (
          let k = Math.max(0, idx - 3);
          k <= Math.min(diffResult.lines.length - 1, idx + 3);
          k++
        ) {
          keep.add(k);
        }
      }
    });
    return diffResult.lines.filter((_, idx) => keep.has(idx));
  }, [diffResult, onlyChanges]);

  async function handleCopy() {
    const textToCopy = isMultiFile ? activeContent : version?.code ?? "";
    if (!textToCopy) return;
    try {
      await navigator.clipboard.writeText(textToCopy);
      setCopied(true);
      notify(isMultiFile ? `已复制 ${resolvedFile}` : "代码已复制", "success");
      window.setTimeout(() => setCopied(false), 1800);
    } catch {
      notify("复制失败", "error");
    }
  }

  function handleDownloadActiveFile() {
    if (!isMultiFile || !activeContent) return;
    const fileName = resolvedFile.split("/").pop() || "code.txt";
    const blob = new Blob([activeContent], { type: "text/plain;charset=utf-8" });
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = fileName;
    a.click();
    URL.revokeObjectURL(url);
    notify(`已下载 ${fileName}`, "success");
  }

  const canExportHtml = Boolean(version && (version.code || projectId));

  async function handleExportHtml() {
    if (!version || exporting) return;
    if (!version.code && !projectId) return;

    const reqVersionN = version.n;
    const reqProjectName = projectName;
    setExporting(true);
    try {
      const exportResult = await resolveExportableHtmlResult({
        projectId,
        versionN: reqVersionN,
        engine: projectEngine,
        cachedCode: version.code,
        hasCachedCodeEntry: true,
      });
      if (!exportResult.html.trim()) {
        notify("当前版本暂无可导出代码", "error");
        return;
      }
      const blob = new Blob([exportResult.html], { type: "text/html;charset=utf-8" });
      const url = URL.createObjectURL(blob);
      const a = document.createElement("a");
      const safeName = (reqProjectName || "appkitchen-app").replace(/[^\w\u4e00-\u9fa5-]+/g, "_");
      const fileName = `${safeName}-v${reqVersionN}.html`;
      a.href = url;
      a.download = fileName;
      a.click();
      URL.revokeObjectURL(url);
      if (exportResult.mode === "raw_source") {
        notify(
          `离线导出失败（${exportResult.exportError || "服务异常"}），已下载源码 ${fileName}`,
          "info"
        );
      } else {
        notify(`已导出 ${fileName}`, "success");
      }
    } catch (err) {
      notify(err instanceof Error ? err.message : "导出 HTML 失败", "error");
    } finally {
      setExporting(false);
    }
  }

  function toggleDir(dirPath: string) {
    setCollapsedDirs((prev) => {
      const next = new Set(prev);
      if (next.has(dirPath)) {
        next.delete(dirPath);
      } else {
        next.add(dirPath);
      }
      return next;
    });
  }

  const totalFileCount = Object.keys(versionFiles).length;

  return (
    <div className="flex h-full flex-col bg-[var(--color-surface-0)] p-2.5">
      <div className="flex min-h-0 flex-1 flex-col overflow-hidden rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-code-bg)] shadow-2xl">
        {loading && !version ? (
          <div className="flex h-full items-center justify-center">
            <div className="flex items-center gap-2 text-xs text-[var(--color-text-secondary)]">
              <Loader2 className="h-4 w-4 animate-spin text-[var(--color-accent-text)]" aria-hidden="true" />
              加载源码中…
            </div>
          </div>
        ) : !version ? (
          <div className="flex h-full flex-col items-center justify-center px-6 text-center">
            <Code2 className="h-8 w-8 text-[var(--color-text-muted)]" aria-hidden="true" />
            <p className="mt-3 text-sm font-medium text-[var(--color-text-primary)]">暂无源码</p>
            <p className="mt-1 text-xs text-[var(--color-text-muted)]">
              构建完成后可查看语法高亮源码与版本差异
            </p>
          </div>
        ) : (
          <>
            {/* Dark Toolbar */}
            <div className="flex shrink-0 flex-wrap items-center justify-between gap-2 border-b border-[var(--color-border-subtle)] bg-[var(--color-surface-0)] px-3 py-2">
              <div className="flex min-w-0 items-center gap-2">
                {isMultiFile && (
                  <button
                    type="button"
                    onClick={() => setSidebarOpen((p) => !p)}
                    aria-label={sidebarOpen ? "收起文件树" : "展开文件树"}
                    title={sidebarOpen ? "收起文件树" : "展开文件树"}
                    className="inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-lg border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)] text-[var(--color-text-secondary)] transition-colors hover:bg-[var(--color-surface-2)] hover:text-[var(--color-text-primary)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)]"
                  >
                    {sidebarOpen ? (
                      <PanelLeftClose className="h-3.5 w-3.5" aria-hidden="true" />
                    ) : (
                      <PanelLeftOpen className="h-3.5 w-3.5" aria-hidden="true" />
                    )}
                  </button>
                )}

                <div className="flex shrink-0 items-center gap-0.5 rounded-lg border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)] p-0.5">
                  <button
                    type="button"
                    onClick={() => setMode("source")}
                    className={`inline-flex items-center gap-1 rounded-md px-2.5 py-1 text-xs font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)] ${
                      mode === "source"
                        ? "bg-[var(--color-accent-soft)] text-[var(--color-accent-text)]"
                        : "text-[var(--color-text-secondary)] hover:text-[var(--color-text-primary)]"
                    }`}
                  >
                    <Code2 className="h-3.5 w-3.5" aria-hidden="true" />
                    源码
                  </button>
                  <button
                    type="button"
                    disabled={!canDiff}
                    onClick={() => setMode("diff")}
                    title={canDiff ? "与上一版本对比" : "首个版本暂无对比"}
                    className={`inline-flex items-center gap-1 rounded-md px-2.5 py-1 text-xs font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)] disabled:cursor-not-allowed disabled:opacity-35 ${
                      mode === "diff"
                        ? "bg-[var(--color-accent-soft)] text-[var(--color-accent-text)]"
                        : "text-[var(--color-text-secondary)] hover:text-[var(--color-text-primary)]"
                    }`}
                  >
                    <FileDiff className="h-3.5 w-3.5" aria-hidden="true" />
                    对比 v{version.parent_n || Math.max(1, version.n - 1)}
                  </button>
                </div>

                <span
                  translate="no"
                  className="hidden truncate font-mono text-[11px] tabular-nums text-[var(--color-text-muted)] sm:inline"
                  title={resolvedFile}
                >
                  {resolvedFile} · {lines.length} 行 · {formatBytes(byteSize)}
                </span>

                {compileInfo && (
                  <span
                    title={compileInfo.detail}
                    className="hidden shrink-0 items-center gap-1 rounded-full border border-emerald-500/20 bg-emerald-500/10 px-2 py-0.5 font-mono text-[10px] tabular-nums text-emerald-300 lg:inline-flex"
                  >
                    <Zap className="h-2.5 w-2.5" aria-hidden="true" />
                    {compileInfo.label}
                  </span>
                )}

                {mode === "diff" && diffResult && (
                  <div className="flex shrink-0 items-center gap-1.5 font-mono text-[11px] tabular-nums">
                    <span className="rounded bg-emerald-500/15 px-1.5 py-0.5 font-medium text-emerald-300">
                      +{diffResult.added}
                    </span>
                    <span className="rounded bg-rose-500/15 px-1.5 py-0.5 font-medium text-rose-300">
                      -{diffResult.removed}
                    </span>
                    <button
                      type="button"
                      onClick={() => setOnlyChanges((p) => !p)}
                      className={`rounded-md border px-2 py-0.5 font-sans text-[11px] transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)] ${
                        onlyChanges
                          ? "border-[var(--color-accent-border)] bg-[var(--color-accent-soft)] text-[var(--color-accent-text)]"
                          : "border-[var(--color-border-subtle)] text-[var(--color-text-secondary)] hover:bg-[var(--color-surface-3)]"
                      }`}
                    >
                      {onlyChanges ? "仅看变更" : "完整上下文"}
                    </button>
                  </div>
                )}
              </div>

              <div className="flex shrink-0 items-center gap-1.5">
                <button
                  type="button"
                  onClick={() => setWrap((p) => !p)}
                  aria-pressed={wrap}
                  className={`inline-flex items-center gap-1 rounded-lg border px-2 py-1 text-xs transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)] ${
                    wrap
                      ? "border-[var(--color-accent-border)] bg-[var(--color-accent-soft)] text-[var(--color-accent-text)]"
                      : "border-[var(--color-border-subtle)] bg-[var(--color-surface-2)] text-[var(--color-text-secondary)] hover:bg-[var(--color-surface-3)] hover:text-[var(--color-text-primary)]"
                  }`}
                  title="切换自动换行"
                >
                  <WrapText className="h-3.5 w-3.5" aria-hidden="true" />
                  <span className="hidden sm:inline">换行</span>
                </button>

                <button
                  type="button"
                  onClick={() => void handleCopy()}
                  disabled={!activeContent && isMultiFile}
                  title={isMultiFile ? `复制当前文件 (${resolvedFile})` : "复制源码"}
                  className="inline-flex items-center gap-1 rounded-lg border border-[var(--color-border-subtle)] bg-[var(--color-surface-2)] px-2.5 py-1 text-xs font-medium text-[var(--color-text-primary)] transition-colors hover:bg-[var(--color-surface-3)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)] disabled:opacity-40"
                >
                  {copied ? (
                    <>
                      <Check className="h-3.5 w-3.5 text-emerald-400" aria-hidden="true" />
                      已复制
                    </>
                  ) : (
                    <>
                      <Copy className="h-3.5 w-3.5" aria-hidden="true" />
                      复制
                    </>
                  )}
                </button>

                {isMultiFile && activeContent && (
                  <button
                    type="button"
                    onClick={handleDownloadActiveFile}
                    title={`下载当前文件 ${resolvedFile}`}
                    className="inline-flex items-center gap-1 rounded-lg border border-[var(--color-border-subtle)] bg-[var(--color-surface-2)] px-2 py-1 text-xs font-medium text-[var(--color-text-secondary)] transition-colors hover:bg-[var(--color-surface-3)] hover:text-[var(--color-text-primary)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)]"
                  >
                    <Download className="h-3.5 w-3.5" aria-hidden="true" />
                    <span className="hidden xl:inline">当前文件</span>
                  </button>
                )}

                <button
                  type="button"
                  onClick={() => void handleExportHtml()}
                  disabled={!canExportHtml || exporting}
                  title="导出可离线独立运行的 HTML 文件"
                  className="inline-flex items-center gap-1 rounded-lg bg-[var(--color-accent)] px-2.5 py-1 text-xs font-medium text-white transition-colors hover:bg-[var(--color-accent-hover)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-white/60 disabled:opacity-40"
                >
                  {exporting ? (
                    <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
                  ) : (
                    <Download className="h-3.5 w-3.5" aria-hidden="true" />
                  )}
                  {isMultiFile ? "下载可运行 HTML" : "导出 HTML"}
                </button>
              </div>
            </div>

            {/* Body: Optional Multi-File Sidebar + Code / Diff Viewer */}
            <div className="flex min-h-0 flex-1 overflow-hidden">
              {isMultiFile && sidebarOpen && (
                <aside
                  aria-label="项目文件树"
                  className="flex w-56 shrink-0 flex-col border-r border-[var(--color-border-subtle)] bg-[var(--color-surface-0)]"
                >
                  <div className="flex shrink-0 items-center justify-between border-b border-[var(--color-border-subtle)] px-3 py-2">
                    <span className="text-[11px] font-medium text-[var(--color-text-secondary)]">
                      {mode === "diff" ? `变更文件 (${changedFileCount})` : `文件 (${totalFileCount})`}
                    </span>
                    {mode === "diff" && changedFileCount > 0 && (
                      <button
                        type="button"
                        onClick={() => setOnlyChangedTreeFiles((p) => !p)}
                        className={`rounded px-1.5 py-0.5 text-[10px] transition-colors ${
                          onlyChangedTreeFiles
                            ? "bg-[var(--color-accent-soft)] text-[var(--color-accent-text)]"
                            : "text-[var(--color-text-muted)] hover:text-[var(--color-text-primary)]"
                        }`}
                      >
                        {onlyChangedTreeFiles ? "仅变更" : "全部"}
                      </button>
                    )}
                  </div>
                  <div className="flex-1 space-y-0.5 overflow-y-auto p-1.5">
                    <FileTreeList
                      nodes={fileTree}
                      activeFile={resolvedFile}
                      collapsedDirs={collapsedDirs}
                      onToggleDir={toggleDir}
                      onSelectFile={setActiveFile}
                      showDiffBadges={mode === "diff"}
                      onlyChangedFiles={mode === "diff" && onlyChangedTreeFiles}
                    />
                  </div>
                </aside>
              )}

              {/* Code / Diff Body */}
              <div
                className={`shiki-code-host min-w-0 flex-1 overflow-auto bg-[var(--color-code-bg)] font-mono text-xs leading-5 ${
                  wrap ? "shiki-wrap" : ""
                }`}
              >
                {mode === "source" ? (
                  !activeContent ? (
                    <div className="flex h-full items-center justify-center font-sans text-xs text-[var(--color-text-muted)]">
                      该文件为空
                    </div>
                  ) : highlightedHtml ? (
                    <div dangerouslySetInnerHTML={{ __html: highlightedHtml }} />
                  ) : (
                    <table className="w-full border-collapse">
                      <tbody>
                        {lines.map((line, idx) => (
                          <tr key={idx} className="hover:bg-white/[0.03]">
                            <td className="w-12 select-none border-r border-[var(--color-border-subtle)] bg-[var(--color-surface-0)] px-2.5 py-0.5 text-right align-top text-[11px] tabular-nums text-[var(--color-text-muted)]">
                              {idx + 1}
                            </td>
                            <td
                              className={`px-3 py-0.5 text-[var(--color-text-primary)] ${
                                wrap ? "whitespace-pre-wrap break-all" : "whitespace-pre"
                              }`}
                            >
                              {line || " "}
                            </td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  )
                ) : loadingPrev ? (
                  <div className="flex h-full items-center justify-center">
                    <div className="flex items-center gap-2 font-sans text-xs text-[var(--color-text-secondary)]">
                      <Loader2 className="h-4 w-4 animate-spin text-[var(--color-accent-text)]" aria-hidden="true" />
                      正在加载对比版本…
                    </div>
                  </div>
                ) : !diffResult || (diffResult.added === 0 && diffResult.removed === 0) ? (
                  <div className="flex h-full flex-col items-center justify-center font-sans text-xs text-[var(--color-text-muted)]">
                    <FileDiff className="h-8 w-8 opacity-50" aria-hidden="true" />
                    <p className="mt-2">
                      {isMultiFile
                        ? `${resolvedFile} 与上一版本无变化`
                        : "与上一版本代码完全一致"}
                    </p>
                  </div>
                ) : (
                  <table className="w-full border-collapse">
                    <tbody>
                      {visibleDiffLines.map((row, idx) => (
                        <tr
                          key={idx}
                          className={
                            row.type === "add"
                              ? "bg-emerald-500/12 text-emerald-200"
                              : row.type === "remove"
                                ? "bg-rose-500/12 text-rose-200"
                                : "text-[var(--color-text-secondary)] hover:bg-white/[0.03]"
                          }
                        >
                          <td className="w-11 select-none border-r border-[var(--color-border-subtle)] bg-[var(--color-surface-0)]/60 px-2 py-0.5 text-right align-top text-[11px] tabular-nums text-[var(--color-text-muted)]">
                            {row.oldLine ?? ""}
                          </td>
                          <td className="w-11 select-none border-r border-[var(--color-border-subtle)] bg-[var(--color-surface-0)]/60 px-2 py-0.5 text-right align-top text-[11px] tabular-nums text-[var(--color-text-muted)]">
                            {row.newLine ?? ""}
                          </td>
                          <td className="w-5 select-none px-1.5 py-0.5 text-center align-top font-semibold">
                            {row.type === "add" ? (
                              <span className="text-emerald-400">+</span>
                            ) : row.type === "remove" ? (
                              <span className="text-rose-400">-</span>
                            ) : (
                              <span className="text-[var(--color-text-muted)]"> </span>
                            )}
                          </td>
                          <td
                            className={`py-0.5 pr-3 ${
                              wrap ? "whitespace-pre-wrap break-all" : "whitespace-pre"
                            }`}
                          >
                            {row.text || " "}
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                )}
              </div>
            </div>
          </>
        )}
      </div>
    </div>
  );
}
