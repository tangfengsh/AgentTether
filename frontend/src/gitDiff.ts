type CodeLine = { kind: "context" | "add" | "remove"; text: string; before?: number; after?: number; hunk: number };
export type DiffLine = CodeLine | { kind: "meta"; text: string };
export type DiffFile = { path: string; lines: DiffLine[] };

function diffPath(raw: string) {
  const path = raw.split("\t", 1)[0]!;
  if (path === "/dev/null") return "";
  if (path.startsWith('"')) {
    try { return (JSON.parse(path) as string).slice(2); } catch { return path; }
  }
  return path.slice(2);
}

export function parseGitDiff(patch: string): DiffFile[] {
  const files: DiffFile[] = [];
  let file: DiffFile | undefined;
  let before = 0;
  let after = 0;
  let hunk = 0;
  for (const row of patch.split("\n")) {
    if (row.startsWith("diff --git ")) {
      const paths = row.slice("diff --git ".length);
      // The Worker disables renames, so the two prefixed paths have equal length.
      file = { path: diffPath(paths.slice(0, Math.floor(paths.length / 2))), lines: [] };
      files.push(file);
      hunk = 0;
    } else if (file && row) {
      const header = /^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@/.exec(row);
      if (header) {
        hunk++;
        before = Number(header[1]);
        after = Number(header[2]);
      }
      const prefix = row[0];
      if (hunk && (prefix === " " || prefix === "+" || prefix === "-")) {
        file.lines.push({ kind: prefix === " " ? "context" : prefix === "+" ? "add" : "remove", text: row.slice(1), hunk,
          ...(prefix !== "+" ? { before: before++ } : {}), ...(prefix !== "-" ? { after: after++ } : {}) });
      } else if (!hunk && (row.startsWith("--- ") || row.startsWith("+++ "))) {
        file.path = diffPath(row.slice(4)) || file.path;
      } else {
        file.lines.push({ kind: "meta", text: row });
      }
    }
  }
  return files;
}
