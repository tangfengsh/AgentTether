import { roleLabels } from "./WorkflowTeam";
import React, { useEffect, useState } from "react";
import { Text, View, useWindowDimensions } from "react-native";

import {
  APIError, errorMessage, type API, type WorkflowAcceptance, type WorkflowAcceptanceItem, type WorkflowDecision, type WorkflowRun,
} from "./api";
import { label } from "./i18n";
import { copyText } from "./platform";
import { hubReadTimeoutMs, timedRequest } from "./requestTimeout";
import { SessionChanges } from "./SessionReview";
import { Action, Chip, common, Dialog, Empty, Field, Notice } from "./ui";

const feedbackLimit = 650;

export function WorkflowAcceptanceCard({ item, open }: { item: WorkflowAcceptanceItem; open: () => void }) {
  return <View style={common.card}>
    <View style={common.row}><Chip tone="warn">{label("工作流待验收")}</Chip></View>
    <Text style={common.label}>{item.title}</Text>
    <Text style={common.code}>{label("候选提交")} {item.candidate.slice(0, 12)}</Text>
    <View style={common.row}><Action label={label("查看验收")} onPress={open} /></View>
  </View>;
}

export function WorkflowAcceptanceResult({ result, open }: { result: WorkflowAcceptance; open: (sessionId: string) => void }) {
  return <View style={common.block}>
    <View style={common.row}>
      <Chip tone={result.decision === "accepted" ? "good" : "warn"}>
        {label(result.decision === "accepted" ? "已验收" : "已要求修改")}
      </Chip>
    </View>
    {!!result.note && <Text selectable style={common.text}>{result.note}</Text>}
    {!!result.revisionId && <View style={common.row}>
      <Action label={label("查看修订工作流")} onPress={() => open(`w-${result.revisionId}`)} />
    </View>}
  </View>;
}

export function WorkflowAcceptanceDialog({ api, id, close, open, onExpired, onResolved, switchHub }: {
  api: API; id: string; close: () => void; open: (sessionId: string) => void; onExpired: () => void;
  onResolved: (id: string, candidate: string) => void; switchHub?: () => Promise<void>;
}) {
  const { height, width } = useWindowDimensions();
  const [run, setRun] = useState<WorkflowRun>();
  const [loadError, setLoadError] = useState("");
  const [retry, setRetry] = useState(0);
  const [feedback, setFeedback] = useState("");
  const [editing, setEditing] = useState(false);
  const [viewingDiff, setViewingDiff] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const acceptance = run?.acceptance;
  const development = run?.steps.find((step) => step.role === "integrate") ?? run?.steps.find((step) => step.role === "develop");

  useEffect(() => {
    const request = new AbortController();
    setLoadError("");
    void timedRequest(request.signal, hubReadTimeoutMs, (signal) => api.workflow(id, signal)).then((data) => {
      if (request.signal.aborted) return;
      setRun(data);
      if (data.acceptance?.decision) onResolved(id, data.acceptance.candidate);
    }).catch((reason) => {
      if (request.signal.aborted) return;
      if (reason instanceof APIError && reason.status === 401) onExpired();
      else setLoadError(errorMessage(reason));
    });
    return () => request.abort();
  }, [api, id, onExpired, onResolved, retry]);

  const navigate = (sessionId: string) => { close(); open(sessionId); };
  const append = (note: string) => {
    const next = [feedback.trim(), note].filter(Boolean).join("\n\n");
    if (next.length > feedbackLimit) return label("workflow_acceptance_feedback_limit");
    setFeedback(next);
    setViewingDiff(false);
  };
  const submit = async (decision: WorkflowDecision) => {
    if (busy || !acceptance?.writable) return;
    setBusy(true);
    setError("");
    try {
      const result = await timedRequest(new AbortController().signal, 8000, (signal) => api.decideWorkflowAcceptance(
        id, acceptance.candidate, decision, decision === "changes_requested" ? feedback.trim() : "", signal,
      ));
      setRun((previous) => previous && { ...previous, acceptance: result });
      onResolved(id, result.candidate);
    } catch (reason) {
      if (reason instanceof APIError && reason.status === 401) onExpired();
      else {
        setError(errorMessage(reason));
        if (reason instanceof APIError && reason.message === "workflow_acceptance_stale") setRetry((value) => value + 1);
      }
    } finally { setBusy(false); }
  };
  const goToOwner = async () => {
    if (!switchHub || busy) return;
    setBusy(true);
    setError("");
    try { await switchHub(); close(); }
    catch (reason) { setError(errorMessage(reason)); }
    finally { setBusy(false); }
  };

  return <Dialog title={label("工作流验收")} close={close} bottom={width < 600} maxWidth={620}>
    {!run && !loadError && <Empty text={label("正在加载…")} />}
    {!!loadError && <>
      <Notice message={label(loadError)} danger />
      <Action label={label("重试")} onPress={() => setRetry((value) => value + 1)} />
    </>}
    {run && !acceptance && <Notice message={label("workflow_acceptance_stale")} />}
    {run && acceptance && <>
      <Text style={common.label}>{run.prompt}</Text>
      <View style={common.block}>
        <Text style={common.muted}>{label("候选提交")}</Text>
        <Text selectable style={common.code}>{acceptance.candidate}</Text>
      </View>
      {acceptance.decision ? <>
        <WorkflowAcceptanceResult result={acceptance} open={navigate} />
        {development && <View style={common.row}>
          <Action label={label("打开原开发任务")} kind="quiet" onPress={() => navigate(development.sessionId)} />
        </View>}
      </> : editing ? <>
        {viewingDiff && development ? <>
          <Action label={label("返回修改意见")} kind="quiet" onPress={() => setViewingDiff(false)} />
          <View style={{ height: Math.max(260, Math.floor(height * 0.48)) }}>
            <SessionChanges api={api} sessionId={development.sessionId} canDraft appendLabel="添加到修改意见"
              append={append} copy={(note) => { void copyText(note).catch((reason) => setError(errorMessage(reason))); }} />
          </View>
        </> : <>
          <Field label={label("修改意见")} value={feedback} onChangeText={setFeedback} editable={!busy}
            maxLength={feedbackLimit} multiline />
          <Text style={common.muted}>{label(run.round ? "修改意见将随候选提交交给下一轮团队。" : "批注会写回原开发任务，并从此候选提交开始修订。")}</Text>
          <View style={common.row}>
            {development && <Action label={label("查看改动并批注")} kind="quiet" disabled={busy} onPress={() => setViewingDiff(true)} />}
            <Action label={label("取消")} kind="quiet" disabled={busy} onPress={() => setEditing(false)} />
            <Action label={label("发送修改意见")} kind="primary" disabled={busy || !feedback.trim() || !acceptance.writable}
              onPress={() => void submit("changes_requested")} />
          </View>
        </>}
      </> : <>
        {run.steps.filter((step) => step.role !== "develop" && step.role !== "prepare" && step.role !== "integrate").map((step) => <View key={step.taskId} style={common.card}>
          <View style={common.row}>
            <Text style={common.label}>{run.round ? step.bot + " · " + label(roleLabels[step.role]) : label(step.role === "review" ? "评审结论" : "回归证据")}</Text>
            <Chip tone="good">{label("已通过")}</Chip>
          </View>
          {!!step.preview && <Text selectable style={common.text}>{step.preview}</Text>}
          <View style={common.row}>
            <Action label={label(run.round ? "打开步骤会话" : step.role === "review" ? "打开评审会话" : "打开回归会话")} kind="quiet"
              onPress={() => navigate(step.sessionId)} />
          </View>
        </View>)}
        {acceptance.writable ? <View style={common.row}>
          <Action label={label("验收通过")} kind="primary" disabled={busy} onPress={() => void submit("accepted")} />
          <Action label={label("要求修改")} disabled={busy} onPress={() => setEditing(true)} />
        </View> : <>
          <Notice message={label("workflow_acceptance_owner")} />
          {switchHub && <Action label={label("切换到发起工作流的 Hub")} disabled={busy} onPress={() => void goToOwner()} />}
        </>}
      </>}
    </>}
    {busy && <Text style={common.muted}>{label("正在提交…")}</Text>}
    {!!error && <Notice message={label(error)} danger />}
  </Dialog>;
}
