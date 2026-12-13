import React, { useEffect, useMemo, useState } from "react";
import { ActivityIndicator, Pressable, ScrollView, StyleSheet, Text, View } from "react-native";

import { errorMessage, type API, type SessionDiff, type SessionReport, type SessionReportPage } from "./api";
import { ReportLink } from "./Conversation";
import { parseGitDiff, type DiffFile, type DiffLine } from "./gitDiff";
import { label, language } from "./i18n";
import { MessageAttachment } from "./Media";
import { Action, colors, common, Dialog, Empty, Field, Notice } from "./ui";

type Range = { first: number; last: number };
const linesPerPage = 140;

function linesLabel(key: string, lines: number[]) {
  if (!lines.length) return "";
  const first = lines[0]!;
  const last = lines[lines.length - 1]!;
  return label(key, { p0: first === last ? first : `${first}–${last}` });
}

function selectedCode(file: DiffFile, range: Range) {
  const lines = file.lines.slice(Math.min(range.first, range.last), Math.max(range.first, range.last) + 1)
    .filter((line) => line.kind !== "meta");
  const before = lines.flatMap((line) => line.before === undefined ? [] : [line.before]);
  const after = lines.flatMap((line) => line.after === undefined ? [] : [line.after]);
  const location = [file.path, linesLabel("旧行 {p0}", before), linesLabel("新行 {p0}", after)].filter(Boolean).join(" · ");
  const excerpt = lines.slice(0, 5).map((line) => {
    const prefix = line.kind === "add" ? "+" : line.kind === "remove" ? "-" : " ";
    return prefix + line.text.slice(0, 120) + (line.text.length > 120 ? "…" : "");
  });
  if (lines.length > 5) excerpt.push("…");
  return { location, excerpt: excerpt.join("\n") };
}

export function SessionChanges({ api, sessionId, canDraft, appendLabel, append, copy }: {
  api: API; sessionId: string; canDraft: boolean; appendLabel?: string; append: (note: string) => string | undefined; copy: (note: string) => void;
}) {
  const [diff, setDiff] = useState<SessionDiff>();
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [revision, setRevision] = useState(0);
  const [open, setOpen] = useState<number>();
  const [visibleLines, setVisibleLines] = useState(linesPerPage);
  const [visibleFiles, setVisibleFiles] = useState(40);
  const [range, setRange] = useState<Range>();
  const [writing, setWriting] = useState(false);
  const [note, setNote] = useState("");
  const [noteError, setNoteError] = useState("");
  const files = useMemo(() => parseGitDiff(diff?.patch ?? ""), [diff]);
  const file = open === undefined ? undefined : files[open];
  const selection = file && range ? selectedCode(file, range) : undefined;

  useEffect(() => {
    const request = new AbortController();
    setLoading(true);
    setError("");
    void api.sessionDiff(sessionId, request.signal).then((result) => {
      if (request.signal.aborted) return;
      setDiff(result);
      setOpen(undefined);
      setRange(undefined);
    }).catch((err: unknown) => {
      if (!request.signal.aborted) setError(errorMessage(err));
    }).finally(() => {
      if (!request.signal.aborted) setLoading(false);
    });
    return () => request.abort();
  }, [api, sessionId, revision]);

  function select(index: number, line: Exclude<DiffLine, { kind: "meta" }>) {
    if (!file) return;
    const first = range && file.lines[range.first];
    if (range && range.first === range.last && first && first.kind !== "meta" && first.hunk === line.hunk) {
      setRange(range.first === index ? undefined : { first: range.first, last: index });
    } else {
      setRange({ first: index, last: index });
    }
  }

  const selected = (index: number) => !!range && index >= Math.min(range.first, range.last) && index <= Math.max(range.first, range.last);
  const annotation = selection && `${label("代码批注")} · ${selection.location}${diff?.base ? ` (${diff.base.slice(0, 12)})` : ""}\n${selection.excerpt}\n\n${note.trim()}`;

  return <View style={styles.pane}>
    <ScrollView style={styles.scroll} contentContainerStyle={styles.content} keyboardShouldPersistTaps="handled" testID="session-changes">
      <View style={styles.toolbar}>
        <Text style={common.muted}>
          {diff?.base ? label(diff.taskBase ? "对比任务开始时的 {p0}" : "对比当前 HEAD {p0}", { p0: diff.base.slice(0, 12) }) : label("工作区 Git Diff")}
        </Text>
        <Action label={label("刷新")} disabled={loading} kind="quiet" onPress={() => setRevision((value) => value + 1)} />
      </View>
      {loading && <Empty text={label("正在读取改动…")} />}
      {!!error && <Notice message={label(error)} danger />}
      {diff?.truncated && <Notice message={label("改动较多，已显示部分内容。")} />}
      {(files.length > 0 || !!diff?.untracked?.length) && <View style={styles.files}>
        {files.slice(0, visibleFiles).map((candidate, fileIndex) => <View key={`${candidate.path}-${fileIndex}`} style={styles.file}>
          <Pressable accessibilityRole="button" accessibilityLabel={candidate.path} accessibilityState={{ expanded: open === fileIndex }}
            style={styles.fileTitle} onPress={() => {
              setOpen(open === fileIndex ? undefined : fileIndex);
              setRange(undefined);
              setVisibleLines(linesPerPage);
            }}>
            <Text style={common.muted}>{open === fileIndex ? "▾" : "▸"}</Text>
            <Text style={[common.code, styles.flex]}>{candidate.path}</Text>
          </Pressable>
          {open === fileIndex && <View style={styles.diff}>
            {candidate.lines.some((line) => line.kind !== "meta") && <Text style={styles.lineHint}>{label("点行号选择代码，再写批注。")} </Text>}
            {candidate.lines.slice(0, visibleLines).map((line, index) => line.kind === "meta"
              ? <Text key={index} style={styles.diffMeta} selectable>{line.text}</Text>
              : <View key={index} style={[styles.line, line.kind === "add" && styles.added, line.kind === "remove" && styles.removed, selected(index) && styles.selected]}>
                <Pressable style={styles.gutter} accessibilityRole="button" accessibilityState={{ selected: selected(index) }}
                  accessibilityLabel={label(line.after === undefined ? "选择旧行 {p0}" : "选择新行 {p0}", { p0: line.after ?? line.before ?? 0 })}
                  onPress={() => select(index, line)}>
                  <Text style={styles.number}>{line.before}</Text><Text style={styles.number}>{line.after}</Text>
                </Pressable>
                <Text style={styles.sign}>{line.kind === "add" ? "+" : line.kind === "remove" ? "−" : " "}</Text>
                <Text style={styles.code} selectable>{line.text}</Text>
              </View>)}
            {candidate.lines.length > visibleLines && <Action label={label("显示更多行")} kind="quiet" onPress={() => setVisibleLines((value) => value + linesPerPage)} />}
          </View>}
        </View>)}
        {files.length > visibleFiles && <Action label={label("显示更多文件")} kind="quiet" onPress={() => setVisibleFiles((value) => value + 40)} />}
        {!!diff?.untracked?.length && <View style={styles.untracked}>
          <Text style={common.label}>{label("未跟踪的文件")}</Text>
          {diff.untracked.map((name) => <Text key={name} selectable style={common.code}>{name}</Text>)}
        </View>}
      </View>}
      {diff && !files.length && !diff.untracked?.length && !diff.truncated && <Empty text={label("工作区没有 Git 改动。")} />}
    </ScrollView>
    {selection && <View style={styles.selection}>
      <Text style={[common.muted, styles.flex]} numberOfLines={2}>{selection.location}</Text>
      <Action label={label("写批注")} kind="primary" onPress={() => { setNote(""); setNoteError(""); setWriting(true); }} />
    </View>}
    {selection && writing && <Dialog title={label("代码批注")} close={() => setWriting(false)}>
      <Text style={common.label}>{selection.location}</Text>
      <Text selectable style={common.code}>{selection.excerpt}</Text>
      <Field label={label("批注内容")} multiline maxLength={1000} value={note} onChangeText={(value) => { setNote(value); setNoteError(""); }} />
      {!canDraft && <Notice message={label("这条会话当前只能复制批注。")} />}
      {!!noteError && <Notice message={noteError} danger />}
      <View style={common.row}>
        <Action label={label("复制批注")} disabled={!note.trim()} onPress={() => {
          if (annotation) copy(annotation);
          setWriting(false);
        }} />
        {canDraft && <Action label={label(appendLabel ?? "添加到原会话草稿")} kind="primary" disabled={!note.trim()} onPress={() => {
          if (!annotation) return;
          const problem = append(annotation);
          if (problem) setNoteError(problem);
          else setWriting(false);
        }} />}
      </View>
    </Dialog>}
  </View>;
}

function reportKey(item: SessionReport) {
  if ("file" in item) return `file:${item.file.id}`;
  if ("localFile" in item) return `local:${item.localFile}`;
  return "artifact" in item ? `artifact:${item.artifact}` : `url:${item.url}`;
}

export function SessionReports({ api, sessionId }: { api: API; sessionId: string }) {
  const [query, setQuery] = useState<{ before?: number }>({});
  const [page, setPage] = useState<SessionReportPage>({ items: [] });
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  useEffect(() => {
    const request = new AbortController();
    setLoading(true);
    setError("");
    const timer = setTimeout(() => {
      request.abort();
      setError("读取报告超时，请重试。");
      setLoading(false);
    }, 12_000);
    void api.sessionReports(sessionId, request.signal, query.before).then((result) => {
      if (request.signal.aborted) return;
      setPage((current) => {
        if (!query.before) return result;
        const seen = new Set(current.items.map(reportKey));
        return { ...result, items: [...current.items, ...result.items.filter((item) => !seen.has(reportKey(item)))] };
      });
    }).catch((err: unknown) => {
      if (!request.signal.aborted) setError(errorMessage(err));
    }).finally(() => {
      clearTimeout(timer);
      if (!request.signal.aborted) setLoading(false);
    });
    return () => { clearTimeout(timer); request.abort(); };
  }, [api, sessionId, query]);

  const pending = loading && <View style={[styles.reportState, styles.reportStatusRow]} accessibilityLiveRegion="polite">
    <ActivityIndicator color={colors.accent} />
    <Text style={common.muted}>{label("正在读取报告…")}</Text>
  </View>;
  return <ScrollView style={styles.scroll} contentContainerStyle={[styles.content, styles.reportContent]} keyboardShouldPersistTaps="handled" testID="session-reports">
    {!!page.items.length && !error && (!loading || query.before !== undefined) && <View style={styles.reportRefresh}>
      <Action label={label("刷新")} disabled={loading} kind="quiet" onPress={() => setQuery({})} />
    </View>}
    {!query.before && pending}
    {!!error && !query.before && <View style={styles.reportState}>
      <Text style={common.label}>{label("读取报告失败")}</Text>
      <Notice message={label(error)} danger />
      <Action label={label("重试")} onPress={() => setQuery({})} />
    </View>}
    {page.items.map((report) => <View key={reportKey(report)} style={common.card}>
      {"file" in report ? <MessageAttachment api={api} sessionId={sessionId} file={report.file} />
        : <ReportLink api={api} sessionId={sessionId} target={report} seq={report.seq} label={report.title ?? label("打开报告")} />}
      {report.createdAt > 0 && <Text style={common.muted}>{new Date(report.createdAt).toLocaleString(language())}</Text>}
    </View>)}
    {!!query.before && pending}
    {!!error && !!query.before && <View style={styles.reportState}>
      <Notice message={label(error)} danger />
      <Action label={label("重试")} onPress={() => setQuery({ ...query })} />
    </View>}
    {!loading && !error && !page.items.length && !page.nextBefore && <View style={styles.reportState}>
      <Text style={common.text}>{label("会话里还没有报告。")}</Text>
      <Action label={label("刷新")} kind="quiet" onPress={() => setQuery({})} />
    </View>}
    {!!page.nextBefore && !loading && !error && <Action label={label("加载更早的报告")} kind="quiet" onPress={() => setQuery({ before: page.nextBefore })} />}
  </ScrollView>;
}

const styles = StyleSheet.create({
  pane: { flex: 1, minHeight: 0 },
  scroll: { flex: 1, minHeight: 0 },
  content: { padding: 12, gap: 10 },
  toolbar: { ...common.row, justifyContent: "space-between" },
  reportContent: { width: "100%", maxWidth: 780, alignSelf: "center", paddingTop: 14 },
  reportRefresh: { alignItems: "flex-end" },
  reportState: { ...common.card, alignItems: "flex-start", gap: 8 },
  reportStatusRow: { flexDirection: "row", alignItems: "center" },
  files: { gap: 8 },
  file: { borderWidth: 1, borderColor: colors.line, backgroundColor: colors.panel, borderRadius: 9, overflow: "hidden" },
  fileTitle: { ...common.row, flexWrap: "nowrap", minHeight: 44, paddingHorizontal: 11, paddingVertical: 7 },
  flex: { flex: 1, minWidth: 0 },
  diff: { borderTopWidth: 1, borderColor: colors.line },
  lineHint: { ...common.muted, paddingHorizontal: 10, paddingVertical: 6 },
  diffMeta: { ...common.code, color: colors.subtle, backgroundColor: colors.raised, paddingHorizontal: 9 },
  line: { flexDirection: "row", alignItems: "flex-start", borderLeftWidth: 3, borderLeftColor: "transparent" },
  gutter: { flexDirection: "row", minHeight: 30, alignItems: "center", paddingHorizontal: 4, gap: 3 },
  number: { ...common.code, color: colors.subtle, fontSize: 12, textAlign: "right", minWidth: 29 },
  sign: { ...common.code, color: colors.subtle, minWidth: 10, paddingVertical: 5 },
  code: { ...common.code, flex: 1, minWidth: 0, paddingVertical: 5, paddingRight: 8 },
  added: { backgroundColor: colors.greenWash },
  removed: { backgroundColor: colors.redWash },
  selected: { backgroundColor: colors.blueWash, borderLeftColor: colors.blue },
  selection: { ...common.row, flexWrap: "nowrap", padding: 9, borderTopWidth: 1, borderColor: colors.line, backgroundColor: colors.panel },
  untracked: { ...common.card, gap: 4 },
});
