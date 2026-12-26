import React, { useEffect, useMemo, useState } from "react";
import { Alert, Image, Linking, Platform, Pressable, StyleSheet, Text, View } from "react-native";
import { label } from "./i18n";

import { codexQuestionTool, errorMessage, type Agent, type API, type ReplyStage, type TimelineEvent } from "./api";
import { ClaudeQuestions } from "./ClaudeQuestions";
import { ImagePreview, MessageAttachment } from "./Media";
import { MessageCode } from "./MessageBlocks";
import { MessageTable } from "./MessageTable";
import { messageBlocks } from "./messageMarkup";
import { isHarmonyPackage, isReportImage, messageImageParts, messageSpans, parseReportLink, type ReportLink as MessageReportLink, type ReportTarget } from "./reportLinks";
import { harmonySettings, harmonyShell, windowsDesktop } from "./platform";
import { replyLabel, type ReplyRecord } from "./replyRecords";
import { Chip, colors, common } from "./ui";

const eventLabels: Record<string, string> = {
  queued: "等待领单", claimed: "设备已领单", running: "开始处理", approval: "等待审批",
  approval_closed: "审批已关闭", local_approval_resolved: "本机审批已处理", local_turn_resolved: "本机回合已结束",
  control_result: "控制回执", completed: "已完成", failed: "失败", stopped: "已停止", unknown: "待确认",
  session_started: "会话已接入", session_ended: "会话已结束", turn_completed: "回合完成", interrupted: "已中断",
  reply_result: "回复状态", session_action_result: "停止回合", desktop_approval_result: "审批状态",
  workflow_accepted: "已验收",
};
const toolLabels: Record<string, string> = {
  commandexecution: "运行命令", readfile: "读取文件", searchcode: "搜索代码", listfiles: "列出文件",
  filechange: "修改文件", websearch: "搜索网页", openpage: "打开网页", searchpage: "在网页中查找",
  imageview: "查看图片", mcptoolcall: "调用外部工具", subagentactivity: "子智能体活动",
};
const toolStates: Record<string, string> = {
  completed: "完成", failed: "失败", inprogress: "进行中", declined: "已拒绝", interrupted: "已中断",
};
const subagentOperations = new Map([
  ["started", "启动"], ["spawnAgent", "启动"], ["resumeAgent", "继续"],
  ["interacted", "交互"], ["sendInput", "交互"], ["sendMessage", "交互"], ["followupTask", "交互"],
  ["interrupted", "已中断"], ["interruptAgent", "已中断"], ["closeAgent", "已结束"],
  ["completed", "完成"], ["wait", "等待"],
]);

function toolSummary(event: TimelineEvent) {
  const [, name = "", state = "", detail = ""] = /^(\S+)(?:[ \t]+(\S+))?(?:[ \t]+([\s\S]*))?$/.exec((event.text ?? "").trim()) ?? [];
  const status = state.toLowerCase().replace(/_/g, "");
  const kind = (event.tool || name).toLowerCase();
  return {
    name: label((Object.hasOwn(toolLabels, kind) ? toolLabels[kind] : undefined) ?? "工具"),
    state: Object.hasOwn(toolStates, status) ? toolStates[status] : "",
    failed: status === "failed",
    detail,
    target: kind === "subagentactivity" ? label(subagentOperations.get(event.toolTarget ?? "") ?? "")
      : event.toolTarget || detail.replace(/^\s*(?:\S+\/)?(?:zsh|bash|sh)\s+-[a-z]*c\s+/i, "").split(/\r?\n/, 1)[0] || "",
  };
}

type Entry = TimelineEvent | { seq: number; tools: TimelineEvent[] };

function conversationEntries(events: TimelineEvent[]): Entry[] {
  const result: Entry[] = [];
  for (const event of events) {
    if (event.kind === "session_title" || event.kind === "turn_model" || (event.kind === "session_started" && event.tool === "codexSubagent")) continue;
    if (event.kind !== "tool") {
      result.push(event);
      continue;
    }
    const last = result.at(-1);
    if (last && "tools" in last) last.tools.push(event);
    else result.push({ seq: event.seq, tools: [event] });
  }
  return result;
}

function claudeCompletions(events: TimelineEvent[]): TimelineEvent[] {
  const visible: TimelineEvent[] = [];
  let completed = false;
  for (let i = events.length - 1; i >= 0; i--) {
    const event = events[i]!;
    if (event.kind === "turn_completed") {
      if (completed) continue;
      completed = true;
    } else if (event.kind === "user_message" || event.kind === "user_reply" ||
               event.kind === "session_started" || event.kind === "session_ended" || event.kind === "interrupted") {
      completed = false;
    }
    visible.push(event);
  }
  return visible.reverse();
}

function ToolActivity({ events }: { events: TimelineEvent[] }) {
  const [expanded, setExpanded] = useState(false);
  const [openItem, setOpenItem] = useState<number>();
  const items = events.map((event) => ({ ...toolSummary(event), seq: event.seq }));
  const failures = items.filter((item) => item.failed).length;
  const actions = Array.from(new Set(items.map((item) => item.name)));
  const summary = actions.slice(0, 3).join("、") + (actions.length > 3 ? label("等") : "");
  const activityLabel = label("{p0} · {p1} 项{p2}", { p0: summary, p1: items.length, p2: failures ? label(" · {p0} 项失败", { p0: failures }) : "" });
  return <View style={styles.activity}>
    <Pressable accessibilityRole="button" accessibilityLabel={label("工具活动，{p0}", { p0: activityLabel })} accessibilityState={{ expanded }}
      onPress={() => setExpanded((value) => !value)} style={styles.activityHeader}>
      <Text numberOfLines={1} style={[common.muted, styles.toolTitle]}>{activityLabel}</Text>
      <Text style={common.muted}>{expanded ? "−" : "+"}</Text>
    </Pressable>
    {expanded && <View style={styles.toolList}>{items.map((item) => {
      const opened = openItem === item.seq;
      const row = <>
        <Text numberOfLines={1} style={[common.muted, styles.toolTitle]}>
          {item.name}{item.target ? ` · ${displaySpaces(item.target)}` : ""}
        </Text>
        {!!item.state && item.state !== "完成" && <Text style={common.muted}>{label(item.state)}</Text>}
      </>;
      return <View key={item.seq}>
        {item.detail ? <Pressable accessibilityRole="button" accessibilityState={{ expanded: opened }}
          onPress={() => setOpenItem(opened ? undefined : item.seq)} style={styles.toolRow}>
          {row}
        </Pressable> : <View style={styles.toolRow}>{row}</View>}
        {opened && <Text selectable style={[common.code, styles.toolDetail]}>{displaySpaces(item.detail)}</Text>}
      </View>;
    })}</View>}
  </View>;
}

export function displaySpaces(text: string) {
  return text.replace(/&#(?:x0*20|0*32);/gi, " ");
}

type ReportLinkProps = {
  api: API; sessionId: string; target: ReportTarget; seq?: number; label: string; children?: React.ReactNode; previewImage?: boolean;
};

export function ReportLink(props: ReportLinkProps) {
  // ArkWeb cannot install a local HAP by navigating to a report attachment.
  if (harmonyShell() && isHarmonyPackage(props.target)) {
    const settings = harmonySettings();
    return settings ? <Text accessibilityRole="button" style={styles.reportLink} onPress={settings}>{label("检查 App 更新")}</Text>
      : <Text style={common.muted}>{label("本机安装包无法在对话中安装，请点顶部「App 更新」。")}</Text>;
  }
  return (windowsDesktop || harmonyShell()) && (props.previewImage || isReportImage(props.target))
    ? <ReportImagePreview {...props} /> : <ReportPageLink {...props} />;
}

function ReportImagePreview({ api, sessionId, target, seq, label: title, children }: ReportLinkProps) {
  const [open, setOpen] = useState(false);
  return <>
    <button type="button" aria-label={title} onClick={() => setOpen(true)} style={{
      background: "none", border: 0, padding: 0, cursor: "pointer", font: "inherit", color: colors.accent,
      maxWidth: "100%", overflowWrap: "anywhere", textAlign: "start",
      ...(children ? { display: "block", width: "100%" } : { textDecoration: "underline" }),
    }}>{children ?? title}</button>
    {open && <ImagePreview title={title} source={api.reportImageSource(sessionId, target, seq)} close={() => setOpen(false)} />}
  </>;
}

function ReportPageLink({ api, sessionId, target, seq, label: title, children }: ReportLinkProps) {
  const [opening, setOpening] = useState<AbortController>();
  const [error, setError] = useState("");

  useEffect(() => {
    if (!opening) return;
    const timeout = setTimeout(() => {
      opening.abort();
      setOpening(undefined);
      setError("打开报告超时，请重试。");
    }, 30_000);
    return () => {
      clearTimeout(timeout);
      opening.abort();
    };
  }, [opening]);

  async function viewURL(signal?: AbortSignal) {
    const { path } = await api.openLocalReport(sessionId, target, seq, signal);
    const url = new URL(path, api.origin);
    if (url.origin !== api.origin || !url.pathname.startsWith("/v1/report-view/")) throw new Error("报告入口无效");
    return url.href;
  }

  if (Platform.OS === "web") {
    const sameTab = typeof window !== "undefined" && (Boolean(window.AgentTetherHarmony) ||
      /HarmonyOS|OpenHarmony|ArkWeb/i.test(window.navigator.userAgent) || window.matchMedia("(max-width: 899px), (pointer: coarse)").matches);
    return <span style={children ? { display: "block" } : undefined}>
      <a href={api.localReportLink(sessionId, target, seq)} target={sameTab ? "_self" : "_blank"} rel="noopener noreferrer" aria-label={children ? title : undefined}
        aria-disabled={opening ? true : undefined} style={{ color: colors.accent, textDecoration: "underline" }} onClick={(event) => {
          if (!sameTab || event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
          event.preventDefault();
          if (opening) return;
          const request = new AbortController();
          setOpening(request);
          setError("");
          void viewURL(request.signal).then((url) => {
            if (request.signal.aborted) return;
            // Downloads leave this document open. The timer covers ticket
            // creation only, not a later page transition or system download.
            setOpening(undefined);
            window.location.assign(url);
          }).catch((err: unknown) => {
            if (request.signal.aborted) return;
            setOpening(undefined);
            setError(errorMessage(err));
          });
        }}>{children ?? title}</a>
      {(opening || error) && <span role={error ? "alert" : "status"} style={{ marginInlineStart: 6, color: error ? colors.danger : colors.subtle }}>
        {label(error || "正在打开报告…")}
      </span>}
    </span>;
  }
  const open = () => {
    void viewURL().then((url) => Linking.openURL(url)).catch((err) => Alert.alert(label("本机报告"), label(errorMessage(err))));
  };
  if (children) return <Pressable accessibilityRole="link" accessibilityLabel={title} onPress={open}>{children}</Pressable>;
  return <Text accessibilityRole="link" style={styles.reportLink} onPress={open}>{title}</Text>;
}

function ConversationImage({ api, sessionId, seq, target }: { api: API; sessionId: string; seq: number; target: MessageReportLink }) {
  const [failed, setFailed] = useState(false);
  const title = displaySpaces(target.label);
  return <View style={styles.messageImage}>
    <ReportLink api={api} sessionId={sessionId} seq={seq} target={target} label={title} previewImage>
      {failed ? undefined : <Image source={api.reportImageSource(sessionId, target, seq)} accessibilityLabel={title}
        resizeMode="contain" style={styles.inlineImage} onError={() => setFailed(true)} />}
    </ReportLink>
  </View>;
}

function messageInline(text: string, api: API, sessionId: string, seq?: number): React.ReactNode[] {
  return text.split(messageSpans).map((span, index, spans) => {
    // Table cells use inline links, unlike standalone Markdown images.
    if (seq && span.endsWith("!") && spans[index + 1]?.startsWith("[")) {
      const image = parseReportLink(spans[index + 1]!);
      if (image && isReportImage(image)) span = span.slice(0, -1);
    }
    if (span.startsWith("**") && span.endsWith("**")) return <Text key={index} style={styles.bold}>{messageInline(span.slice(2, -2), api, sessionId, seq)}</Text>;
    const report = parseReportLink(span);
    if (report && (report.url || seq)) return <React.Fragment key={index}>
      {report.leading}
      <ReportLink api={api} sessionId={sessionId} target={report} seq={seq} label={displaySpaces(report.label)} />
    </React.Fragment>;
    if (span.startsWith("`") && span.endsWith("`")) return <Text key={index} style={[common.code, styles.inlineCode]}>{span.slice(1, -1)}</Text>;
    return displaySpaces(span);
  });
}

function MessageText({ text, api, sessionId, seq }: { text: string; api: API; sessionId: string; seq?: number }) {
  const blocks = useMemo(() => messageBlocks(text), [text]);
  const inline = (value: string) => messageInline(value, api, sessionId, seq);
  return <View style={styles.message}>
    {blocks.map((block, index) => {
      if (block.kind === "code") return <MessageCode key={index} text={block.text} language={block.language} />;
      if (block.kind === "table") return <MessageTable key={index} table={block} renderCell={inline} />;
      return (seq === undefined ? [block.text] : messageImageParts(block.text)).map((part, partIndex) => {
        const key = `${index}-${partIndex}`;
        if (typeof part !== "string") return seq === undefined ? null :
          <ConversationImage key={key} api={api} sessionId={sessionId} seq={seq} target={part} />;
        return <Text key={key} selectable style={styles.body}>
          {part.trim().split("\n").map((line, lineIndex) => {
            const heading = /^#{1,6}\s+/.test(line);
            const content = line.replace(/^#{1,6}\s+/, "").replace(/^\s*[-*]\s+/, "• ");
            return <Text key={lineIndex} style={heading ? styles.bold : undefined}>
              {lineIndex > 0 ? "\n" : ""}
              {inline(content)}
            </Text>;
          })}
        </Text>;
      });
    })}
  </View>;
}

function eventReplyStage(event: TimelineEvent): ReplyStage | undefined {
  if (event.replyState) return event.replyState;
  if (event.kind === "reply_result") return event.success ? "accepted" : "failed";
  return undefined;
}

function SendStatus({ stage, detail, queuedLabel }: { stage: ReplyStage; detail?: string; queuedLabel?: string }) {
  const caution = ["unknown", "failed", "expired", "interrupted"].includes(stage);
  return <View style={[common.row, styles.status]} testID="message-send-status">
    <Chip tone={caution ? "warn" : stage === "completed" ? "good" : "info"}>{stage === "queued" && queuedLabel ? queuedLabel : label(replyLabel(stage))}</Chip>
    {(caution || stage === "waiting_terminal") && !!detail && <Text style={[common.muted, styles.toolTitle]}>{label(detail)}</Text>}
  </View>;
}

export default function Conversation({ api, sessionId, agent, events, approvalId, sendRecords, recover, queuedLabel, questionCards, quote, position, focus, annotate }: {
  annotate?: (uri: string) => void;
  quote?: (e: TimelineEvent) => void; position?: (seq: number, y: number) => void; focus?: number;
  api: API; sessionId: string; agent?: Agent; events: TimelineEvent[]; approvalId?: string; sendRecords: ReplyRecord[];
  recover: (event: TimelineEvent, stage: ReplyStage, detail?: string) => React.ReactNode;
  queuedLabel?: string;
  questionCards?: Map<string, React.ReactNode>;
}) {
  const entries = useMemo(() => {
    if (agent !== "claude-code") return conversationEntries(events);
    const legacy = (event: TimelineEvent) => ["user_message", "output", "progress"].includes(event.kind) &&
      /^<(?:local-)?command-/.test(event.text?.trim() ?? "");
    const fakeStarts = new Set(events.filter(legacy).map((event) => event.createdAt));
    const questionTimes = new Set(events.filter((event) => event.questions?.length).map((event) => event.createdAt));
    return conversationEntries(claudeCompletions(events.filter((event) =>
      !legacy(event) && !(event.kind === "running" && fakeStarts.has(event.createdAt)) &&
      !(event.kind === "tool" && event.toolTarget === "AskUserQuestion" && questionTimes.has(event.createdAt)))));
  }, [agent, events]);
  const questionResults = useMemo(() => {
    const results = new Map<string, boolean>();
    for (const event of events) {
      if (!event.approvalId || (event.tool !== "AskUserQuestion" && event.tool !== codexQuestionTool)) continue;
      // A handoff can close the terminal prompt as cancelled even when the resumed
      // session accepted the answer. The two receipts can arrive in either order.
      if (event.kind === "approval_closed" || event.kind === "local_approval_resolved" ||
          (event.kind === "desktop_approval_result" && event.success)) {
        results.set(event.approvalId, !!event.success || results.get(event.approvalId) === true);
      }
    }
    return results;
  }, [events]);
  const followups = useMemo(() => {
    const sent = new Map<string, string>();
    for (const event of events) {
      if (!event.controlId?.startsWith("qnext-")) continue;
      const stage = eventReplyStage(event);
      if (stage) sent.set(event.controlId.slice(6), stage);
      else if (event.kind === "user_reply") sent.set(event.controlId.slice(6), "queued");
    }
    return sent;
  }, [events]);
  const { messages, receipts } = useMemo(() => {
    const messages = new Set<string>();
    const receipts = new Map<string, TimelineEvent>();
    for (const event of events) {
      const id = event.controlId;
      if (!id) continue;
      if (event.kind === "user_reply") messages.add(id);
      else if (eventReplyStage(event) && event.seq > (receipts.get(id)?.seq ?? -1)) receipts.set(id, event);
    }
    return { messages, receipts };
  }, [events]);
  const turnCompletions = useMemo(() => {
    const rows = new Map<string, number>();
    // A paged timeline can contain completion receipts before the turn event is loaded.
    for (const receipt of receipts.values()) {
      if (receipt.turnId && eventReplyStage(receipt) === "completed" && !rows.has(receipt.turnId)) {
        rows.set(receipt.turnId, receipt.seq);
      }
    }
    for (const entry of entries) {
      if ("kind" in entry && entry.kind === "turn_completed" && entry.turnId) rows.set(entry.turnId, entry.seq);
    }
    return rows;
  }, [entries, receipts]);
  const statuses = useMemo(() => new Map(sendRecords.map((record) => [record.id, record.status])), [sendRecords]);
  return <>{entries.map((entry) => {
    if ("tools" in entry) return <ToolActivity key={entry.seq} events={entry.tools} />;
    if (entry.questions?.length) {
      const resolved = entry.approvalId ? questionResults.get(entry.approvalId) : undefined;
      const followup = entry.approvalId && followups.get(entry.approvalId);
      const card = resolved === undefined && entry.tool === codexQuestionTool && entry.approvalId
        ? questionCards?.get(entry.approvalId) : null;
      if (card) return <View key={entry.seq} testID="codex-question-history">{card}</View>;
      return <View key={entry.seq} style={common.card} testID={entry.tool === codexQuestionTool ? "codex-question-history" : "claude-question-history"}>
        <View style={common.row}>
          <Text style={common.label}>{label(entry.tool === codexQuestionTool ? "Codex 提问" : "Claude Code 提问")}</Text>
          {followup && resolved === undefined && <Chip tone="neutral">{label(followup === "queued" ? "已排队到下一回合" : "已转为普通回复，请查看发送记录")}</Chip>}
          {resolved !== undefined && <Chip tone={resolved ? "good" : "neutral"}>{resolved ? label("已回答") : label("已结束")}</Chip>}
        </View>
        <ClaudeQuestions questions={entry.questions} />
      </View>;
    }
    if ((entry.tool === "AskUserQuestion" || entry.tool === codexQuestionTool) && (entry.kind === "approval_closed" || entry.kind === "local_approval_resolved")) return null;
    if (entry.tool === codexQuestionTool && entry.kind === "desktop_approval_result") {
      if (entry.success || (entry.approvalId && (questionResults.has(entry.approvalId) || followups.has(entry.approvalId) || questionCards?.has(entry.approvalId)))) return null;
      return <Text key={entry.seq} style={common.muted}>{label(entry.text || "Codex 未确认回答，请检查原回合或稍后重试")}</Text>;
    }
    if (entry.tool === "AskUserQuestion" && entry.kind === "desktop_approval_result") {
      return entry.success ? null : <Text key={entry.seq} style={[common.muted, styles.failureTitle]} selectable>
        {label(entry.text || "Claude Code 未确认回答，请检查原会话后再试。")}
      </Text>;
    }
    const fromUser = entry.kind === "user_reply" || entry.kind === "user_message";
    const receipt = entry.controlId ? receipts.get(entry.controlId) : undefined;
    const saved = entry.controlId ? statuses.get(entry.controlId) : undefined;
    if (entry.kind === "output" || fromUser) {
      const receiptStage = receipt && eventReplyStage(receipt);
      const stage = saved?.state === "cancelled" || saved?.state === "expired"
        ? saved.state : receiptStage ?? saved?.state ?? eventReplyStage(entry);
      const detail = stage === "waiting_terminal" ? saved?.detail ?? receipt?.text : receipt?.text ?? saved?.detail;
      const completedTurn = stage === "completed" && !!receipt?.turnId;
      const inlineQuote = !!quote && !fromUser && !!entry.text && entry.text.length <= 48 && !/[\n`[|]/.test(entry.text);
      const body = entry.text && <MessageText text={entry.text} api={api} sessionId={sessionId} seq={fromUser ? undefined : entry.seq} />;
      return <View key={entry.seq} testID={"message-" + entry.seq} onLayout={e => position?.(entry.seq,e.nativeEvent.layout.y)}
        style={[fromUser ? styles.user : styles.agent, focus === entry.seq && styles.highlighted]}>
        {fromUser && <Text style={styles.speaker}>{label("你")}</Text>}
        {!!entry.text && <View style={inlineQuote && styles.withQuote}>
          <View style={inlineQuote && styles.shortMessage}>
            {quote && Platform.OS !== "web" ? <Pressable accessible={false} onLongPress={() => quote(entry)}>
              {body}
            </Pressable> : body}
          </View>
          {quote && <Pressable accessibilityRole="button" accessibilityLabel={label("引用消息") + " #" + entry.seq}
            hitSlop={6} onPress={() => quote(entry)} style={styles.quote}>
            <Text style={common.muted}>{inlineQuote ? "↩" : "↩ " + label("引用")}</Text>
          </Pressable>}
        </View>}
        {entry.attachments?.map((file, index) => <MessageAttachment annotate={annotate} key={`${file.id}-${index}`} api={api} sessionId={sessionId} file={file} />)}
        {fromUser && stage && !completedTurn && <SendStatus stage={stage} detail={detail} queuedLabel={queuedLabel} />}
        {entry.kind === "user_reply" && stage && recover(entry, stage, detail)}
      </View>;
    }
    const stage = eventReplyStage(entry);
    const completedTurn = entry.kind === "turn_completed" || stage === "completed" ? entry.turnId : undefined;
    if (completedTurn && turnCompletions.get(completedTurn) !== entry.seq) return null;
    if (stage && entry.controlId) {
      if (receipt?.seq !== entry.seq || (!completedTurn && messages.has(entry.controlId))) return null;
      return <SendStatus key={entry.seq} stage={stage} detail={entry.text} />;
    }
    if (entry.kind === "progress") {
      return <Text key={entry.seq} testID={"message-" + entry.seq} onLayout={e => position?.(entry.seq,e.nativeEvent.layout.y)} selectable style={[common.muted, styles.progress, focus === entry.seq && styles.highlighted]}>{messageInline(entry.text ?? "", api, sessionId, entry.seq)}</Text>;
    }
    const turnFailed = entry.kind === "interrupted" && entry.tool === "codexTurnError";
    if (turnFailed || entry.kind === "failed") {
      return <View key={entry.seq} style={[common.card, styles.failure]} accessibilityRole="alert">
        <Text style={[common.label, styles.failureTitle]}>{label(turnFailed ? "回合失败" : "失败")}</Text>
        {!!entry.text && <Text selectable style={common.muted}>{entry.text}</Text>}
      </View>;
    }
    const title = label(eventLabels[entry.kind] ?? "会话动态");
    return <View key={entry.seq} style={[common.row, styles.status, entry.approvalId === approvalId && !!approvalId && styles.highlighted]}>
      <Text style={common.muted}>{title}</Text>
      {!!entry.text && <Text style={[common.muted, { flexShrink: 1 }]}>{entry.text}</Text>}
    </View>;
  })}</>;
}

const styles = StyleSheet.create({
  agent: { alignSelf: "stretch", paddingVertical: 5, gap: 6 },
  body: { color: colors.text, fontSize: 15, lineHeight: 24 },
  bold: { fontWeight: "700" },
  reportLink: { color: colors.accent, textDecorationLine: "underline" },
  message: { minWidth: 0, gap: 10 },
  messageImage: { width: "100%", maxWidth: 540 },
  inlineImage: { width: "100%", height: 260, borderRadius: 8, backgroundColor: colors.panel },
  inlineCode: { backgroundColor: colors.raised, borderRadius: 4 },
  progress: { fontSize: 14, lineHeight: 22, paddingVertical: 3 },
  activity: { alignSelf: "stretch", paddingVertical: 7, borderBottomWidth: 1, borderColor: colors.line, gap: 6 },
  activityHeader: { flexDirection: "row", justifyContent: "space-between", alignItems: "center", gap: 10, minHeight: 30 },
  toolList: { borderLeftWidth: 2, borderLeftColor: colors.line, paddingLeft: 12, gap: 2 },
  toolRow: { minHeight: 32, flexDirection: "row", alignItems: "center", gap: 8 },
  toolTitle: { flex: 1, minWidth: 0 },
  toolDetail: { backgroundColor: colors.panel, padding: 8, marginBottom: 5, borderRadius: 6 },
  user: { alignSelf: "flex-end", maxWidth: "92%", borderRadius: 14, backgroundColor: colors.greenWash, padding: 11, gap: 6 },
  speaker: { color: colors.accent, fontSize: 12, fontWeight: "700" },
  status: { paddingVertical: 4 },
  failure: { backgroundColor: colors.redWash, borderColor: colors.dangerBorder },
  failureTitle: { color: colors.danger },
  withQuote: { flexDirection: "row", alignItems: "center", gap: 4 },
  shortMessage: { flex: 1, minWidth: 0 },
  quote: { alignSelf: "flex-end", paddingHorizontal: 6, minHeight: 24, justifyContent: "center" },
  highlighted: { borderColor: colors.accent, borderWidth: 1, borderRadius: 8, paddingHorizontal: 8 },
});
