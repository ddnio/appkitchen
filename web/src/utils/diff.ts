export interface DiffLine {
  type: "equal" | "add" | "remove";
  oldLine: number | null;
  newLine: number | null;
  text: string;
}

export interface DiffResult {
  lines: DiffLine[];
  added: number;
  removed: number;
}

/**
 * Line-level LCS diff with prefix/suffix trimming so typical single-file HTML
 * versions (200-800 lines) compute instantaneously in the browser.
 */
export function computeLineDiff(oldText: string, newText: string): DiffResult {
  const a = oldText === "" ? [] : oldText.replace(/\r\n?/g, "\n").split("\n");
  const b = newText === "" ? [] : newText.replace(/\r\n?/g, "\n").split("\n");

  let prefix = 0;
  while (prefix < a.length && prefix < b.length && a[prefix] === b[prefix]) {
    prefix++;
  }

  let suffix = 0;
  while (
    suffix < a.length - prefix &&
    suffix < b.length - prefix &&
    a[a.length - 1 - suffix] === b[b.length - 1 - suffix]
  ) {
    suffix++;
  }

  const lines: DiffLine[] = [];
  for (let i = 0; i < prefix; i++) {
    lines.push({ type: "equal", oldLine: i + 1, newLine: i + 1, text: a[i] });
  }

  const aMid = a.slice(prefix, a.length - suffix);
  const bMid = b.slice(prefix, b.length - suffix);
  const m = aMid.length;
  const n = bMid.length;

  let added = 0;
  let removed = 0;

  if (m === 0 && n === 0) {
    // identical
  } else if (m * n > 2_500_000) {
    // Safety fallback for unusually massive files
    for (let i = 0; i < m; i++) {
      lines.push({ type: "remove", oldLine: prefix + i + 1, newLine: null, text: aMid[i] });
      removed++;
    }
    for (let j = 0; j < n; j++) {
      lines.push({ type: "add", oldLine: null, newLine: prefix + j + 1, text: bMid[j] });
      added++;
    }
  } else {
    // Standard DP LCS on middle slice using flat Int32Array
    const cols = n + 1;
    const dp = new Int32Array((m + 1) * cols);
    for (let i = m - 1; i >= 0; i--) {
      const rowOffset = i * cols;
      const nextRowOffset = (i + 1) * cols;
      for (let j = n - 1; j >= 0; j--) {
        if (aMid[i] === bMid[j]) {
          dp[rowOffset + j] = dp[nextRowOffset + j + 1] + 1;
        } else {
          const down = dp[nextRowOffset + j];
          const right = dp[rowOffset + j + 1];
          dp[rowOffset + j] = down >= right ? down : right;
        }
      }
    }

    let i = 0;
    let j = 0;
    while (i < m && j < n) {
      if (aMid[i] === bMid[j]) {
        lines.push({
          type: "equal",
          oldLine: prefix + i + 1,
          newLine: prefix + j + 1,
          text: aMid[i],
        });
        i++;
        j++;
      } else if (dp[(i + 1) * cols + j] >= dp[i * cols + j + 1]) {
        lines.push({
          type: "remove",
          oldLine: prefix + i + 1,
          newLine: null,
          text: aMid[i],
        });
        removed++;
        i++;
      } else {
        lines.push({
          type: "add",
          oldLine: null,
          newLine: prefix + j + 1,
          text: bMid[j],
        });
        added++;
        j++;
      }
    }
    while (i < m) {
      lines.push({
        type: "remove",
        oldLine: prefix + i + 1,
        newLine: null,
        text: aMid[i],
      });
      removed++;
      i++;
    }
    while (j < n) {
      lines.push({
        type: "add",
        oldLine: null,
        newLine: prefix + j + 1,
        text: bMid[j],
      });
      added++;
      j++;
    }
  }

  for (let k = 0; k < suffix; k++) {
    const aIdx = a.length - suffix + k;
    const bIdx = b.length - suffix + k;
    lines.push({
      type: "equal",
      oldLine: aIdx + 1,
      newLine: bIdx + 1,
      text: a[aIdx],
    });
  }

  return { lines, added, removed };
}
