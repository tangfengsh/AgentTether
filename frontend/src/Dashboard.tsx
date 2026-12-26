import { useBotDispatch } from "./BotDispatch";
import { ImageNotes } from "./ImageNotes";
import { BrowserPreview, ProjectFiles, Quota, Terminal, type Tool } from "./WorkspaceTools";
import { LibraryProvider, MarkDialog, useLibrary } from "./Library";
import { ListFilters, FindMessages, useSortedSessions, type ListMode } from "./SessionLibrary";
import { ShortcutDialog, QuoteDialog, QueueDialog } from "./ComposerTools";
import { maxMessage as composerTextLimit, unread } from "./organizer";
import { HubFeed, type ChooseHub } from "./HubFeed";
import Skills from "./Skills";
import { MemberActivity, MemberDashboard, Sharing, useMemberDispatch } from "./Sharing";
import React, { useCallback, useEffect, useLayoutEffect, useMemo, useReducer, useRef, useState, type ComponentRef } from "react";
import { ActivityIndicator, Keyboard, Linking, Platform, Pressable, ScrollView, StyleSheet, Text, TextInput, View, useWindowDimensions } from "react-native";
import QRCode from "react-native-qrcode-svg";

import { APIError, allAgentSessionsID, codexQuestionTool, defaultWorkspaceID, errorMessage, randomID, type Agent, type API, type Attachment, type Approval, type CodexModel, type Control, type Device, type HistoryFilter, type LinkTarget, type Member, type LoginManagementAccess, type DeviceOverview, type Profile, type ProjectCreation, type ReplyStage, type Session, type SessionDeletion, type SessionProject, type TimelineEvent, type WorkflowAcceptanceItem, type WorkflowModel } from "./api";
import AttachmentPicker from "./AttachmentPicker";
import { imageType, type DraftFile } from "./attachmentTypes";
import { ClaudeQuestions, type Answer } from "./ClaudeQuestions";
import Conversation, { displaySpaces } from "./Conversation";
import { useDesktopNotifications } from "./DesktopNotifications";
import type { ComposerDraft, ComposerFile } from "./composerDraft";
import DictationButton from "./DictationButton";
import { HubPasswordDialog } from "./HubPassword";
import { HubSwitchAction } from "./HubSwitch";
import { label, language, t, useLanguage } from "./i18n";
import { allSpacesId, defaultSpaceId, pairURL, webPairURL, type SessionRoute } from "./links";
import { temporaryReadFailure, useTimeline, type HubLive, type ReadHealth } from "./live";
import { useReplyDraft } from "./useReplyDraft";
import { LoginSessionsDialog } from "./LoginSessions";
import { LoadMore, useListPagination } from "./ListPagination";
import { DraftPreview } from "./Media";
import { ModelPicker, ModelPickerButton, TaskModelPicker } from "./ModelPicker";
import { reasoningLabel } from "./ReasoningLevels";
import { NewProjectDialog, canCreateProject } from "./NewProject";
import { ManageBotsDialog, WorkflowDetail, WorkflowDialog } from "./Workflows";
import { WorkflowAcceptanceCard, WorkflowAcceptanceDialog } from "./WorkflowAcceptance";
import { ProjectPicker, ProjectRow } from "./ProjectPicker";
import { hasReportReference } from "./reportLinks";
import { type ReplyOutbox, useReplyOutbox } from "./replyOutbox";
import { RequestTimeoutError, hubReadTimeoutMs, timedRequest } from "./requestTimeout";
import { pendingReply, replyLabel, settledReply, type ReplyRecord } from "./replyRecords";
import { closeRoute, copyText, openRoute, replaceRoute, supportedProvider } from "./platform";
import { SessionDispatches } from "./SessionDispatches";
import { SessionProjects } from "./SessionProjects";
import { SessionChanges, SessionReports } from "./SessionReview";
import { SessionSubagents } from "./SessionSubagents";
import { HubJoinDialog } from "./HubJoinDialog";
import { SettingsDialog } from "./SettingsDialog";
import { spaceError, spaceName, SpaceDialog, type SpacePanel } from "./Spaces";
import { Action, Chip, colors, common, Dialog, Empty, Field, Notice } from "./ui";
import { useSpaces } from "./useSpaces";
import { sessionPreviewSize, useSessionPreview } from "./useSessionPreview";
import { WorkerUpdateDialog } from "./WorkerUpdates";
import { WorkerPairing } from "./WorkerPairing";

const overviewSections = { devices: "设备", sessions: "最近会话", approvals: "待审批", acceptances: "工作流验收" } as const;
type OverviewSection = keyof typeof overviewSections;
type OverviewFault = {
  error?: Error;
  attempt: number;
  progress: { started: number; retryNow: () => void } | { due: number; retry: () => void };
};

function OverviewRetry({ section, fault, switchHub, switchLabel }: {
  section: string; fault: OverviewFault; switchHub?: () => Promise<void>; switchLabel?: string;
}) {
  const [switching, setSwitching] = useState(false);
  const [switchError, setSwitchError] = useState("");
  const { error, attempt, progress } = fault;
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    const tick = setInterval(() => setNow(Date.now()), 500);
    return () => clearInterval(tick);
  }, []);
  const seconds = "started" in progress ? Math.max(0, Math.floor((now - progress.started) / 1000)) : 0;
  const reason = seconds >= 30 ? t("overviewLong", { section })
    : seconds >= 8 ? t("overviewSlow", { section })
    : !error ? t("overviewLoading", { section })
    : error instanceof RequestTimeoutError ? t("overviewTimeout", { section })
    : t("overviewFailed", { section, reason: label(errorMessage(error)) });
  const status = "started" in progress
    ? attempt ? t("overviewTrying", { attempt, seconds }) : t("overviewElapsed", { seconds })
    : t("overviewWaiting", { attempt, seconds: Math.max(1, Math.ceil((progress.due - now) / 1000)) });
  const retryNow = "retry" in progress ? progress.retry : seconds >= 30 ? progress.retryNow : undefined;
  return <View style={[common.row, styles.retryRow]}>
    {"started" in progress && <ActivityIndicator size="small" color={colors.accent} />}
    <View style={styles.pendingBody}>
      <Text style={common.muted}>{reason}</Text>
      <Text style={common.muted}>{status}</Text>
    </View>
    {retryNow && <Action compact label={t("overviewNow")} disabled={switching} onPress={retryNow} />}
    {(seconds >= 30 || attempt >= 2) && switchHub && switchLabel && <Action label={switching ? label("正在切换…") : switchLabel} disabled={switching} onPress={() => {
      setSwitching(true);
      setSwitchError("");
      switchHub().catch((error) => setSwitchError(errorMessage(error))).finally(() => setSwitching(false));
    }} />}
    {!!switchError && <Text style={common.muted}>{switchError}</Text>}
  </View>;
}

const emptyRows: never[] = [];

function keepEqual<T>(previous: T | undefined, next: T): T {
  return previous !== undefined && JSON.stringify(previous) === JSON.stringify(next) ? previous : next;
}

type Tab = "sessions" | "inbox" | "devices";
type SessionView = "recent" | "projects" | "history";
const detailTabs = [{ id: "chat", title: "对话" }, { id: "changes", title: "改动" }, { id: "reports", title: "报告" }] as const;
type Panel = "member-account" | "skills" | "dispatch" | "project" | "link" | "desktop-link" | "worker" | "settings" | "worker-updates" | "login-sessions" | "hub-password" | "hub-join" | "hub-feed" | "sharing" | "bots" | "workflows";
type HistoryPage = { filter: HistoryFilter; items: Session[]; cursor?: Session; more: boolean };
type ControlInput = Omit<Extract<Control, { kind: "steer" }>, "id"> | Omit<Extract<Control, { kind: "approve" }>, "id"> |
  Omit<Extract<Control, { kind: "answer" }>, "id"> | { kind: "stop" };
type ControlFn = (task: string, command: ControlInput) => Promise<boolean>;
const tabs: { id: Tab; title: string }[] = [
  { id: "sessions", title: "会话" }, { id: "inbox", title: "待审批" }, { id: "devices", title: "设备" },
];

function appendDictation(draft: string, transcript: string) {
  return draft.trim() ? draft + (/\s$/.test(draft) ? "" : "\n") + transcript : transcript;
}
const agentNames = new Map([["codex", "Codex"], ["claude-code", "Claude Code"], ["workbuddy", "WorkBuddy"], ["trae", "TRAE"]]);
function agentName(id: Agent = "codex") {
  return agentNames.get(id) ?? id.split("-").map((word) => word.charAt(0).toUpperCase() + word.slice(1)).join(" ");
}
function dispatchAgents(device: Device) {
  return device.dispatchAgents ?? ["codex"];
}
const states: Record<string, string> = {
  queued: "等待领单", dispatching: "已派发", claimed: "已领单", running: "运行中",
  completed: "已完成", failed: "失败", stopped: "已停止", idle: "空闲", ended: "已结束",
  unknown: "待确认", interrupted: "已中断",
};

const taskStatusLabel = (status: string) => label(states[status] ?? status);

function groupOutput(events: TimelineEvent[]): TimelineEvent[] {
  const groups: TimelineEvent[] = [];
  for (const event of events) {
    const previous = groups.at(-1);
    if (event.kind === "output" && previous?.kind === "output" &&
      !hasReportReference(previous.text) && !hasReportReference(event.text) &&
      (previous.text?.length ?? 0) + (event.text?.length ?? 0) <= 32_000) {
      groups[groups.length - 1] = { ...previous, text: (previous.text ?? "") + (event.text ?? "") };
    } else {
      groups.push(event);
    }
  }
  return groups;
}

function localTime(value: number): string {
  return value > 0 ? new Date(value).toLocaleTimeString(language(), { hour: "2-digit", minute: "2-digit", second: "2-digit" }) : "—";
}

function position(devices: Device[], deviceId: string, projectId: string, workspace?: string) {
  const device = devices.find((item) => item.id === deviceId);
  return { device: device?.name ?? deviceId.slice(0, 9),
    project: workspace || device?.projects.find((item) => item.id === projectId)?.name || (projectId === allAgentSessionsID ? label("本机会话") : projectId) };
}

function stateTone(status: string) {
  return status === "running" ? "good" : status === "completed" ? "info" : status === "failed" ? "error" : status === "unknown" ? "warn" : "neutral";
}

function sessionProgress(text?: string) {
  return displaySpaces(text ?? "").replace(/\[([^\]]+)\]\([^)]*\)/g, "$1").replace(/\*\*|`/g, "").replace(/\s+/g, " ").trim();
}

function sessionTitle(session: Session, preview = sessionProgress(session.preview)) {
  const title = sessionProgress(session.title?.trimStart().split("\n", 1)[0]);
  if (title) return title;
  if (preview) {
    const characters = Array.from(preview);
    return characters.length > 54 ? characters.slice(0, 54).join("").trimEnd() + "…" : preview;
  }
  return label("{p0} 会话 · {p1}", { p0: agentName(session.agent ?? "codex"), p1: session.reference.slice(-6) });
}

function sessionTime(timestamp: number) {
  const date = new Date(timestamp);
  const today = new Date();
  return date.toDateString() === today.toDateString()
    ? date.toLocaleTimeString(language(), { hour: "2-digit", minute: "2-digit" })
    : date.toLocaleDateString(language(), { year: date.getFullYear() === today.getFullYear() ? undefined : "numeric", month: "numeric", day: "numeric" });
}

type DashboardProps = {
  api: API; profile: Profile; route: SessionRoute | null; onRoute: (route: SessionRoute | null) => void;
  active: boolean; onExpired: () => void; onLogout: () => Promise<void>;
  hubLive?: HubLive; onReadHealth?: ReadHealth; onComposing?: (value: boolean) => void;
  hubMenu?: React.ReactNode; chooseHub: ChooseHub;
  onSwitchHub?: (route: SessionRoute | null) => Promise<void>;
};

export default function Dashboard(props: DashboardProps) {
  useLanguage();
  const { api, profile, active, onExpired, onRoute } = props;
  const replyOutbox = useReplyOutbox(api, profile.replyScope, active, onExpired);
  const spaces = useSpaces(api, profile.replyScope ?? "legacy", active, onExpired);
  const [panel, setPanel] = useState<SpacePanel | null>(null);
  const chooseSpace = (id: string) => {
    if (id === spaces.selectedId) return;
    spaces.select(id);
    replaceRoute(null);
    onRoute(null);
  };
  return <LibraryProvider key={profile.replyScope} scope={profile.replyScope} api={api} outbox={replyOutbox} active={active}>
    <SpaceDashboard key={`${api.origin}:${spaces.selectedId}`} {...props} replyOutbox={replyOutbox}
      active={active && !!spaces.item} spaces={spaces} openSpaces={setPanel} />
    {panel && spaces.list && <SpaceDialog api={api} list={spaces.list} selected={spaces.selectedId}
      entry={panel} close={() => setPanel(null)} choose={chooseSpace} changed={spaces.refresh} />}
  </LibraryProvider>;
}

function SpaceDashboard({ chooseHub, hubMenu, api: client, profile, route, onRoute, active, onExpired, onLogout, onSwitchHub, hubLive, onReadHealth, onComposing, replyOutbox, spaces, openSpaces }: DashboardProps & {
  replyOutbox: ReplyOutbox; spaces: ReturnType<typeof useSpaces>; openSpaces: (panel: SpacePanel) => void;
}) {
  const [creator, setCreator] = useState<{ id: string; name: string }>();
  const [activity, setActivity] = useState(false);
  const [archiveRevision, changedArchive] = useReducer((value: number) => value + 1, 0);
  const scope = JSON.stringify([creator?.id, archiveRevision]);
  const api = useMemo<API>(() => creator ? {
    ...client,
    history: (filter, ...rest) => client.history({ ...filter, creator: creator.id }, ...rest),
    sessionProjects: (device, signal, space) => client.sessionProjects(device, signal, space, creator.id),
  } : client, [client, creator]);
  const spaceId = spaces.legacy || spaces.item?.id === allSpacesId ? undefined : spaces.item?.id;
  const wide = useWindowDimensions().width >= 900;
  const [tab, setTab] = useState<Tab>("sessions");
  const [sessionView, setSessionView] = useState<SessionView>("recent");
  const [sidebarCollapsed, setSidebarCollapsed] = useState(false);
  const [projectDevice, setProjectDevice] = useState<string>();
  const [projectRevision, setProjectRevision] = useState(0);
  const [expandedProjects, setExpandedProjects] = useState<Set<string>>(() => new Set());
  const [historyProject, setHistoryProject] = useState<SessionProject>();
  const [historyReturn, setHistoryReturn] = useState<"recent" | "projects">("recent");
  const browsingHistory = sessionView === "history";
  const [historySource, setHistorySource] = useState<NonNullable<HistoryFilter["source"]>>("conversation");
  const [archived, setArchived] = useState(false);
  const [historyDevice, setHistoryDevice] = useState<string>();
  const [historyAgent, setHistoryAgent] = useState<Agent>();
  const [search, setSearch] = useState("");
  const searchTerm = search.trim();
  const historyFilter = useMemo<HistoryFilter>(() => ({
    archived, deviceId: historyDevice, agent: historyAgent, search: searchTerm, project: historyProject?.key, space: spaceId, source: historySource,
  }), [archived, archiveRevision, creator, historyDevice, historyAgent, searchTerm, historyProject?.key, spaceId, historySource]);
  const [historyPage, setHistoryPage] = useState<HistoryPage>();
  const [historyPending, setHistoryPending] = useState(false);
  const [historyError, setHistoryError] = useState("");
  const historyRequest = useRef<AbortController | null>(null);
  const [panel, setPanel] = useState<Panel | null>(null);
  const [loginManagement, setLoginManagement] = useState<LoginManagementAccess>();
  const canManageHub = !profile.member && profile.client === "web";
  const [deviceInfo, setDeviceInfo] = useState<DeviceOverview>();
  const [refreshRevision, refresh] = useReducer((revision: number) => revision + 1, 0);
  const deletedSessions = useRef(new Set<string>());
  const readRecent = useCallback((before: Session | undefined, signal: AbortSignal) =>
    api.history({ space: spaceId, source: "conversation" }, before, signal, sessionPreviewSize), [api, spaceId, archiveRevision]);
  const recent = useSessionPreview((before, signal) =>
    timedRequest(signal, hubReadTimeoutMs, (timeout) => readRecent(before, timeout)), onExpired, scope);
  const { updateFirst: updateRecent } = recent;
  const recentSessions = useMemo(() => recent.items?.filter((item) => !deletedSessions.current.has(item.id)),
    [recent.items, refreshRevision]);
  const listKey = sessionView === "projects" ? `projects:${projectDevice ?? ""}` : sessionView;
  const listPagination = useListPagination(listKey);
  const [pendingApprovals, setPendingApprovals] = useState<Approval[]>();
  const [acceptanceItems, setWorkflowAcceptances] = useState<WorkflowAcceptanceItem[]>();
  const workflowAcceptances = acceptanceItems ?? emptyRows;
  const [acceptanceID, setAcceptanceID] = useState<string>();
  const resolvedAcceptances = useRef(new Map<string, string>());
  const devices = deviceInfo?.devices ?? emptyRows;
  const legacySpace = spaceId ?? devices.find(d => d.workflowTasks && !d.revoked)?.spaceId ?? defaultSpaceId;
  const sessions = recentSessions ?? emptyRows;
  const approvals = pendingApprovals ?? emptyRows;
  const closeQuestions = useCallback((sessionId: string, resolved: Set<string>) => {
    setPendingApprovals((items) => {
      const remaining = items?.filter((item) => item.sessionId !== sessionId ||
        item.tool !== codexQuestionTool || !resolved.has(item.id));
      return remaining?.length === items?.length ? items : remaining;
    });
  }, []);
  const [knownAgents, setKnownAgents] = useState<Record<string, Agent[]>>();
  const deviceVersions = deviceInfo?.versions ?? profile;
  const desktopNotifications = useDesktopNotifications(api, profile.replyScope, spaces.list, deviceInfo?.devices, pendingApprovals, recent.first);
  const desktopAlertsEnabled = desktopNotifications.enabled;
  const [summary, setSummary] = useState<Session>();
  const [slowSummary, setSlowSummary] = useState<string>();
  const [presenceSync, setPresenceSync] = useState<number>();
  const [faults, setFaults] = useState<Partial<Record<OverviewSection, OverviewFault>>>({});
  const [feedback, setFeedback] = useState("");
  const hubStatus = hubLive?.status;
  const connectedAt = hubLive?.connectedAt;
  const presenceKnown = !!deviceInfo && active && !faults.devices && (!hubStatus || hubStatus === "live" && presenceSync === connectedAt);
  const expired = useRef(onExpired);
  const controlIDs = useRef(new Map<string, string>());
  useEffect(() => {
    if (!loginManagement) return;
    const timer = setTimeout(() => setLoginManagement(undefined), Math.max(0, loginManagement.expiresAt - Date.now()));
    return () => clearTimeout(timer);
  }, [loginManagement]);
  expired.current = onExpired;
  const resolveAcceptance = useCallback((id: string, candidate: string) => {
    resolvedAcceptances.current.set(id, candidate);
    setWorkflowAcceptances((items) => items?.filter((item) => item.id !== id || item.candidate !== candidate));
  }, []);
  const detail = tab === "sessions" && route;
  const mobileDetail = !!spaces.item && !wide && !!detail;
  const sidebarHidden = !!detail && (!wide || sidebarCollapsed);
  const viewingSession = !!route;
  const pollRecent = desktopAlertsEnabled || (tab === "sessions" && sessionView === "recent" && !sidebarHidden);
  const pollAcceptances = active && profile.workflowAcceptance && !mobileDetail;
  const refreshSummary = useRef<(() => void) | null>(null);
  const watchOverview = hubLive?.watchOverview;
  const refreshSpaces = spaces.refresh;
  const failures = useRef(new Map<OverviewSection, number>());
  useEffect(() => () => {
    onReadHealth?.("sessions", true);
    onReadHealth?.("acceptances", true);
  }, [onReadHealth]);
  useEffect(() => {
    if (!active && !desktopAlertsEnabled) return;
    const request = new AbortController();
    const timers: Partial<Record<OverviewSection, ReturnType<typeof setTimeout>>> = {};
    const interval = watchOverview ? 25_000 : !active ? 12_000 : viewingSession ? 6000 : 4000;
    const wake = new Map<string, () => void>();
    const pending = new Set<OverviewSection>();
    const dirty = new Set<OverviewSection>();
    const unsubscribe = watchOverview?.((sections) => {
      if (sections.includes("spaces")) refreshSpaces();
      for (const section of sections) wake.get(section)?.();
      if (sections.includes("sessions")) refreshSummary.current?.();
    });

    async function poll<T>(section: OverviewSection, read: (space: string | undefined, signal: AbortSignal) => Promise<T>,
      apply: (value: T) => void, delay = interval) {
      if (request.signal.aborted) return;
      if (pending.has(section)) return;
      pending.add(section);
      const again = () => void poll(section, read, apply, delay);
      const controller = new AbortController();
      const abort = () => controller.abort();
      request.signal.addEventListener("abort", abort);
      const started = Date.now();
      const retryNow = () => {
        if (!request.signal.aborted && !controller.signal.aborted && pending.has(section)) abort();
      };
      const progress = { started, retryNow };
      const attempt = failures.current.get(section) ?? 0;
      if (attempt) {
        setFaults((previous) => ({ ...previous, [section]: { error: previous[section]?.error, attempt, progress } }));
      } else {
        setFaults((previous) => previous[section] ? { ...previous, [section]: undefined } : previous);
      }
      const slow = !attempt ? setTimeout(() => {
        if (!request.signal.aborted) setFaults((previous) => ({ ...previous, [section]: { attempt, progress } }));
      }, 3000) : undefined;
      wake.set(section, () => {
        if (failures.current.has(section)) return;
        if (pending.has(section)) { dirty.add(section); return; }
        clearTimeout(timers[section]);
        timers[section] = setTimeout(again, 150);
      });
      try {
        const value = await timedRequest(controller.signal, hubReadTimeoutMs, (signal) => read(spaceId, signal));
        if (request.signal.aborted) return;
        apply(value);
        failures.current.delete(section);
        if (section === "sessions" || section === "acceptances") {
          onReadHealth?.(section, true);
        }
        setFaults((previous) => previous[section] ? { ...previous, [section]: undefined } : previous);
      } catch (error) {
        if (request.signal.aborted) return;
        if (error instanceof APIError && error.status === 401) {
          request.abort();
          expired.current();
          return;
        }
        if (controller.signal.aborted) {
          pending.delete(section);
          dirty.delete(section);
          failures.current.set(section, attempt + 1);
          again();
          return;
        }
        const count = (failures.current.get(section) ?? 0) + 1;
        failures.current.set(section, count);
        if (section === "sessions" || section === "acceptances") {
          onReadHealth?.(section, !temporaryReadFailure(error));
        }
        const fault = error instanceof Error ? error : new Error(errorMessage(error));
        pending.delete(section);
        dirty.delete(section);
        const backoff = count === 1 && error instanceof TypeError ? 0 : Math.min(30_000, 800 * 2 ** Math.min(count - 1, 6)) + Math.random() * 150;
        const timer = setTimeout(again, backoff);
        timers[section] = timer;
        const retry = () => {
          if (request.signal.aborted || pending.has(section) || timers[section] !== timer) return;
          clearTimeout(timer);
          again();
        };
        const progress = { due: Date.now() + backoff, retry };
        setFaults((previous) => ({ ...previous, [section]: { error: fault, attempt: count, progress } }));
        return;
      } finally {
        controller.abort();
        clearTimeout(slow);
        request.signal.removeEventListener("abort", abort);
      }
      pending.delete(section);
      timers[section] = setTimeout(again, dirty.delete(section) ? 150 : delay);
    }

    void poll("devices", api.deviceOverview, (value) => {
      setDeviceInfo((previous) => keepEqual(previous, value));
      setPresenceSync(connectedAt);
    });
    for (const section of ["sessions", "acceptances"] as const) {
      if (section === "sessions" ? pollRecent : pollAcceptances) continue;
      if (failures.current.delete(section)) {
        setFaults((previous) => ({ ...previous, [section]: undefined }));
        onReadHealth?.(section, true);
      }
    }
    if (pollRecent) void poll("sessions", (_, signal) => readRecent(undefined, signal), updateRecent);
    void poll("approvals", api.approvals, (items) => setPendingApprovals((previous) => keepEqual(previous, items)));
    if (pollAcceptances) {
      void poll("acceptances", api.workflowAcceptances, (items) => {
        const visible = items.filter((item) => resolvedAcceptances.current.get(item.id) !== item.candidate);
        setWorkflowAcceptances((previous) => keepEqual(previous, visible));
      }, watchOverview ? 30_000 : 8000);
    }
    return () => {
      unsubscribe?.();
      request.abort();
      Object.values(timers).forEach(clearTimeout);
    };
  }, [api, spaceId, active, desktopAlertsEnabled, connectedAt, viewingSession, spaces.revision, refreshSpaces, refreshRevision, pollRecent, pollAcceptances, readRecent, updateRecent, watchOverview, onReadHealth]);

  const usesAgentCatalog = (browsingHistory && !sidebarHidden && tab === "sessions") || panel === "dispatch";
  useEffect(() => {
    if (!active || !usesAgentCatalog) return;
    const request = new AbortController();
    void timedRequest(request.signal, hubReadTimeoutMs, (signal) => api.sessionAgents(spaceId, signal)).then((agents) => {
      if (!request.signal.aborted) setKnownAgents(agents);
    }).catch((error) => {
      if (!request.signal.aborted && error instanceof APIError && error.status === 401) expired.current();
    });
    return () => request.abort();
  }, [api, spaceId, active, usesAgentCatalog, spaces.revision]);

  useEffect(() => {
    if (route) {
      setTab("sessions");
      setPanel(null);
    }
  }, [route]);

  const loadHistory = useCallback(async (before?: Session) => {
    if (historyRequest.current) return;
    const request = new AbortController();
    historyRequest.current = request;
    setHistoryPending(true);
    setHistoryError("");
    if (!before) setHistoryPage(undefined);
    try {
      const { items, more } = await timedRequest(request.signal, 12_000, (signal) => api.history(historyFilter, before, signal));
      if (request.signal.aborted) return;
      setHistoryPage((previous) => {
        const earlierPages = before && previous?.filter === historyFilter ? previous.items : [];
        const combined = [...new Map([...earlierPages, ...items].map((item) => [item.id, item])).values()]
          .filter((item) => !deletedSessions.current.has(item.id));
        return { filter: historyFilter, items: combined, cursor: items.at(-1), more };
      });
    } catch (error) {
      if (request.signal.aborted) return;
      if (error instanceof APIError && error.status === 401) expired.current();
      else setHistoryError(errorMessage(error));
    } finally {
      if (historyRequest.current === request) {
        historyRequest.current = null;
        setHistoryPending(false);
      }
    }
  }, [api, historyFilter]);

  useEffect(() => {
    if (!active || tab !== "sessions" || !browsingHistory) return;
    setHistoryPending(true);
    setHistoryError("");
    const timer = setTimeout(() => void loadHistory(), 180);
    return () => {
      clearTimeout(timer);
      historyRequest.current?.abort();
      historyRequest.current = null;
    };
  }, [active, tab, browsingHistory, loadHistory, spaces.revision]);

  const routeId = route?.sessionId;
  const currentRoute = useRef(routeId);
  currentRoute.current = routeId;
  const recentSession = pollRecent ? recent.first?.find((item) => item.id === routeId && !deletedSessions.current.has(item.id)) : undefined;
  const needsSummary = active && !!routeId && !recentSession;
  const sessionDeleted = useCallback((id: string, unavailable = false) => {
    deletedSessions.current.add(id);
    setHistoryPage((previous) => previous && ({ ...previous, items: previous.items.filter((item) => item.id !== id) }));
    setSummary((previous) => previous?.id === id ? undefined : previous);
    setFeedback(unavailable ? "没有权限查看此会话" : label("会话已删除"));
    if (id === currentRoute.current && closeRoute()) onRoute(null);
    void refresh();
  }, [onRoute, refresh]);

  useEffect(() => {
    if (!needsSummary || !routeId) return;
    const request = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    let pending = false;
    let dirty = false;
    let failed = 0;
    setSlowSummary(undefined);
    const schedule = (ms: number) => {
      clearTimeout(timer);
      timer = setTimeout(() => void loop(), ms);
    };
    refreshSummary.current = () => {
      if (dirty || failed) return;
      dirty = true;
      if (!pending) schedule(750);
    };
    const loop = async () => {
      pending = true;
      dirty = false;
      let delay = 3000;
      try {
        const item = await timedRequest(request.signal, hubReadTimeoutMs, (signal) => api.summary(routeId, signal));
        if (!request.signal.aborted && item.id === routeId) {
          if (failed) {
            onReadHealth?.("summary", true);
            failed = 0;
            setSlowSummary(undefined);
          }
          setSummary((previous) => keepEqual(previous, item));
          if (watchOverview) delay = 15_000;
        }
      } catch (error) {
        if (request.signal.aborted) return;
        if (temporaryReadFailure(error)) {
          failed++;
          setSlowSummary(routeId);
          onReadHealth?.("summary", false);
          delay = Math.min(15000, 1000 * 2 ** Math.min(failed - 1, 4));
        } else {
          onReadHealth?.("summary", true);
          failed = 0;
          setSlowSummary(undefined);
        }
        if (error instanceof APIError) {
          if (error.status === 401) { expired.current(); return; }
          if (api.workspace && error.status === 403) {
            sessionDeleted(routeId, true);
            return;
          }
          if (error.status === 404) {
            delay = 950;
            try {
              const record = await api.sessionDeletion(routeId, request.signal);
              if (!request.signal.aborted && record.state === "deleted") {
                sessionDeleted(routeId);
                return;
              }
            } catch { /* The session may be waiting for its first sync. */ }
          }
        }
      }
      pending = false;
      if (!request.signal.aborted) schedule(dirty && !failed ? 750 : delay);
    };
    void loop();
    return () => {
      refreshSummary.current = null;
      request.abort();
      clearTimeout(timer);
      onReadHealth?.("summary", true);
    };
  }, [api, needsSummary, routeId, sessionDeleted, watchOverview, connectedAt, onReadHealth]);

  const select = (sessionId: string, approvalId?: string) => {
    setTab("sessions");
    const next = { sessionId, ...(approvalId ? { approvalId } : {}) };
    openRoute(next);
    onRoute(next);
  };
  const closeDetail = () => { if (closeRoute()) onRoute(null); };
  const navigate = (item: Tab) => {
    if (item !== "sessions" && route) closeDetail();
    setTab(item);
    setFeedback("");
  };
  const selectPanel = (next: Panel) => { setFeedback(""); setPanel(next); };
  const openHistory = (deviceId?: string, project?: SessionProject) => {
    if (route) closeDetail();
    if (deviceId || historyProject) {
      setHistoryDevice(deviceId);
      setHistoryAgent(undefined);
      setSearch("");
    }
    setHistoryProject(project);
    setArchived(false);
    setHistorySource("conversation");
    setHistoryReturn(project || (tab === "sessions" && sessionView === "projects") ? "projects" : "recent");
    setSessionView("history");
    navigate("sessions");
  };
  const openProjects = (deviceId: string) => {
    if (route) closeDetail();
    setProjectDevice(deviceId);
    setSessionView("projects");
    navigate("sessions");
  };
  const toggleProject = (key: string) => setExpandedProjects((previous) => {
    const next = new Set(previous);
    if (next.has(key)) next.delete(key);
    else next.add(key);
    return next;
  });
  const history = historyPage?.filter === historyFilter ? historyPage : undefined;
  const recentByID = useMemo(() => new Map((pollRecent ? recent.first : undefined)?.map((item) => [item.id, item])), [pollRecent, recent.first]);
  const historySessions = useMemo(() => {
    if (!history) return [];
    return history.items.map((item) => recentByID.get(item.id) ?? item).sort((a, b) => b.updatedAt - a.updatedAt);
  }, [history, recentByID]);
  const historyAgents = useMemo(() => {
    const agents = knownAgents
      ? historyDevice ? knownAgents[historyDevice] ?? [] : Object.values(knownAgents).flat()
      : sessions.filter((item) => !historyDevice || item.deviceId === historyDevice).map((item) => item.agent ?? "codex");
    return Array.from(new Set(agents)).sort((a, b) => agentName(a).localeCompare(agentName(b)));
  }, [knownAgents, sessions, historyDevice]);
  const session = recentSession ?? (summary?.id === routeId ? summary : undefined) ??
    sessions.find((item) => item.id === routeId) ?? historySessions.find((item) => item.id === routeId);
  const belongsElsewhere = !!spaceId && !!session?.spaceId && session.spaceId !== spaceId;
  const otherSpace = belongsElsewhere ? spaces.list?.items.find((item) => item.id === session?.spaceId) : undefined;
  const nextApproval = approvals[0];
  const approvalPlace = nextApproval ? position(devices, nextApproval.deviceId, nextApproval.projectId) : null;
  const waiting = useMemo(() => {
    const labels = new Map<string, string>();
    for (const item of approvals) {
      if (item.questions?.length) {
        const current = labels.get(item.sessionId);
        const status = questionStatus(item);
        if (current !== "待回答" && (current !== "回答未确认" || status === "待回答")) labels.set(item.sessionId, status);
      } else if (!labels.has(item.sessionId)) labels.set(item.sessionId, "待审批");
    }
    return labels;
  }, [approvals]);
  const registered = useMemo(() => supportedProvider(profile), [profile, panel]);
  const dispatchOrigin = profile.linkedDispatches && tab === "sessions" && session?.source === "manual" && !belongsElsewhere ? session.id : undefined;
  const [listMode, setListMode] = useState<ListMode>("all");
  const [organize, setOrganize] = useState<Session>();
  const sorted = useSortedSessions(api, sessions, listMode, active && !creator && !browsingHistory && sessionView === "recent", spaceId);
  const listedSessions = browsingHistory ? historySessions : sorted;
  const pairedDevices = devices.filter((device) => !device.revoked);
  const inboxCount = approvals.length + workflowAcceptances.length;
  const tabLabel = (item: typeof tabs[number]) => item.id === "inbox" && inboxCount
    ? `${label(item.title)} ${inboxCount}` : label(item.title);
  const currentSpace = spaces.item ? spaceName(spaces.item) : t(spaces.list ? "spaceSyncing" : "spacesLoading");
  const switchSpace = !spaces.legacy && <Pressable accessibilityRole="button" accessibilityLabel={t("switchSpace")}
    accessibilityHint={currentSpace} disabled={!spaces.list} onPress={() => openSpaces({ kind: "switch" })}
    style={({ pressed }) => [styles.scopeButton, styles.spaceSwitch, wide && styles.desktopSpaceSwitch, pressed && styles.scopePressed]}>
    <Text style={styles.scopeValue} numberOfLines={1}>{currentSpace}</Text>
    <Text accessible={false} style={common.muted}>⌄</Text>
  </Pressable>;
  const memberFilter = profile.memberOverview && !profile.member && <View style={styles.memberFilter}>
    <Action dense={wide} compact label={creator?.name ?? label("成员任务")} kind="quiet" selected={!!creator} onPress={() => setActivity(true)} />
    {creator && <Action dense={wide} glyph="×" label="全部会话" kind="quiet" onPress={() => setCreator(undefined)} />}
  </View>;
  const separateHistoryFilters = !wide && !!memberFilter && !!switchSpace;
  const switchLabel = label(profile.hubPair?.node === "home" ? "切换到备用线路" : "切回主线路");
  const recoverySwitch = onSwitchHub && (hubStatus === "offline" || (!spaces.item && spaces.error) ||
    (detail && slowSummary === detail.sessionId)) ?
    <HubSwitchAction title={switchLabel} onSwitch={() => onSwitchHub(route)} /> : null;
  function sectionStatus(key: OverviewSection, hasRows: boolean) {
    const fault = faults[key];
    if (!fault || (!active && !desktopAlertsEnabled)) return null;
    const { error, attempt } = fault;
    const transient = error instanceof RequestTimeoutError || (error instanceof APIError && error.status >= 500);
    if (transient && hasRows && attempt < 2) return null;
    return <OverviewRetry section={label(overviewSections[key])} fault={fault}
      switchHub={!recoverySwitch && onSwitchHub ? () => onSwitchHub(route) : undefined} switchLabel={switchLabel} />;
  }

  // Keep both the inbox and the session dialog in sync until the next Hub poll.
  function answerQueued(approval: Approval) {
    setPendingApprovals((items) => items?.map((item) => item.sessionId === approval.sessionId && item.id === approval.id
      ? { ...item, decisionState: "queued" } : item));
  }

  const sessionRows = (items: Session[], inProject = false) => (
    <View style={!inProject && styles.sessionList}>
      {items.map((item, index) => (
        <SessionRow key={item.id} item={item} organize={() => setOrganize(item)} device={devices.find((device) => device.id === item.deviceId)} presenceKnown={presenceKnown}
          divided={index > 0} waiting={waiting.get(item.id)} selected={routeId === item.id} inProject={inProject}
          open={() => { setSummary(item); select(item.id); }} />
      ))}
    </View>
  );

  async function control(task: string, command: ControlInput) {
    setFeedback("");
    const key = JSON.stringify([task, command]);
    if (controlIDs.current.size >= 40) controlIDs.current.clear();
    const id = controlIDs.current.get(key) ?? randomID("control");
    controlIDs.current.set(key, id);
    try {
      await api.control(task, { id, ...command });
      controlIDs.current.delete(key);
      setFeedback(label("已提交，等待执行机回执"));
      void refresh();
      return true;
    } catch (error) {
      if (error instanceof APIError && error.status < 500) controlIDs.current.delete(key);
      if (error instanceof APIError && error.status === 401) expired.current();
      else setFeedback(errorMessage(error));
      return false;
    }
  }

  return (
    <View style={styles.root}>
      {!mobileDetail && <View style={[styles.header, wide ? styles.desktopHeader : styles.compactHeader]}>
        {wide && detail && <Pressable accessibilityRole="button"
          accessibilityLabel={label(sidebarCollapsed ? "展开会话列表" : "收起会话列表")}
          onPress={() => setSidebarCollapsed((collapsed) => !collapsed)}
          style={({ pressed }) => [styles.panelToggle, pressed && styles.scopePressed]}>
          <View style={styles.panelIcon}><View style={[styles.panelPane, !sidebarCollapsed && styles.panelVisible]} /></View>
        </Pressable>}
        <View style={styles.brand}>
          <View style={[styles.brandMark, wide && styles.smallMark]}><Text style={styles.mark}>AT</Text></View>
          <View style={{ flexShrink: 1 }}>
            <Text testID="hub-brand" accessibilityRole="header" style={[styles.product, wide && styles.smallProduct]}>AgentTether</Text>
            <Text style={common.muted} numberOfLines={1}>
              <Text style={styles.entrance}>{profile.member?.Name ?? (profile.hubPair ? (profile.hubPair.node === "home" ? label("主线路") : label("备用线路")) : profile.client === "web" ? label("Hub 管理端") : label("手机端"))}</Text>
              {" · "}{hubStatus === "offline" ? label("Hub 重连中") : hubStatus === "connecting" ? label("正在连接 Hub…") :
                presenceKnown ? t("onlineComputers", { count: devices.filter((d) => d.online || d.peerOnline).length }) : label("正在确认电脑状态")}
            </Text>
          </View>
        </View>
        {wide && <>
          <View style={styles.navDesktop}>
            {tabs.map((item) => <Action dense key={item.id} label={tabLabel(item)}
              kind="quiet" selected={tab === item.id} onPress={() => navigate(item.id)} />)}
          </View>
          <View style={styles.desktopNavActions}>
            {switchSpace}
          </View>
        </>}
        <View style={wide ? styles.tools : common.row}>
          <Action dense={wide} label={label("派活")} kind="primary" disabled={!spaces.item || (!!profile.member && !profile.member.Grant.Rights.includes("create"))} onPress={() => selectPanel("dispatch")} />
          <Action dense={wide} label={label("设置")} kind="quiet" onPress={() => selectPanel("settings")} />
        </View>
      </View>}

      {!!feedback && <View style={styles.banner}><Notice message={feedback} /></View>}
      {recoverySwitch && <View style={[common.row, styles.banner]}>
        <Text style={common.muted}>{label(profile.hubPair?.node === "home" ? "主线路" : "备用线路")} · {label(hubStatus === "offline" ? "Hub 重连中" : "正在连接 Hub…")}</Text>
        {recoverySwitch}
      </View>}
      {!spaces.item ? <View style={styles.page}>
        <Notice message={spaces.error ? spaceError(spaces.error) : t(spaces.list ? "spaceSyncing" : "spacesLoading")} danger={!!spaces.error} />
        {!wide && !!spaces.list && switchSpace}
      </View> : <View style={[styles.content, wide && { flexDirection: "row" }]}>
        {tab === "sessions" && (
          <View style={sidebarHidden ? styles.hidden : detail ? styles.sidebar : styles.scroll}>
            <View style={[styles.listHeader]}>
              <View style={styles.listHeaderLine}>
                <View style={styles.listHeading}>
                  <Text accessibilityRole="header" style={[styles.boardTitle, wide && styles.smallProduct]} numberOfLines={1}>
                    {historyProject && browsingHistory ? historyProject.name : browsingHistory ? label("会话历史") : sessionView === "projects" ? label("项目") : label("最近会话")}
                  </Text>
                  {browsingHistory && historyProject && <Text style={common.muted} numberOfLines={1}>
                    {position(devices, historyProject.deviceId, "").device}
                  </Text>}
                </View>
                {browsingHistory ? <>
                  {!separateHistoryFilters && memberFilter}
                  {!wide && !separateHistoryFilters && switchSpace}
                  <Action dense={wide} label={historyReturn === "projects" ? label("返回项目") : label("返回最近")} compact={!wide} onPress={() => {
                    if (route) closeDetail();
                    setSessionView(historyReturn);
                  }} />
                </> : <View style={styles.listActions}>
                  {memberFilter}
                  <Action dense={wide} compact={!wide} label={label("历史记录")} kind="quiet" onPress={() => openHistory()} />
                  {sessionView === "projects" && devices.some(canCreateProject) &&
                    <Action dense={wide} label={label("新建项目")} onPress={() => selectPanel("project")} />}
                </View>}
              </View>
              {browsingHistory && separateHistoryFilters && <View style={styles.listHeaderLine}>
                {memberFilter}
                {switchSpace}
              </View>}
              {!browsingHistory && <View style={styles.listHeaderLine}>
                <View accessibilityRole="radiogroup" accessibilityLabel={label("会话")} style={styles.sessionModes}>
                  <Action dense={wide} label={label("按最新")} compact={!wide} kind="quiet" role="radio" selected={sessionView === "recent"} onPress={() => setSessionView("recent")} />
                  <Action dense={wide} label={label("按项目")} compact={!wide} kind="quiet" role="radio" selected={sessionView === "projects"} onPress={() => setSessionView("projects")} />
                </View>
                {!wide && switchSpace}
              </View>}
              {sessionView === "recent" && !sidebarHidden && sectionStatus("sessions", !!listedSessions.length)}
            </View>
            <ScrollView key={listKey} ref={listPagination.scrollView} testID="session-list-scroll" style={styles.scroll} contentContainerStyle={[styles.page, styles.board]}
              keyboardShouldPersistTaps="handled" onScroll={listPagination.onScroll} scrollEventThrottle={64}>
              {sessionView === "recent" && <ListFilters mode={listMode} change={setListMode} />}
              {browsingHistory && !historyProject && profile.member && <View style={styles.sessionModes}>
                <Action dense={wide} label="会话" selected={!archived} onPress={() => setArchived(false)} />
                <Action dense={wide} label="已归档" selected={archived} onPress={() => setArchived(true)} />
              </View>}
              {browsingHistory && !historyProject && !profile.member && <View accessibilityRole="radiogroup" accessibilityLabel={label("历史记录")} style={styles.sessionModes}>
                <Action dense={wide} label={label("会话")} compact={!wide} kind="quiet" role="radio" selected={historySource === "conversation"} onPress={() => setHistorySource("conversation")} />
                <Action dense={wide} label={label("独立派活")} compact={!wide} kind="quiet" role="radio" selected={historySource === "managed"} onPress={() => setHistorySource("managed")} />
              </View>}
              {browsingHistory && <HistoryFilters devices={devices} agents={historyAgents} deviceId={historyDevice} agent={historyAgent} projectScoped={!!historyProject}
                setDevice={(deviceId) => { setHistoryDevice(deviceId); setHistoryAgent(undefined); }} setAgent={setHistoryAgent} search={search} setSearch={setSearch} />}
              {sessionView === "recent" && nextApproval && approvalPlace && <View style={styles.pending}>
                  <View style={styles.pendingBody}>
                    <Text style={styles.pendingTitle}>{label("待处理 {count} 项", { count: approvals.length })}</Text>
                    <Text style={common.muted} numberOfLines={1}>{approvalPlace.device} / {approvalPlace.project}</Text>
                  </View>
                  <Action dense={wide} label={nextApproval.questions?.length ? label("查看问题") : label("查看审批")} onPress={() => select(nextApproval.sessionId, nextApproval.id)} />
                </View>}
              {sessionView === "projects" ? <SessionProjects key={scope} api={api} active={active && !sidebarHidden} onExpired={onExpired}
                revision={projectRevision + spaces.revision} spaceId={spaceId}
                devices={devices} deviceId={projectDevice} onDevice={setProjectDevice}
                subscribe={listPagination.subscribe}
                expanded={expandedProjects} toggle={toggleProject} collapse={() => setExpandedProjects(new Set())}
                showHistory={(project) => openHistory(project.deviceId, project)}
                renderSessions={(items) => sessionRows(items.filter((item) => !deletedSessions.current.has(item.id))
                  .map((item) => recentByID.get(item.id) ?? item).sort((a, b) => b.updatedAt - a.updatedAt), true)} /> : <>
                {browsingHistory && !!historyError && <Notice message={historyError} danger />}
                {!listedSessions.length && (browsingHistory ? !historyError : !faults.sessions) && <Empty text={(browsingHistory ? historyPending : !recentSessions)
                  ? label("正在读取会话…") : browsingHistory ? label(historySource === "managed" ? "没有符合条件的派活。" : "没有符合条件的会话。") : label("还没有最近会话。")} />}
                {!!listedSessions.length && sessionRows(listedSessions)}
                {!browsingHistory && recent.more && <LoadMore title={label("加载更早的会话")} subscribe={listPagination.subscribe}
                  active={active && !sidebarHidden} load={recent.loadMore} loading={recent.loading} error={recent.error} />}
              </>}
              {browsingHistory && (history?.more || !!historyError) && <Action
                label={historyPending ? label("正在加载…") : historyError ? label("重试") : label("加载更早的会话")} disabled={historyPending}
                onPress={() => void loadHistory(history?.cursor)} />}
            </ScrollView>
          </View>
        )}
        {detail && belongsElsewhere && <View style={styles.page}>
          <Notice message={t("sessionInAnotherSpace")} />
          {otherSpace && <Action label={t("openInSpace", { space: spaceName(otherSpace) })} onPress={() => spaces.select(otherSpace.id)} />}
          <Action label={label("返回会话")} kind="quiet" onPress={closeDetail} />
        </View>}
        {detail && !session && <View style={styles.page}>
          <Action label={label("返回会话")} kind="quiet" onPress={closeDetail} />
          <Empty text={slowSummary === detail.sessionId ? t("overviewRetry", { section: label("会话") })
            : label(profile.hubPair && detail.sessionId.startsWith("w-") ? "workflow_pair_sync_pending" : "正在读取会话…")} />
        </View>}
        {detail && !belongsElsewhere && session && (session.source === "workflow" ? (
          <WorkflowDetail key={detail.sessionId} api={api} id={session.reference} active={active} onExpired={onExpired}
            close={closeDetail} open={select} openAcceptance={() => setAcceptanceID(session.reference)} />
        ) : (
          <SessionDetail onRules={spaces.refresh} searchHint={browsingHistory ? searchTerm : ""} key={detail.sessionId} api={api} session={session} id={detail.sessionId} approvalId={detail.approvalId} devices={devices}
            onReadHealth={onReadHealth} onComposing={onComposing} switchLabel={switchLabel}
            switchHub={!recoverySwitch && onSwitchHub ? () => onSwitchHub(detail) : undefined}
            approvals={approvals.filter((a) => a.sessionId === detail.sessionId)} onAnswerQueued={answerQueued} closeQuestions={closeQuestions} active={active} onExpired={onExpired}
            hubLive={hubLive} presenceKnown={presenceKnown}
            replyOutbox={replyOutbox} onDeleted={sessionDeleted}
            onArchived={() => { closeDetail(); setSummary(undefined); changedArchive(); refresh(); }} managedFollowups={!!profile.managedFollowups}
            dispatchEnabled={!!profile.linkedDispatches}
            onDispatch={dispatchOrigin ? () => selectPanel("dispatch") : undefined}
            watchTask={(id) => desktopNotifications.watch(`t-${id}`, session?.spaceId)}
            openTask={(id) => { if (`t-${id}` !== session.id) select(`t-${id}`); else refreshSummary.current?.(); void refresh(); }}
            otherApproval={approvals.find((a) => a.sessionId !== detail.sessionId)}
            openApproval={(approval) => select(approval.sessionId, approval.id)}
            close={() => session.workflowId ? select(`w-${session.workflowId}`) : session.originSessionId ? select(session.originSessionId) : closeDetail()} control={control} />
        ))}
        {tab === "inbox" && (
          <ScrollView style={styles.scroll} contentContainerStyle={styles.page} keyboardShouldPersistTaps="handled">
            <View style={styles.listHeaderLine}>
              <Text accessibilityRole="header" style={common.section}>{label("待我处理")}</Text>
              {!wide && switchSpace}
            </View>
            {sectionStatus("approvals", !!approvals.length)}
            {sectionStatus("acceptances", !!workflowAcceptances.length)}
            {!inboxCount && !faults.approvals && !faults.acceptances && <Empty text={!pendingApprovals ? t("overviewLoading", { section: label("待审批") })
              : profile.workflowAcceptance && !acceptanceItems ? t("overviewLoading", { section: label("工作流验收") })
              : label("没有待处理的问题或审批。")} />}
            {approvals.map((approval) => (
              <ApprovalCard key={approval.sessionId + ":" + approval.id} api={api} approval={approval} devices={devices} onAnswerQueued={answerQueued}
                open={() => select(approval.sessionId, approval.id)} control={control} />
            ))}
            {workflowAcceptances.map((item) => <WorkflowAcceptanceCard key={item.id} item={item} open={() => setAcceptanceID(item.id)} />)}
          </ScrollView>
        )}
        {tab === "devices" && (
          <ScrollView style={styles.scroll} contentContainerStyle={styles.page} keyboardShouldPersistTaps="handled">
            <View style={wide ? styles.listHeaderLine : styles.deviceOverview}>
              <View style={styles.listHeaderLine}>
                <Text accessibilityRole="header" style={common.section}>{label("工作电脑")}</Text>
                {!wide && switchSpace}
              </View>
              {!profile.member && <View style={[common.row, styles.deviceMeta]}>
                <View style={common.row} testID="hub-versions">
                  <Chip>{deviceVersions.hubVersion ? `Hub v${deviceVersions.hubVersion}` : label("Hub 版本未上报")}</Chip>
                  {!!deviceVersions.latestWorkerVersion && <Chip>{label("Hub 提供 Worker v{version}", { version: deviceVersions.latestWorkerVersion })}</Chip>}
                </View>
                {profile.client !== "mobile-web" && <Action label={label("添加电脑")} onPress={() => selectPanel("worker")} />}
              </View>}
            </View>
            {sectionStatus("devices", !!pairedDevices.length)}
            {!pairedDevices.length && !faults.devices && <Empty text={!deviceInfo ? t("overviewLoading", { section: label("设备") }) : profile.member ? "暂无授权设备" : profile.client === "mobile-web" ? label("还没有接入电脑。")
              : label("还没有接入电脑。生成配对码后，在目标电脑运行 Worker 安装命令。")} />}
            {pairedDevices.map((device) => {
              const allSessions = device.projects.some((project) => project.id === allAgentSessionsID);
              const canDispatch = dispatchAgents(device).length > 0 && device.projects.some((project) => !project.observeOnly);
              const installer = device.platform === "windows" && Platform.OS === "web" && deviceVersions.windowsWorkerPackage;
              return (
              <View key={device.id} style={common.card}>
                <View style={[common.row, { justifyContent: "space-between" }]}>
                  <Text style={common.label}>{device.name}</Text>
                  <Chip tone={presenceKnown && (device.online || device.peerOnline) ? "good" : "neutral"}>
                    {!presenceKnown ? label("正在确认电脑状态") : device.online ? label("在线") : device.peerOnline ? label("另一台 Hub 在线") : device.standby ? label("备用线路就绪") : label("离线")}
                  </Chip>
                </View>
                {profile.member ? <Text style={common.muted}>{device.projects.map((p) => p.name).join(" · ") || "暂无授权项目"}</Text> : <>
                <View style={common.row}>
                  <Text style={common.muted}>{device.platform === "darwin" ? "macOS" : device.platform === "linux" ? "Linux" : "Windows"} · {canDispatch ? label("可派活") : label("待启用派活")}{allSessions ? ` · ${label("会话同步已启用")}` : ""}</Text>
                </View>
                <View style={common.row}>
                  <Chip>{device.workerVersion ? label("当前 Worker v{p0}", { p0: device.workerVersion }) : label("当前 Worker 版本未上报")}</Chip>
                  {presenceKnown && device.online && !!device.connection && <Chip>{device.connection === "tunnel" ? label("备用隧道") : label("直连 Hub")}</Chip>}
                  {presenceKnown && !device.online && device.peerOnline && device.standby && <Chip>{label("备用线路就绪")}</Chip>}
                </View>
                </>}
                {!!device.lastSeen && <Text style={common.muted}>{label("上次在线 {time}", { time: localTime(device.lastSeen * 1000) })}</Text>}
                <View style={common.row}>
                  <Action label={label("查看项目")} onPress={() => openProjects(device.id)} />
                  <Action label={label("查看会话历史")} kind="quiet" onPress={() => openHistory(device.id)} />
                  {spaces.list?.editable && spaces.list.items.length > 1 &&
                    <Action label={t("moveToSpace")} kind="quiet" onPress={() => openSpaces({ kind: "move", device })} />}
                </View>
                {!profile.member && (installer ? (
                  <View style={common.block}>
                    {!allSessions && <Text style={common.muted}>{label("在这台 Windows 电脑上解压接入包，运行 Enable-Agent-Sessions.cmd 接入会话。")}</Text>}
                    <View style={common.row}>
                      <Action label={label("下载 Windows x64 接入包{p0}", { p0: deviceVersions.windowsWorkerVersion ? ` v${deviceVersions.windowsWorkerVersion}` : "" })} onPress={() => {
                        void Linking.openURL(`${api.origin}/v1/app/installers/windows-x64.zip`).catch((error) => setFeedback(errorMessage(error)));
                      }} />
                    </View>
                  </View>
                ) : !allSessions && (
                  <Text style={common.muted}>{label("在这台电脑的最新版 Worker 上运行 observe-agents，接入全部 Agent 会话。")}</Text>
                ))}
              </View>
              );
            })}
          </ScrollView>
        )}
      </View>}

      {!wide && !mobileDetail && <View style={styles.navMobile}>{tabs.map((item) => (
        <View key={item.id} style={styles.mobileNavItem}><Action label={tabLabel(item)}
          kind="quiet" selected={tab === item.id} onPress={() => navigate(item.id)} /></View>
      ))}</View>}
      {acceptanceID && <WorkflowAcceptanceDialog key={acceptanceID} api={api} id={acceptanceID}
        close={() => setAcceptanceID(undefined)} open={select} onExpired={onExpired} onResolved={resolveAcceptance}
        switchHub={onSwitchHub ? () => onSwitchHub({ sessionId: `w-${acceptanceID}` }) : undefined} />}
      {activity && <MemberActivity api={api} selected={creator?.id} close={() => setActivity(false)}
        choose={(id, name) => { if (route) closeDetail(); setCreator(id && name ? { id, name } : undefined); setActivity(false); }} />}
      {profile.member && panel === "member-account" && <Dialog title={label("共享账号")} close={() => setPanel("settings")}>
        <MemberDashboard mode="settings" profile={profile} api={api} expire={onExpired} logout={onLogout} />
      </Dialog>}
      {panel === "hub-feed" && <HubFeed api={client} profile={profile} choose={chooseHub} open={select} active={active} close={() => setPanel(null)} />}
      {panel === "sharing" && profile.sharing && !profile.member && <Sharing api={client} close={() => setPanel("settings")} />}
      {panel === "workflows" && profile.workflows && !profile.member && <WorkflowDialog key={legacySpace} api={client}
        pair={profile.hubPair} space={legacySpace} devices={devices.filter(d => (d.spaceId ?? defaultSpaceId) === legacySpace)}
        initialPrompt="" close={() => setPanel("settings")} projectReady={() => { setProjectRevision(n => n + 1); void refresh(); }}
        done={id => { desktopNotifications.watch(id, legacySpace); setPanel(null); select(id); void refresh(); }} />}
      {panel === "bots" && profile.workflows && !profile.member && <ManageBotsDialog key={spaceId} api={client}
        space={spaceId ?? ""} devices={devices} close={() => setPanel("settings")} />}
      {organize && <MarkDialog api={api} refresh={spaces.refresh} item={organize} close={() => setOrganize(undefined)} />}
      {panel === "dispatch" && <DispatchDialog api={api} manageBots={!profile.member && !!profile.workflows}
        spaceId={spaceId ?? (dispatchOrigin ? session?.spaceId ?? defaultSpaceId : undefined)}
        originSessionId={dispatchOrigin} devices={devices} knownAgents={knownAgents} close={() => setPanel(null)}
        projectReady={() => { setProjectRevision((revision) => revision + 1); void refresh(); }}
        deviceSettings={() => { setPanel(null); navigate("devices"); }} done={(id, targetSpace) => {
          desktopNotifications.watch(`t-${id}`, targetSpace, dispatchOrigin);
          setPanel(null);
          if (!dispatchOrigin) select(`t-${id}`);
          void refresh();
        }} />}
      {panel === "project" && <NewProjectDialog api={api} devices={devices} initialDevice={projectDevice} close={() => setPanel(null)}
        onCreated={(result) => {
          setPanel(null);
          setProjectDevice(result.deviceId);
          setProjectRevision((revision) => revision + 1);
          setFeedback(label("已创建项目「{p0}」", { p0: result.project.name }));
          void refresh();
        }} />}
      {panel === "link" && <CodeDialog api={api} sharing={profile.sharing} publicOrigin={profile.mobileWebOrigin} lanOrigin={profile.lanPhoneOrigin} close={() => setPanel(null)} />}
      {panel === "desktop-link" && <CodeDialog api={api} sharing={profile.sharing} desktop publicOrigin={profile.mobileWebOrigin} close={() => setPanel(null)} />}
      {panel === "worker" && <WorkerPairing api={api} profile={profile} close={() => setPanel(null)} />}
      {panel === "hub-join" && <HubJoinDialog api={api} close={() => setPanel(null)} />}
      {panel === "skills" && <Skills api={api} close={() => setPanel("settings")} />}
      {panel === "settings" && <SettingsDialog onRules={spaces.refresh} hubMenu={hubMenu} onSkills={() => setPanel("skills")} api={api} profile={profile} provider={registered}
        onFeed={() => setPanel("hub-feed")} onSharing={profile.sharing && !profile.member ? () => setPanel("sharing") : undefined}
        onWorkflows={profile.workflows && !profile.member ? () => setPanel("workflows") : undefined}
        onBots={profile.workflows && !profile.member ? () => setPanel("bots") : undefined}
        desktopNotifications={desktopNotifications} close={() => setPanel(null)} onMemberAccount={() => setPanel("member-account")}
        onSpaces={spaces.legacy || !spaces.list ? undefined : () => { setPanel(null); openSpaces({ kind: "manage" }); }}
        onSwitchHub={onSwitchHub ? () => onSwitchHub(route) : undefined}
        onLink={canManageHub ? () => setPanel("link") : undefined} onLogout={onLogout}
        onDesktopLink={canManageHub ? () => setPanel("desktop-link") : undefined}
        onUpdates={canManageHub ? () => setPanel("worker-updates") : undefined}
        onHubJoin={canManageHub && profile.hubPair?.node === "home" ? () => setPanel("hub-join") : undefined}
        onSessions={() => setPanel("login-sessions")} onPassword={() => setPanel("hub-password")} />}
      {panel === "worker-updates" && canManageHub && <WorkerUpdateDialog api={api} devices={devices} active={active} close={() => setPanel(null)} />}
      {panel === "login-sessions" && <LoginSessionsDialog api={api} adminConsole={canManageHub} access={loginManagement} onAccessChange={setLoginManagement} active={active}
        close={() => setPanel(null)} onLogout={onLogout} />}
      {panel === "hub-password" && <HubPasswordDialog api={api} close={() => setPanel(null)} onChanged={() => setLoginManagement(undefined)} />}
    </View>
  );
}

function HistoryFilters({ devices, agents, deviceId, agent, projectScoped, setDevice, setAgent, search, setSearch }: {
  devices: Device[]; agents: Agent[]; deviceId?: string; agent?: Agent;
  projectScoped: boolean;
  setDevice: (id?: string) => void; setAgent: (agent?: Agent) => void; search: string; setSearch: (text: string) => void;
}) {
  const [picker, setPicker] = useState<"device" | "agent">();
  const device = devices.find((item) => item.id === deviceId);
  const close = () => setPicker(undefined);
  return <View style={styles.historyFilters}>
    <View style={styles.scopeRow}>
      {!projectScoped && <Pressable accessibilityRole="button" accessibilityLabel={label("筛选电脑")} onPress={() => setPicker("device")} style={[styles.scopeButton, styles.scopeFilter]}>
        <Text style={styles.scopeValue} numberOfLines={1}>{device?.name ?? "全部电脑"}</Text>
        <Text accessible={false} style={common.muted}>⌄</Text>
      </Pressable>}
      <Pressable accessibilityRole="button" accessibilityLabel={label("筛选 Agent")} onPress={() => setPicker("agent")} style={[styles.scopeButton, styles.scopeFilter]}>
        <Text style={styles.scopeValue} numberOfLines={1}>{agent ? agentName(agent) : label("全部 Agent")}</Text>
        <Text accessible={false} style={common.muted}>⌄</Text>
      </Pressable>
    </View>
    <View style={styles.searchBox}>
      <Text accessible={false} style={styles.searchIcon}>⌕</Text>
      <TextInput accessibilityLabel={label("搜索会话")} value={search} onChangeText={setSearch} autoCorrect={false} maxLength={160}
        placeholderTextColor={colors.subtle} placeholder={label("搜索标题或历史消息")} style={styles.searchInput} />
      {!!search && <Action label={label("清空搜索")} kind="quiet" onPress={() => setSearch("")} />}
    </View>
    {picker === "device" && <Dialog title={label("选择电脑")} close={close}>
      <Action label={label("全部电脑")} selected={!deviceId} onPress={() => { setDevice(); close(); }} />
      {devices.map((item) => <Action key={item.id} label={item.name} selected={deviceId === item.id}
        onPress={() => { setDevice(item.id); close(); }} />)}
    </Dialog>}
    {picker === "agent" && <Dialog title={label("选择 Agent")} close={close}>
      <Action label={label("全部 Agent")} selected={!agent} onPress={() => { setAgent(); close(); }} />
      {agents.map((item) => <Action key={item} label={agentName(item)} selected={agent === item}
        onPress={() => { setAgent(item); close(); }} />)}
    </Dialog>}
  </View>;
}

function SessionRow({ item, device, divided, waiting, selected, inProject, presenceKnown, open, organize }: {
  organize: () => void;
  item: Session; device?: Device; divided: boolean; waiting?: string; selected: boolean; inProject: boolean; presenceKnown: boolean; open: () => void;
}) {
  const preview = sessionProgress(item.preview);
  const mark = useLibrary().data.marks[item.id];
  const title = mark?.alias || sessionTitle(item, preview);
  const showPreview = !inProject && item.source !== "managed" && !!item.title && preview && !preview.startsWith(title);
  const deviceName = device?.name ?? item.deviceId.slice(0, 9);
  const agent = item.source === "workflow" ? label("工作流") : agentName(item.agent ?? "codex");
  const statusLabel = label(waiting ?? states[item.status] ?? item.status);
  const online = device?.online ?? item.online;
  const connectionLabel = online || !presenceKnown ? "" : label(device?.peerOnline ? "另一台 Hub 在线" : "离线");
  return <Pressable accessibilityRole="button" accessibilityLabel={label("打开会话 {p0}", { p0: title })}
    accessibilityState={{ selected }} accessibilityHint={`${deviceName} · ${agent} · ${statusLabel}`} onPress={open} onLongPress={organize}
    style={({ pressed }) => [styles.sessionRow, inProject && styles.projectSessionRow, divided && styles.rowDivider,
      waiting ? styles.waitingRow : item.status === "running" && styles.runningRow,
      (selected || pressed) && styles.chosenRow]}>
    <View style={styles.rowLine}>
      {(mark?.pin || mark?.star || unread(item,mark)) && <Text style={{ color: colors.accent, fontWeight: "700" }}>{mark?.pin ? "↑ " : ""}{mark?.star ? "★ " : ""}{unread(item,mark) ? "●" : ""}</Text>}
      <Text style={styles.sessionTitle} numberOfLines={1}>{title}</Text>
      <Text style={styles.sessionTime}>{sessionTime(item.updatedAt)}</Text>
    </View>
    <View style={styles.rowLine}>
      <View style={styles.sessionMeta}>
        {!inProject && <Text style={styles.sessionDevice} numberOfLines={1}>{deviceName}</Text>}
        <Text style={common.muted} numberOfLines={1}>{inProject ? "" : "· "}{item.creatorName ? item.creatorName + " · " : ""}{agent}{connectionLabel ? ` · ${connectionLabel}` : ""}</Text>
      </View>
      <Chip tone={waiting ? "warn" : stateTone(item.status)}>{statusLabel}</Chip>
    </View>
    {!!showPreview && <Text style={styles.preview} numberOfLines={1}>{preview}</Text>}
  </Pressable>;
}

function captureWebTimelinePosition(view: ComponentRef<typeof ScrollView>) {
  const node = view.getScrollableNode() as unknown as HTMLElement;
  const content = view.getInnerViewNode() as unknown as HTMLElement;
  if (!node || !content) return;
  const top = node.getBoundingClientRect().top;
  const { scrollHeight, scrollTop } = node;
  const anchors = Array.from(content.children)
    .filter((item) => item.getAttribute("data-testid") !== "timeline-controls" && item.getBoundingClientRect().bottom > top)
    .slice(0, 3)
    .map((item) => ({ item, offset: item.getBoundingClientRect().top - top }));
  return () => {
    const anchor = anchors.find(({ item }) => content.contains(item));
    if (anchor) {
      const offset = anchor.item.getBoundingClientRect().top - node.getBoundingClientRect().top;
      node.scrollTop += offset - anchor.offset;
    } else {
      node.scrollTop = scrollTop + node.scrollHeight - scrollHeight;
    }
  };
}

function SessionDetail({ onRules, searchHint, api, session, id, approvalId, devices, approvals, onAnswerQueued, closeQuestions, otherApproval, openApproval, active, onExpired, close, control, replyOutbox, onDeleted, onArchived, managedFollowups, watchTask, openTask, hubLive, presenceKnown, dispatchEnabled, onDispatch, onReadHealth, onComposing, switchHub, switchLabel }: {
  onRules: () => void; searchHint: string; api: API; session: Session | undefined; id: string; approvalId?: string; devices: Device[]; approvals: Approval[];
  closeQuestions: (sessionId: string, resolved: Set<string>) => void;
  onAnswerQueued: (approval: Approval) => void;
  otherApproval?: Approval; openApproval: (approval: Approval) => void;
  active: boolean; onExpired: () => void; close: () => void; control: ControlFn;
  managedFollowups: boolean; watchTask: (task: string) => void; openTask: (task: string) => void;
  dispatchEnabled: boolean; onDispatch?: () => void;
  replyOutbox: ReplyOutbox; onDeleted: (id: string) => void; onArchived: () => void;
  hubLive?: HubLive; presenceKnown: boolean;
  onReadHealth?: ReadHealth; onComposing?: (value: boolean) => void; switchHub?: () => Promise<void>; switchLabel: string;
}) {
  const peerOnline = !!session && !session.online && !!devices.find((device) => device.id === session.deviceId)?.peerOnline;
  const { width, height } = useWindowDimensions();
  const mobile = width < 900;
  const timeline = useTimeline(api, id, active, onExpired, hubLive, onReadHealth);
  const { items: events, status: live } = timeline;
  const composer = useReplyDraft(replyOutbox.draftScope, id);
  const { text, files: draft, model, reasoningEffort } = composer.draft;
  const { setText } = composer;
  const { data: library, mark } = useLibrary();
  const [tools, tool] = useState<Tool | "marks" | "find" | "commands" | "queue" | "quote">();
  const [markup, annotate] = useState<string>();
  const mention = useRef(false);
  const slash = useRef(false);
  const [quote, setQuote] = useState<TimelineEvent>();
  const [focus, setFocus] = useState<number>();
  const pendingJump = useRef<number | undefined>(undefined);
  const positions = useRef(new Map<number,number>());
  const plan = library.queues[id];
  const dismiss = () => { tool(undefined); setQuote(undefined); mention.current = false; };
  useEffect(() => {
    if (active && session && timeline.loaded) void mark(id, { visited: Date.now(), seen: session.updatedAt, unread: false, space: session.spaceId });
  }, [active, id, session?.updatedAt, session?.spaceId, timeline.loaded, mark]);
  function jump(seq: number) {
    // A late scroll event from prepending history can still report the old
    // bottom. Keep the selected result until the user returns to live output.
    scrollMode.current = "result";
    pendingJump.current = seq;
    restoreScroll.current = undefined;
    dialogTimeline.current = undefined;
    dismiss();
    setDetailTab("chat");
    setFocus(seq);
  }
  const [detailTab, setDetailTab] = useState<typeof detailTabs[number]["id"]>("chat");
  const [busy, setBusy] = useState(false);
  // Web drafts and pending uploads belong to the current origin. Never move
  // a reply to another Hub while the user is composing or sending it.
  const composing = busy || !!text || draft.length > 0;
  useEffect(() => {
    onComposing?.(composing);
    return () => onComposing?.(false);
  }, [onComposing, composing]);
  const [stopConfirm, setStopConfirm] = useState("");
  const [stopSending, setStopSending] = useState(false);
  const [stopError, setStopError] = useState("");
  const [stopTimedOut, setStopTimedOut] = useState(false);
  const [stopRequest, setStopRequest] = useState<{ id: string; expiresAt: number; turn: string } | null>(null);
  const [deleteConfirm, setDeleteConfirm] = useState<{ id: string; updatedAt: number }>();
  const [deletionResult, setDeletionResult] = useState<SessionDeletion>();
  const [deleteError, setDeleteError] = useState("");
  const [deleteSending, setDeleteSending] = useState(false);
  const sendingDelete = useRef(false);
  const [replyError, setReplyError] = useState("");
  const [replyFocused, setReplyFocused] = useState(false);
  const [sessionMenu, setSessionMenu] = useState(false);
  const [showDispatches, setShowDispatches] = useState(false);
  const [sendingHistory, setSendingHistory] = useState(false);
  const [copied, setCopied] = useState<string>();
  const [copyFallback, setCopyFallback] = useState("");
  const [resend, setResend] = useState<{ text: string; files: Attachment[]; saved?: ReplyRecord }>();
  const [cancelingReply, setCancelingReply] = useState<string>();
  const [resendError, setResendError] = useState("");
  const [handoffRecord, setHandoffRecord] = useState<ReplyRecord>();
  const [handoffSending, setHandoffSending] = useState(false);
  const [handoffError, setHandoffError] = useState("");
  const [models, setModels] = useState<CodexModel[]>([]);
  const [modelLoad, setModelLoad] = useState<"loading" | "ready" | "error">("loading");
  const [modelRevision, setModelRevision] = useState(0);
  const [chooseModel, setChooseModel] = useState(false);
  const [questionId, setQuestionId] = useState(approvalId);
  const sendingReply = useRef(false);
  const scroll = useRef<ComponentRef<typeof ScrollView>>(null);
  const scrollMode = useRef<"latest" | "history" | "result">("latest");
  const scrollOffset = useRef(0);
  const restoreScroll = useRef<(() => void) | undefined>(undefined);
  const dialogTimeline = useRef<(() => void) | undefined>(undefined);
  const place = session ? position(devices, session.deviceId, session.projectId, session.workspace) : null;
  const location = place ? `${place.device} / ${place.project}` : id;
  const task = session?.source === "managed" ? session.reference : null;
  const running = session?.status === "running";
  const canSteer = !api.workspace || !!session?.canReply;
  const canFollowUp = managedFollowups && (!session?.creatorId || session.canFollowUp) && !!task && !session?.workflowId && session?.status === "completed";
  const detailMounted = useRef(false);
  useEffect(() => {
    detailMounted.current = true;
    return () => { detailMounted.current = false; };
  }, []);
  const canReply = session?.source === "manual" && session.canReply;
  const textReplyOnly = !!session?.textReplyOnly;
  const sendRecords = useMemo(() => replyOutbox.records.filter((item) => item.sessionId === id)
    .sort((a, b) => b.createdAt - a.createdAt), [replyOutbox.records, id]);
  const awaitingReply = sendRecords.find(pendingReply);
  const localReply = sendRecords[0]?.status ? undefined : sendRecords[0];
  const replyNeedsUpdate = !!session?.replyNeedsUpdate;
  const codexService = session?.codexService;
  const codexReady = codexService === "desktop" || codexService === "worker";
  const waitingForCodex = !!canReply && !textReplyOnly && !!session?.online && !!codexService && !codexReady;
  const steering = running && live === "live" && !!session?.online && !awaitingReply && !replyNeedsUpdate && !textReplyOnly && !waitingForCodex && !!session.activeTurnId;
  const queueHint = canReply && presenceKnown && !session.online && !localReply && !replyNeedsUpdate
    ? label(peerOnline ? "另一台 Hub 在线，回复可排队" : "电脑离线，回复最多排队 24 小时") : "";
  const deletion = deletionResult && deletionResult.id !== session?.deletion?.id ? deletionResult : session?.deletion;
  const deletionPending = deletion?.state === "queued" || deletion?.state === "sending" || deletion?.state === "unknown";
  const composerReady = !!canReply && composer.ready && !composer.saving && !busy && !deletionPending && !deleteSending;
  const queuedLabel = !session?.online ? label("已保存，等电脑上线后发送") : waitingForCodex ? label("已保存，等待本机 Codex 就绪")
    : running ? label("已保存，等待原会话接收") : label("Hub 已保存");
  const sendLabel = busy ? label("正在保存…") : replyNeedsUpdate ? label("保存待发") : steering ? label("插话")
    : running ? label("排队下一回合") : waitingForCodex || !!awaitingReply ? label("排队发送") : label("发送回复");
  // A steering message uses the active turn. The draft selection is for the next turn only.
  const observed = useMemo(() => {
    for (let i = events.length - 1; i >= 0; i--) {
      const event = events[i];
      if (event?.kind === "turn_model" && event.model &&
          (!steering || !session?.activeTurnId || session.activeTurnId === event.turnId)) return event;
    }
    if (!steering || !session?.activeTurnId || timeline.latestModel?.turnId === session.activeTurnId) return timeline.latestModel;
  }, [events, steering, session?.activeTurnId, timeline.latestModel]);
  const showDraftModel = !!model && (mobile || !steering);
  const displayedModel = showDraftModel ? model : mobile ? undefined : observed?.model;
  const selectedModel = models.find((candidate) => candidate.id === displayedModel);
  const displayedEffort = showDraftModel ? reasoningEffort || selectedModel?.defaultReasoningEffort : mobile ? undefined : observed?.reasoningEffort;
  const draftHasImage = draft.some((file) => file.image);
  const stoppable = !!session && ["queued", "dispatching", "claimed", "running"].includes(session.status);
  const deleteDisabled = (stoppable && (session?.agent ?? "codex") === "codex") || busy || !!awaitingReply || deletionPending || deleteSending ||
    (session?.source === "manual" && !session.online);
  const stopTarget = canSteer && stoppable && session.online && !waitingForCodex ? (task ?? session.activeTurnId ?? "") : "";
  const stopReceipt = stopRequest && events.find((event) => event.kind === "session_action_result" && event.controlId === stopRequest.id);
  const stopPending = stopRequest?.turn === stopTarget && !stopTimedOut && (!stopReceipt || stopReceipt.success);
  const approvalPlace = otherApproval ? position(devices, otherApproval.deviceId, otherApproval.projectId) : null;
  const groups = useMemo(() => id.startsWith("t-") ? groupOutput(events) : events, [events, id]);
  const ordered = [...approvals].sort((a, b) => Number(b.id === approvalId) - Number(a.id === approvalId));
  const [answerDrafts, setAnswerDrafts] = useState<Record<string, Answer[]>>({});
  const questionReceipts = useMemo(() => {
    const results = new Map<string, TimelineEvent>();
    for (const event of events) {
      if (event.tool !== codexQuestionTool || !event.approvalId) continue;
      if (event.kind === "approval_closed" || event.kind === "local_approval_resolved" ||
          event.kind === "desktop_approval_result") {
        const prior = results.get(event.approvalId);
        if (!prior || (prior.kind === "desktop_approval_result" && !prior.success)) results.set(event.approvalId, event);
      }
    }
    return results;
  }, [events]);
  useEffect(() => {
    const resolved = new Set<string>();
    for (const item of approvals) {
      if (item.tool !== codexQuestionTool) continue;
      const receipt = questionReceipts.get(item.id);
      if (receipt && (receipt.kind !== "desktop_approval_result" || receipt.success)) resolved.add(item.id);
    }
    if (resolved.size) closeQuestions(id, resolved);
  }, [approvals, closeQuestions, id, questionReceipts]);
  const questions = ordered.filter((item) => item.questions?.length);
  function questionCard(item: Approval, inline = false) {
    const key = JSON.stringify([id, item.id, item.questions]);
    const shared = item.tool === codexQuestionTool ? {
      drafts: answerDrafts[key] ?? item.questions!.map(() => ({ choices: [], text: "" })),
      change: (drafts: Answer[]) => setAnswerDrafts((old) => ({ ...old, [key]: drafts })),
    } : undefined;
    return <ApprovalCard key={key} api={api} approval={item} devices={devices} control={control}
      allowFollowup={!!canReply && running && !awaitingReply && !replyNeedsUpdate}
      onFollowup={() => { setQuestionId(undefined); closeQuestions(id, new Set([item.id])); }}
      inline={inline} shared={shared} deliveryError={questionReceipts.get(item.id)?.text} onAnswerQueued={onAnswerQueued} />;
  }
  const questionCards = new Map(questions.filter((q) => q.tool === codexQuestionTool && q.remoteDecision)
    .map((q) => [q.id, questionCard(q, true)] as const));
  // An answer rejected before delivery cannot be steered after its turn ends.
  // Offer a draft only for the latest turn. Never replay an old decision.
  if (canReply && session?.status === "idle" && !awaitingReply && !questions.length && !replyNeedsUpdate) {
    let completed = "";
    for (let i = events.length - 1; i >= 0; i--) {
      const event = events[i]!;
      if (["running", "user_message", "user_reply"].includes(event.kind)) break;
      if (event.kind === "turn_completed") {
        if (completed) break;
        completed = event.turnId ?? "";
      }
      if (!completed || event.turnId !== completed || event.tool !== codexQuestionTool ||
          event.kind !== "approval" || !event.approvalId || event.questions?.length !== 1) continue;
      const receipt = questionReceipts.get(event.approvalId);
      if (receipt?.kind !== "desktop_approval_result" || receipt.success || !receipt.text?.endsWith("回答尚未发送")) continue;
      const key = JSON.stringify([id, event.approvalId, event.questions]);
      const question = event.questions[0]!.question;
      const occupied = !!text || !!draft.length;
      questionCards.set(event.approvalId, <View key={key} style={common.card} testID="codex-answer-followup">
        <Text style={common.label}>{label("原回合已结束，回答未发送")}</Text>
        <Text style={common.muted}>{label(occupied ? "请先处理输入框中的草稿" : "可将问题和回答填入输入框，核对后发送到原会话的新回合。")}</Text>
        <ClaudeQuestions questions={event.questions} shared={{
          drafts: answerDrafts[key] ?? [{ text: "", choices: [] }],
          change: (drafts) => setAnswerDrafts((old) => ({ ...old, [key]: drafts })),
        }} disabled={!composerReady || occupied} submitLabel={label("填入回复框")} submit={([answer]) => {
          if (!answer) return;
          const message = followupText(question, answer);
          if (message.length > composerTextLimit) return setReplyError(label("问题和回答过长，请缩短后再试"));
          if (composerReady && !occupied) setText(message);
        }} />
      </View>);
    }
  }
  const pendingQuestion = questions[0];
  const openQuestion = questions.find((item) => item.id === questionId && item.questions?.length);
  const permissionApprovals = ordered.filter((item) => !item.questions?.length);
  const questionLink = !!approvalId && approvalId === pendingQuestion?.id;
  const hasTimelineControls = (!!approvalId && !questionLink) || permissionApprovals.length > 0 || timeline.hasOlder;

  useEffect(() => {
    if (deleteConfirm && deleteConfirm.id === session?.deletion?.id) setDeleteConfirm(undefined);
  }, [deleteConfirm, session?.deletion?.id]);

  useLayoutEffect(() => {
    const restore = restoreScroll.current;
    restoreScroll.current = undefined;
    restore?.();
  }, [groups]);
  useLayoutEffect(() => {
    const view = scroll.current;
    if (!view || tools || detailTab !== "chat" || focus === undefined || pendingJump.current !== focus) return;
    pendingJump.current = undefined;
    if (Platform.OS === "web") {
      // A prepend can move an existing DOM node without a new layout event.
      const node = view.getScrollableNode() as unknown as HTMLElement;
      const message = node.querySelector('[data-testid="message-' + focus + '"]');
      if (message) {
        node.scrollTop += message.getBoundingClientRect().top - node.getBoundingClientRect().top - 12;
        return;
      }
    }
    view.scrollTo({ y: Math.max(0, (positions.current.get(focus) ?? 0) - 12), animated: false });
  }, [focus, tools, detailTab]);
  useLayoutEffect(() => {
    const restore = dialogTimeline.current;
    if (!restore) return;
    const frame = requestAnimationFrame(() => {
      restore();
      if (!showDispatches) dialogTimeline.current = undefined;
    });
    return () => cancelAnimationFrame(frame);
  }, [showDispatches]);
  useEffect(() => {
    setQuestionId(approvalId);
    if (approvalId) setDetailTab("chat");
  }, [approvalId]);
  useEffect(() => {
    if (approvalId && !questionLink) {
      scrollOffset.current = 0;
      scroll.current?.scrollTo({ y: 0, animated: false });
    }
  }, [approvalId, questionLink]);
  useEffect(() => {
    if (!canReply || textReplyOnly) return;
    let alive = true;
    let request: AbortController | undefined;
    let next: ReturnType<typeof setTimeout>;
    const refreshModels = async () => {
      const controller = new AbortController();
      request = controller;
      const timeout = setTimeout(() => controller.abort(), 10_000);
      setModelLoad("loading");
      try {
        const items = await api.models(id, controller.signal);
        if (!alive) return;
        setModels(items);
        setModelLoad("ready");
      } catch {
        if (alive) setModelLoad("error");
      } finally {
        clearTimeout(timeout);
        if (alive) next = setTimeout(() => void refreshModels(), 30_000);
      }
    };
    void refreshModels();
    return () => { alive = false; request?.abort(); clearTimeout(next); };
  }, [api, id, canReply, textReplyOnly, session?.online, codexService, modelRevision]);

  useEffect(() => {
    if (!stopRequest || stopReceipt) return;
    const timeout = setTimeout(() => setStopTimedOut(true), Math.max(0, stopRequest.expiresAt - Date.now()));
    return () => clearTimeout(timeout);
  }, [stopRequest, stopReceipt]);

  async function stopTurn() {
    if (!stopTarget || stopTarget !== stopConfirm || busy || stopSending || stopPending) return;
    setStopConfirm("");
    if (task) {
      await send({ kind: "stop" });
      return;
    }
    setStopSending(true);
    setStopTimedOut(false);
    setStopError("");
    setStopRequest(null);
    try {
      const result = await api.sessionAction(id, randomID("stop"), "stop", stopTarget);
      setStopRequest({ ...result, turn: stopTarget });
    } catch (error) {
      setStopError(errorMessage(error));
    } finally {
      setStopSending(false);
    }
  }

  function loadEarlier() {
    if (scrollMode.current === "latest") scrollMode.current = "history";
    const view = scroll.current;
    const anchor = Platform.OS === "web" && view ? captureWebTimelinePosition(view) : undefined;
    void timeline.loadOlder(() => {
      if (Platform.OS === "web" && view && view === scroll.current) {
        restoreScroll.current = scrollMode.current === "latest" ? anchor : captureWebTimelinePosition(view) ?? anchor;
        if (scrollMode.current === "latest") scrollMode.current = "history";
      }
    });
  }

  function followLatest() {
    if (detailTab === "chat" && !sessionMenu && !showDispatches && scrollMode.current === "latest" && (!approvalId || questionLink) && !timeline.loadingOlder) {
      scroll.current?.scrollToEnd({ animated: false });
    }
  }

  async function send(data: ControlInput, draftToSend = composer.draft) {
    if (!task || busy || sendingReply.current || (data.kind === "steer" && (!running || !session?.online || !data.text.trim()))) return;
    sendingReply.current = true;
    setBusy(true);
    try { if (await control(task, data) && data.kind === "steer") composer.clearDraft(draftToSend); }
    finally { sendingReply.current = false; setBusy(false); setStopConfirm(""); }
  }

  async function sendFollowup(current: ComposerDraft = composer.draft) {
    if (!canFollowUp || !task || !session || !current.id || !current.text.trim() || !composer.ready ||
        composer.saving || busy || deletionPending || deleteSending || sendingReply.current) return;
    sendingReply.current = true;
    setBusy(true);
    setReplyError("");
    try {
      const result = api.workspace
        ? await api.resumeMemberTask(task, current.id, session.sharedTurn ?? 0, current.text.trim())
        : await api.create({ id: `followup-${current.id}`, deviceId: session.deviceId, projectId: session.projectId,
        spaceId: session.spaceId, agent: session.agent ?? "codex", prompt: current.text.trim(), continueFrom: task });
      watchTask(result.id);
      composer.clearDraft(current);
      if (detailMounted.current) openTask(result.id);
    } catch (error) { setReplyError(label(errorMessage(error))); }
    finally { sendingReply.current = false; setBusy(false); }
  }

  async function sendReply(draftToSend: ComposerDraft = composer.draft) {
    const message = draftToSend.text.trim();
    if (!canReply || !composerReady || sendingReply.current || (!message && !draftToSend.files.length)) return;
    const targetModel = steering || textReplyOnly ? "" : draftToSend.model;
    const targetEffort = targetModel ? draftToSend.reasoningEffort : undefined;
    if (targetModel && models.length > 0) {
      const candidate = models.find((item) => item.id === targetModel);
      if (!candidate || (!candidate.images && draftToSend.files.some((file) => file.image))) {
        setReplyError(label("请为这条消息选择可用的模型"));
        return;
      }
      if (targetEffort && !candidate.reasoningEfforts?.includes(targetEffort)) {
        setReplyError(label("所选模型暂不支持这个思考级别"));
        return;
      }
    }
    sendingReply.current = true;
    setBusy(true);
    setReplyError("");
    try {
      await replyOutbox.enqueue(draftToSend.id || randomID("reply"), { sessionId: id, text: message, model: targetModel, reasoningEffort: targetEffort,
        steerOnly: steering, expectedTurnId: steering ? session?.activeTurnId ?? "" : "" }, draftToSend.files,
        replyNeedsUpdate ? label("已保存原文和附件，更新 Worker 后确认发送") : undefined);
      composer.clearDraft(draftToSend);
    } catch (error) {
      setReplyError(errorMessage(error));
    } finally {
      sendingReply.current = false;
      setBusy(false);
    }
  }

  function applyDictation(transcript: string, sendNow: boolean) {
    const message = appendDictation(text, transcript);
    if (message.length > composerTextLimit) {
      setReplyError(label("听写后字数超出上限，请缩短草稿或分段输入"));
      return;
    }
    const updated = setText(message);
    if (!updated || !sendNow) return;
    if (canFollowUp) void sendFollowup(updated);
    else if (task) void send({ kind: "steer", text: updated.text.trim() }, updated);
    else void sendReply(updated);
  }

  async function copyMessage(key: string, message: string) {
    try {
      await copyText(message);
      setCopied(key);
    } catch {
      setCopyFallback(message);
    }
  }

  function appendCodeReview(note: string) {
    if (!composer.ready || composer.saving || busy) return label("草稿暂时不可编辑，请稍后再试。");
    const separator = text.endsWith("\n\n") ? "" : text.endsWith("\n") ? "\n" : "\n\n";
    const message = text ? `${text}${separator}${note}` : note;
    if (message.length > composerTextLimit) return label("批注加上原草稿超出字数上限。");
    setText(message);
    setReplyError("");
    setDetailTab("chat");
  }

  function cancelQueued(key: string) {
    if (cancelingReply) return;
    setCancelingReply(key);
    setReplyError("");
    void replyOutbox.cancel(id, key).catch((error) => setReplyError(errorMessage(error)))
      .finally(() => setCancelingReply(undefined));
  }

  function recoveryActions(key: string, message: string, stage: ReplyStage | undefined, files?: Attachment[], detail?: string) {
    const record = sendRecords.find((item) => item.id === key);
    if ((stage === "queued" || stage === "waiting_terminal") && record) {
      return <View style={common.row}>
        {stage === "waiting_terminal" && record.status?.canHandoff && <Action label={label("接管并发送")}
          onPress={() => { setSendingHistory(false); setHandoffRecord(record); setHandoffError(""); }} />}
        <Action label={label("取消排队")} kind="quiet" disabled={!!cancelingReply} onPress={() => cancelQueued(key)} />
      </View>;
    }
    if (stage !== "expired" && stage !== "unknown" && stage !== "failed") return null;
    const terminalWasOpen = stage === "failed" && session?.agent === "claude-code" &&
      detail === "Claude Code 原会话仍在本机运行，等会话关闭后可继续";
    const retryable = (stage === "expired" || terminalWasOpen) && canReply && files !== undefined && (!!message || files.length > 0);
    if (!message && !retryable) return null;
    return <View style={common.row}>
      {!!message && <Action label={copied === key ? label("已复制") : label("复制消息")} kind="quiet" onPress={() => void copyMessage(key, message)} />}
      {retryable && <Action label={label("重新发送")} kind="quiet"
        onPress={() => { setSendingHistory(false); setResend({ text: message, files }); setResendError(""); }}
        disabled={!composerReady || replyNeedsUpdate} />}
    </View>;
  }

  async function confirmHandoff() {
    if (!handoffRecord || handoffSending) return;
    setHandoffSending(true);
    setHandoffError("");
    try {
      await replyOutbox.handoff(id, handoffRecord.id);
      setHandoffRecord(undefined);
    } catch (error) {
      setHandoffError(errorMessage(error));
    } finally {
      setHandoffSending(false);
    }
  }

  async function confirmResend() {
    if (!resend || !composerReady || replyNeedsUpdate || sendingReply.current ||
        (resend.saved?.steerOnly && (!steering || resend.saved.expectedTurnId !== session?.activeTurnId))) return;
    sendingReply.current = true;
    setBusy(true);
    setResendError("");
    try {
      if (resend.saved) {
        await replyOutbox.retry(resend.saved.id);
        setResend(undefined);
        return;
      }
      const files: DraftFile[] = resend.files.map((file) => ({
        name: file.name, size: file.size, image: imageType(file.mediaType),
        body: () => api.attachmentBytes(id, file.id),
      }));
      await replyOutbox.enqueue(randomID("reply"), {
        sessionId: id, text: resend.text, model: "", steerOnly: false, expectedTurnId: "",
      }, files);
      setResend(undefined);
      setFocus(undefined);
      scrollMode.current = "latest";
      followLatest();
    } catch (error) {
      setResendError(errorMessage(error));
    } finally {
      sendingReply.current = false;
      setBusy(false);
    }
  }

  function retrySend(record: ReplyRecord) {
    void replyOutbox.retry(record.id).catch((error) => setReplyError(errorMessage(error)));
  }

  function addFiles(files: DraftFile[]) {
    const next: ComposerFile[] = [];
    let total = draft.reduce((sum, file) => sum + file.size, 0);
    let warning = "";
    for (const file of files) {
      if (file.size < 1 || file.size > 10 * 1024 * 1024) {
        warning = "单个附件需大于 0 且不超过 10 MB";
        continue;
      }
      if (draft.length + next.length >= 6 || total + file.size > 24 * 1024 * 1024) {
        warning = "每条回复最多 6 个附件，合计不超过 24 MB";
        continue;
      }
      next.push({ ...file, id: randomID("file") });
      total += file.size;
    }
    composer.addFiles(next);
    setReplyError(warning);
  }

  async function confirmDeletion() {
    if (!deleteConfirm || deleteDisabled || sendingDelete.current) return;
    sendingDelete.current = true;
    setDeleteSending(true);
    setDeleteError("");
    const request = new AbortController();
    const timer = setTimeout(() => request.abort(), 12_000);
    try {
      const result = await api.deleteSession(id, deleteConfirm.id, deleteConfirm.updatedAt, request.signal);
      if (result.state === "deleted") {
        onDeleted(id);
      } else {
        setDeletionResult(result);
        setDeleteConfirm(undefined);
      }
    } catch (error) {
      if (error instanceof APIError && error.status === 401) {
        onExpired();
      } else {
        setDeleteError(error instanceof APIError ? errorMessage(error) : label("暂未收到 Hub 回执，可用同一个请求重试"));
      }
    } finally {
      clearTimeout(timer);
      sendingDelete.current = false;
      setDeleteSending(false);
    }
  }

  const title = library.marks[id]?.alias || (session ? sessionTitle(session) : location);
  const liveLabel = label(live === "live" ? "Hub 实时连接" : live === "offline" ? "Hub 重连中" : "正在连接 Hub…");
  const moreActions = <Action dense={!mobile} label={label("更多会话操作")} glyph="⋯" kind="quiet" onPress={() => {
    if (Platform.OS === "web" && scroll.current) dialogTimeline.current = captureWebTimelinePosition(scroll.current);
    Keyboard.dismiss();
    setSessionMenu(true);
  }} />;
  const sessionInfo = !!session && <Text style={common.muted}>{session.creatorName ? session.creatorName + " · " : ""}{location} · {agentName(session.agent)} · {label(session.source === "manual" ? "本机开启" : "远程派活")} · {label(pendingQuestion ? questionStatus(pendingQuestion) : states[session.status] ?? session.status)}
    {canReply && session.online && !replyNeedsUpdate && !running && (textReplyOnly || codexService === "desktop") ? ` · ${label("可接收回复")}` : ""}
    {canReply && session.online && codexService === "worker" ? ` · ${label("本机 Codex 已连接")}` : ""}
    {waitingForCodex ? ` · ${label(codexService === "checking" ? "正在连接本机 Codex" : "本机 Codex 未连接")}` : ""}</Text>;
  const localProject = session && devices.find(d => d.id === session.deviceId)?.projects?.find(p => p.id === session.projectId);
  const projectTools = !!session && session.source !== "workflow" && !api.workspace && !session.creatorId &&
    session.projectId !== allAgentSessionsID && !localProject?.observeOnly && !localProject?.recent;
  const canAnnotate = !!canReply && !textReplyOnly && composerReady;
  const startNotes = (uri: string) => { dismiss(); annotate(uri); };
  const sessionActions = <>
    {projectTools && <>
      <Action label={label("项目文件")} kind="quiet" onPress={() => { setSessionMenu(false); tool("files"); }} />
      {session.projectId !== defaultWorkspaceID && <Action label={label("独立终端")} kind="quiet" onPress={() => { setSessionMenu(false); tool("terminal"); }} />}
      <Action label={label("网页预览")} kind="quiet" onPress={() => { setSessionMenu(false); tool("preview"); }} />
    </>}
    {!api.workspace && session?.source === "manual" && session.agent === "codex" &&
      <Action label={label("额度快照")} kind="quiet" onPress={() => { setSessionMenu(false); tool("quota"); }} />}
    {session && <Action label={label("整理会话")} kind="quiet" onPress={() => { setSessionMenu(false); tool("marks"); }} />}
    <Action label={label("查找消息")} kind="quiet" onPress={() => { setSessionMenu(false); setDetailTab("chat"); tool("find"); }} />
    {(canReply || canFollowUp || (task && running && canSteer)) && <Action label={label("快捷指令")} kind="quiet"
      onPress={() => { setSessionMenu(false); tool("commands"); }} />}
    {canReply && <Action label={label("待发队列")} kind="quiet" onPress={() => { setSessionMenu(false); tool("queue"); }} />}
    {api.workspace && !!session && <Action label={session.archived ? "取消归档" : "归档会话"} kind="quiet"
      onPress={() => {
        setSessionMenu(false);
        void api.archive(id, !session.archived).then(onArchived).catch((error) => setReplyError(errorMessage(error)));
      }} />}
    {!!onDispatch && <Action label={label("从本会话派活")} kind="quiet" onPress={() => { setSessionMenu(false); onDispatch(); }} />}
    {dispatchEnabled && session?.source === "manual" && <Action label={label("派活记录")} kind="quiet" onPress={() => {
      if (!sessionMenu && Platform.OS === "web" && scroll.current) dialogTimeline.current = captureWebTimelinePosition(scroll.current);
      setSessionMenu(false);
      setShowDispatches(true);
    }} />}
    {(!!canReply || sendRecords.length > 0) && <Action label={label("发送记录")} kind={mobile ? "secondary" : "quiet"} onPress={() => {
      setSessionMenu(false);
      setSendingHistory(true);
    }} />}
    {!!session?.canDelete && !deletionPending && <Action
      label={session.source === "manual" && !session.online ? label(!presenceKnown || peerOnline ? "当前 Hub 暂不可删除" : "电脑离线，暂不可删除") : label("删除会话")} kind={mobile ? "danger" : "quiet"}
      disabled={deleteDisabled} onPress={() => {
        setSessionMenu(false);
        setDeleteError("");
        setDeleteConfirm({ id: randomID("delete"), updatedAt: session.updatedAt });
      }} />}
  </>;
  const reloadModels = () => setModelRevision((revision) => revision + 1);
  const modelAction = canReply && !textReplyOnly && <ModelPickerButton name={selectedModel?.name || displayedModel} effort={displayedEffort}
    compact={mobile} disabled={!composer.ready || composer.saving || busy || deletionPending || deleteSending}
    open={() => { Keyboard.dismiss(); reloadModels(); setChooseModel(true); }} />;
  const emptyModels = !session?.online ? "执行电脑离线，连接后可刷新模型列表。"
    : waitingForCodex ? (codexService === "checking" ? "正在连接本机 Codex" : "本机 Codex 未连接")
      : "等待本机 Codex 提供模型列表";
  const inputProps = {
    value: text, onChangeText: (value: string) => {
      if (value === "/" && !text && session) { slash.current = true; Keyboard.dismiss(); tool("commands"); }
      else if (projectTools && value === text + "@" && /(^|\s)@$/.test(value)) {
        setText(value); mention.current = true; Keyboard.dismiss(); tool("files");
      } else setText(value);
    }, multiline: true, maxLength: composerTextLimit,
    placeholderTextColor: colors.subtle, numberOfLines: 1,
    onFocus: mobile ? () => setReplyFocused(true) : undefined,
    onBlur: mobile ? () => setReplyFocused(false) : undefined,
    style: [styles.replyInput, mobile ? styles.mobileReplyInput : styles.desktopInput, mobile && replyFocused && !!text && styles.expandedReplyInput],
  };
  const sendAction = <Action label={sendLabel} dense={!mobile} glyph="↑" kind="primary" onPress={() => void sendReply()}
    disabled={!composerReady || (!text.trim() && (textReplyOnly || !draft.length))} />;
  const dictationTarget = task
    ? canFollowUp || session?.online ? task : ""
    : composerReady ? JSON.stringify([id, running, steering, session.activeTurnId]) : "";
  const dictation = <DictationButton desktop={!mobile} disabled={task ? busy || !composer.ready : !composerReady}
    sendTarget={dictationTarget} onDictated={applyDictation} onError={setReplyError} />;
  const reviewing = detailTab !== "chat";
  function openDetailTab(tab: typeof detailTabs[number]["id"]) {
    if (tab !== "chat") Keyboard.dismiss();
    setSessionMenu(false);
    setDetailTab(tab);
  }
  const reviewTabs = <View accessibilityRole="tablist" style={mobile ? styles.mobileReviewNav : styles.tools}>
    {detailTabs.filter((tab) => !api.workspace || (tab.id !== "reports" && (tab.id !== "changes" || !id.startsWith("s-")))).map((tab) => <Action key={tab.id} label={label(tab.title)} kind="quiet" role="tab"
      dense={!mobile} compact={mobile} selected={detailTab === tab.id} onPress={() => openDetailTab(tab.id)} />)}
  </View>;

  return (
    <View style={[styles.detail, !mobile && styles.desktopDetail]}>
      <View style={[styles.detailHeader, mobile && styles.mobileDetailHeader, mobile && height <= 600 && styles.shortDetailHeader]}>
        {mobile ? <>
          <View style={styles.mobileTitleRow}>
            <Action label={label(reviewing ? "返回对话" : session?.originSessionId ? "返回原会话" : "返回会话")} glyph="‹" kind="quiet"
              onPress={reviewing ? () => openDetailTab("chat") : close} />
            <View style={styles.mobileTitleBody}>
              <Text accessibilityRole="header" style={styles.mobileTitle} numberOfLines={1}>{title}</Text>
              <View style={styles.mobileSubtitle}>
                <Text style={[styles.mobileStatus, live === "live" && styles.liveStatus]} numberOfLines={1}>{liveLabel}</Text>
                {!!session && <Text style={styles.mobileLocation} numberOfLines={1}>· {agentName(session.agent)} · {location}</Text>}
              </View>
            </View>
            {moreActions}
          </View>
          {reviewing && reviewTabs}
        </> : <>
          <View style={styles.tools}>
            <Action dense glyph="‹" label={label(session?.originSessionId ? "返回原会话" : "返回会话")} kind="quiet" onPress={close} />
            <View style={styles.mobileTitleBody}>
              <Text accessibilityRole="header" style={styles.desktopTitle} numberOfLines={1}>{title}</Text>
              <View style={styles.mobileSubtitle}>
                <Text style={[styles.mobileStatus, live === "live" && styles.liveStatus]}>{liveLabel}</Text>
                {!!queueHint && <Text numberOfLines={1} style={[styles.mobileStatus, { flexShrink: 1 }]} testID="reply-queue-hint">· {queueHint}</Text>}
                {!!session && <Text numberOfLines={1} style={styles.mobileLocation}>· {location} · {agentName(session.agent)} · {label(pendingQuestion ? questionStatus(pendingQuestion) : states[session.status] ?? session.status)}</Text>}
              </View>
            </View>
            {reviewTabs}
            {moreActions}
          </View>
        </>}
        {!!deletion && <Notice danger={deletion.state === "failed"} message={deletion.detail ??
          (deletion.state === "queued" ? label("删除请求已提交，等待电脑接收") :
            deletion.state === "sending" ? label("正在等待本机删除结果") : deletion.state === "failed" ? label("删除失败") : label("删除结果待确认"))} />}
      </View>
      {tools === "quota" && <Quota api={api} id={id} close={dismiss} />}
      {projectTools && tools === "files" && <ProjectFiles api={api} id={id} close={dismiss}
        insert={canReply || canFollowUp || task && running && canSteer ? value => {
          if (!composer.ready || composer.saving || busy) return label("草稿暂时不可编辑，请稍后再试。");
          const before = mention.current && text.endsWith("@") ? text.slice(0,-1) : text;
          const message = before + (before && !/\s$/.test(before) ? " " : "") + value;
          if (message.length>composerTextLimit) return label("批注加上原草稿超出字数上限。");
          setText(message); setDetailTab("chat");
        } : undefined} />}
      {projectTools && tools === "terminal" && <Terminal api={api} id={id} close={dismiss} height={height} active={active} />}
      {projectTools && tools === "preview" && <BrowserPreview api={api} id={id} close={dismiss} annotate={canAnnotate ? startNotes : undefined} />}
      {!!markup && <ImageNotes uri={markup} close={() => annotate(undefined)} submit={file => {
        if (!canAnnotate) throw new Error("draft unavailable");
        addFiles([file]); annotate(undefined); setDetailTab("chat");
      }} />}
      {tools === "marks" && session && <MarkDialog api={api} refresh={onRules} item={session} close={dismiss} />}
      {tools === "find" && <FindMessages initial={searchHint} events={groups} more={timeline.hasOlder} loading={timeline.loadingOlder}
        problem={timeline.olderError} load={loadEarlier} jump={jump} close={dismiss} />}
      {tools === "commands" && session && <ShortcutDialog api={api} device={session.deviceId} project={session.projectId} agent={session.agent}
        draft={text} saveText={quote?.text} insert={value => {
          const problem = appendCodeReview(value);
          if (!problem) slash.current = false;
          return problem;
        }} close={() => {
          if (slash.current && !text) setText("/");
          slash.current = false;
          dismiss();
        }} />}
      {tools === "quote" && quote && <QuoteDialog event={quote} insert={appendCodeReview} close={dismiss} save={part => {
        setQuote({...quote,text:part}); tool("commands");
      }} />}
      {tools === "queue" && session && canReply && <QueueDialog session={session} draft={{ text, model, reasoningEffort }}
        hasFiles={!!draft.length} clear={() => composer.clearDraft(composer.draft)} close={dismiss} steering={steering}
        steer={() => { dismiss(); void sendReply(); }} />}
      {(sessionMenu || showDispatches) && <Dialog bottom={mobile}
        title={label(showDispatches ? "本会话派活" : "会话详情")} maxWidth={showDispatches ? 540 : undefined}
        bodyKey={showDispatches ? "dispatches" : "menu"} close={() => { setSessionMenu(false); setShowDispatches(false); }}>
        {showDispatches ? <SessionDispatches api={api} id={id} open={(task) => { setShowDispatches(false); openTask(task); }}
          statusLabel={taskStatusLabel} agentName={agentName} onExpired={onExpired} /> : <>
          <View style={styles.sessionMenuSummary}>
            <Text style={common.label}>{title}</Text>
            {sessionInfo}
          </View>
          {mobile && <View style={styles.sessionMenuReview}>
            {detailTabs.filter((tab) => tab.id !== "chat" && (!api.workspace || (tab.id !== "reports" && (tab.id !== "changes" || !id.startsWith("s-"))))).map((tab) => {
              const name = label(tab.id === "changes" ? "查看改动" : "查看报告");
              return <Pressable key={tab.id} accessibilityRole="button" accessibilityLabel={name}
                onPress={() => openDetailTab(tab.id)} style={({ pressed }) => [styles.sessionMenuEntry, pressed && styles.scopePressed]}>
                <Text style={common.label}>{name}</Text>
                <Text accessible={false} style={styles.sessionMenuChevron}>›</Text>
              </Pressable>;
            })}
          </View>}
          <View style={common.row}>{sessionActions}</View>
        </>}
      </Dialog>}
      {deleteConfirm && !deletionPending && !!session && <Dialog title={label("删除会话")} close={() => { if (!deleteSending) setDeleteConfirm(undefined); }}>
        <Text style={common.label} numberOfLines={3}>{sessionTitle(session)}</Text>
        <Text style={common.text}>{session.source === "manual"
          ? label("将删除「{p0}」上的 {p1} 原会话及 Hub 中的同步记录。此操作无法撤销。", { p0: place?.device ?? location, p1: agentName(session.agent) })
          : label("将删除这条远程任务及其历史记录。此操作无法撤销。")}</Text>
        {session.source === "manual" && ["workbuddy", "trae"].includes(session.agent ?? "") &&
          <Text style={common.muted}>{label("{agent} 尚在运行时，请先退出执行电脑上的终端，再确认删除。", { agent: agentName(session.agent) })}</Text>}
        {session.source === "manual" && (!session.agent || session.agent === "codex") &&
          <Text style={common.muted}>{label("Codex 会同时删除这条会话派生的子会话。")}</Text>}
        {!!deleteError && <Notice message={deleteError} danger />}
        <View style={[common.row, { justifyContent: "flex-end" }]}>
          <Action label={label("取消")} onPress={() => setDeleteConfirm(undefined)} disabled={deleteSending} />
          <Action label={deleteSending ? label("正在提交…") : label("确认删除")} kind="danger" onPress={() => void confirmDeletion()} disabled={deleteDisabled} />
        </View>
      </Dialog>}
      {otherApproval && approvalPlace && (
        <View style={[styles.detailApproval, mobile && styles.mobileApproval]} testID="cross-session-approval">
          <View style={styles.pendingBody}>
            <Text style={styles.pendingTitle}>{otherApproval.questions?.length ? label("其他会话待回答") : label("其他会话待审批")}</Text>
            <Text style={common.muted} numberOfLines={1}>{approvalPlace.device} / {approvalPlace.project}</Text>
            {!mobile && !!otherApproval.text && <Text style={common.muted} numberOfLines={1}>{otherApproval.text}</Text>}
          </View>
          <Action label={otherApproval.questions?.length ? label("查看问题") : label("查看审批")} onPress={() => openApproval(otherApproval)} />
        </View>
      )}
      {!!copyFallback && <Dialog title={label("复制消息")} close={() => setCopyFallback("")}>
        <Text style={common.muted}>{label("长按选择并复制原文。")}</Text>
        <Text selectable style={common.text}>{copyFallback}</Text>
      </Dialog>}
      {detailTab === "changes" && <SessionChanges api={api} sessionId={id}
        canDraft={!deletionPending && (!!canReply || canFollowUp || (!!task && running && canSteer))}
        append={appendCodeReview} copy={(note) => void copyMessage("code-review", note)} />}
      {detailTab === "reports" && <SessionReports api={api} sessionId={id} />}
      <ScrollView ref={scroll} testID="session-timeline" style={[styles.scroll, detailTab !== "chat" && styles.hidden]} contentContainerStyle={[styles.timeline, !mobile && styles.readingColumn]} keyboardShouldPersistTaps="handled"
        // React Native Web dismisses the keyboard on programmatic scrolls, including following the latest message.
        keyboardDismissMode={mobile && Platform.OS !== "web" ? "on-drag" : undefined}
        maintainVisibleContentPosition={Platform.OS === "web" ? undefined : { minIndexForVisible: hasTimelineControls ? 1 : 0 }}
        onLayout={followLatest}
        onScroll={({ nativeEvent }) => {
          if (detailTab !== "chat" || sessionMenu || showDispatches) return;
          const offset = Math.max(0, nativeEvent.contentOffset.y);
          const movedUp = offset < scrollOffset.current;
          scrollOffset.current = offset;
          if (movedUp && offset < 72 && timeline.hasOlder && !timeline.loadingOlder && !timeline.olderError) {
            loadEarlier();
            return;
          }
          const nearBottom = nativeEvent.contentSize.height - nativeEvent.layoutMeasurement.height - offset < 120;
          if (scrollMode.current !== "result" && (movedUp || nearBottom)) scrollMode.current = nearBottom ? "latest" : "history";
        }}
        scrollEventThrottle={32}
        onContentSizeChange={followLatest}>
        {hasTimelineControls && <View testID="timeline-controls" style={styles.timelineControls}>
          {!!approvalId && !ordered.some((a) => a.id === approvalId) && <Notice message={label("已打开通知对应的会话，请在时间线查看处理记录。")} />}
          {permissionApprovals.map((approval) => <ApprovalCard key={approval.id} api={api} approval={approval} devices={devices}
            highlighted={approval.id === approvalId} control={control} onAnswerQueued={onAnswerQueued} />)}
          {timeline.hasOlder && <View style={styles.timelineOlder}>
            <Action label={timeline.loadingOlder ? label("正在加载更早消息…") : timeline.olderError ? label("重试加载更早消息") : label("加载更早消息")}
              kind="quiet" disabled={timeline.loadingOlder} onPress={loadEarlier} />
            {!!timeline.olderError && <Notice message={timeline.olderError} danger />}
          </View>}
        </View>}
        {!events.length && (timeline.slowSince && !timeline.loaded
          ? <OverviewRetry section={t("recentMessages")} switchHub={switchHub} switchLabel={switchLabel} fault={{ attempt: 0,
            progress: { started: timeline.slowSince, retryNow: timeline.retryLoad } }} />
          : timeline.loadFailed ? <View style={common.row}>
          <Empty text={label("最近消息暂未加载，正在重试")} />
          <Action label={label("重新加载消息")} onPress={timeline.retryLoad} />
          {switchHub && <HubSwitchAction title={switchLabel} onSwitch={switchHub} />}
        </View> : <Empty text={timeline.loaded ? label("还没有会话消息。") : label("正在加载最近消息…")} />)}
        <Conversation api={api} sessionId={id} agent={session?.agent} events={groups} approvalId={approvalId} sendRecords={sendRecords} queuedLabel={queuedLabel}
          annotate={canAnnotate ? startNotes : undefined}
          position={(seq,y) => positions.current.set(seq,y)} focus={focus}
          quote={canReply || canFollowUp || (task && running && canSteer) ? event => { setQuote(event); tool("quote"); } : undefined}
          questionCards={questionCards}
          recover={(event, stage, detail) =>
            recoveryActions(event.controlId ?? String(event.seq), event.text ?? "", stage, event.attachments ?? [], detail)} />
        {!api.workspace && session?.agent === "codex" && <SessionSubagents api={api} sessionId={id} active={active && detailTab === "chat"}
          running={running} onExpired={onExpired} />}
      </ScrollView>
      {detailTab === "chat" && (focus !== undefined || !!searchHint) && <View style={common.row}>
        {!!searchHint && <Action dense label={label("查找消息")} onPress={() => tool("find")} />}
        {focus !== undefined && <Action dense label={label("回到最新")} onPress={() => {
          setFocus(undefined); scrollMode.current = "latest"; scroll.current?.scrollToEnd({ animated: false });
        }} />}
      </View>}
      {pendingQuestion && <View style={[styles.detailApproval, mobile && styles.mobileApproval]} testID={pendingQuestion.tool === codexQuestionTool ? "pending-codex-question" : "pending-claude-question"}>
        <View style={styles.pendingBody}>
          <Text style={styles.pendingTitle}>{label(pendingQuestion.tool === codexQuestionTool ? (pendingQuestion.decisionState ? questionStatus(pendingQuestion) : "Codex 等待你回答")
            : pendingQuestion.remoteDecision ? "Claude Code 等待你回答" : "Claude Code 的问题")}{questions.length > 1 ? ` · ${questions.length}` : ""}</Text>
          <Text numberOfLines={1} style={common.muted}>{pendingQuestion.questions?.[0]?.question}</Text>
        </View>
        <Action label={label("查看问题")} onPress={() => setQuestionId(pendingQuestion.id)} />
      </View>}
      {openQuestion && <Dialog title={label(openQuestion.tool === codexQuestionTool ? "Codex 的问题" : "Claude Code 的问题")} close={() => setQuestionId(undefined)}>
        {questions.filter((item) => item.tool === openQuestion.tool).map((item) => questionCard(item))}
      </Dialog>}
      {((stoppable && !queueHint) || !!stopError || (!!stopReceipt && !stopReceipt.success)) && (
        <View style={[styles.runBar, mobile && styles.mobileRunBar]} testID="session-run-bar">
          <View style={styles.runLabel}>
            {stoppable && !queueHint && <Chip tone={presenceKnown && session.online ? "good" : "neutral"}>{label(!presenceKnown ? "正在确认电脑状态" : session.online ? states[session.status] ?? session.status : peerOnline ? "另一台 Hub 在线" : "电脑离线")}</Chip>}
            {running && session.online && !stopTarget && !pendingQuestion?.remoteDecision && session.source === "manual" && session.agent === "claude-code" &&
              <Text style={common.muted}>{label("在 Claude Code 原终端按 Ctrl+C 停止当前回合")}</Text>}
            {!!stopTarget && stopConfirm === stopTarget && session?.source === "manual" && session.agent === "claude-code" &&
              <Text style={common.muted}>{label("会结束本机 Claude Code 进程并保留对话。下一条回复将继续原会话。")}</Text>}
            {!!stopError && <Notice message={stopError} danger />}
            {!!stopReceipt && !stopReceipt.success && <Notice message={label(stopReceipt.text || "停止失败")} danger />}
            {stopRequest?.turn === stopTarget && stopTimedOut && !stopReceipt && <Text style={common.muted}>{label("尚未收到停止回执")}</Text>}
          </View>
          {!!stopTarget && (stopConfirm === stopTarget ? <>
            <Action dense={!mobile} label={label("取消停止")} kind="quiet" onPress={() => setStopConfirm("")} />
            <Action dense={!mobile} label={label("确认停止")} kind="danger" onPress={() => void stopTurn()} />
          </> : <Action
            dense={!mobile} label={stopSending ? label("正在发送…") : stopPending ? (stopReceipt ? label("已请求停止") : label("等待停止回执…")) : task ? label("停止任务") : label("停止当前回合")}
            kind="danger" disabled={busy || stopSending || !!stopPending} onPress={() => setStopConfirm(stopTarget)} />)}
        </View>
      )}
      {!!canReply && (
        <View style={[styles.composer, mobile ? styles.mobileComposer : styles.desktopComposer, detailTab !== "chat" && styles.hidden]}>
          {!!replyError && <Notice message={replyError} danger />}
          {replyNeedsUpdate && <Notice message={label("Worker 需要更新。可先保存消息，更新后在发送记录里确认发送。")} />}
          {waitingForCodex && <Notice message={label("回复会保存在 Hub，等本机 Codex 就绪后发送。")} />}
          {!replyNeedsUpdate && !waitingForCodex && session.online && running && !steering &&
            <Text style={common.muted}>{label("原会话正在运行，普通回复会等当前回合结束")}</Text>}
          {!!localReply && <View style={common.row}>
            <Chip tone={localReply.problem ? "warn" : "info"}>{label(replyLabel(undefined, localReply.problem))}</Chip>
            <Text style={[common.muted, { flexShrink: 1 }]}>{localReply.problem || "连接恢复后会继续发送"}</Text>
          </View>}
          {mobile && !!queueHint && <Text testID="reply-queue-hint" style={styles.hint}>{queueHint}</Text>}
          {(!!plan || steering) && <View style={common.row}>
            <Action dense kind="quiet" label={label("待发队列") + (plan ? " · " + plan.items.length : "")} onPress={() => tool("queue")} />
            {plan && <Text style={common.muted} numberOfLines={1}>{label(plan.paused ? "已暂停" : "逐轮发送中")} · {plan.items[0]?.text.slice(0,26)}</Text>}
          </View>}
          <View testID="reply-box" accessibilityState={{ busy: composer.saving || busy }} style={[styles.replyBox, mobile ? styles.mobileReplyBox : styles.desktopReplyBox]}>
            {!!composer.error && <Notice danger message={composer.error} />}
            {composer.saving ? <Text style={common.muted}>{label("正在保存草稿附件…")}</Text> : mobile && composer.persisted && <Text style={common.muted}>{label("草稿已保存在此设备")}</Text>}
            {textReplyOnly ? <View style={mobile ? styles.mobileReplyRow : undefined}>
              <TextInput {...inputProps} accessibilityLabel={label("给原会话发指令")} editable={composer.ready && !busy && !deletionPending && !deleteSending}
                placeholder={running ? label("给下一回合留言…") : mobile ? label("回复…") : label("继续这条 {p0} 会话…", { p0: agentName(session.agent) })} />
              {mobile && dictation}
              <View style={!mobile && styles.replySendRow}>{!mobile && dictation}{sendAction}</View>
            </View> : <AttachmentPicker disabled={!composerReady} onPick={addFiles} onSend={sendReply} onError={setReplyError}>
              {(pick) => {
                const attach = <Action label={label("添加附件")} dense={!mobile} kind={mobile ? "secondary" : "quiet"} glyph="+" disabled={!composerReady} onPress={pick} />;
                const input = <TextInput {...inputProps} accessibilityLabel={label("给原会话发指令")} editable={composer.ready && !busy && !deletionPending && !deleteSending}
                  placeholder={steering ? (mobile ? `${label("插话")}…` : label("插话：给当前回合追加指令…"))
                    : running ? label("给下一回合留言…") : mobile ? label("回复…") : label("继续这条 Codex 会话…")} />;
                const files = draft.length > 0 && <ScrollView testID="reply-draft-files" style={[styles.draftList, !mobile && styles.desktopDraftList]} contentContainerStyle={common.row} keyboardShouldPersistTaps="handled">
                  {draft.map((file) => <DraftPreview annotate={canAnnotate ? startNotes : undefined} dense={!mobile} key={file.id} file={file} disabled={!composerReady} remove={() => {
                    composer.removeFile(file.id);
                    setReplyError("");
                  }} />)}
                </ScrollView>;
                return <View style={mobile ? styles.replyFields : undefined}>
                  {mobile ? <>
                    {files}
                    <View style={styles.mobileReplyRow}>{attach}{input}{dictation}{modelAction}{sendAction}</View>
                  </> : <>
                    {input}
                    {files}
                    <View style={styles.tools}>
                      {attach}
                      <View style={{ flex: 1, minWidth: 0 }}>
                        {composer.persisted && <Text numberOfLines={1} style={styles.hint}>{label("草稿已保存在此设备")}</Text>}
                      </View>
                      {modelAction}
                      {Platform.OS === "web" && width >= 1000 && <Text style={styles.hint}>Ctrl+Enter</Text>}
                      {dictation}
                      {sendAction}
                    </View>
                  </>}
                </View>;
              }}
            </AttachmentPicker>}
          </View>
          {chooseModel && <ModelPicker models={models} initialModel={model} initialEffort={reasoningEffort} inherited={observed} hasImage={draftHasImage && !steering}
            steering={steering} load={modelLoad} emptyMessage={label(emptyModels)} problem={composer.error} refresh={reloadModels}
            close={() => setChooseModel(false)} apply={(next, effort) => {
              if (!composer.chooseModel(next, effort)) return;
              setReplyError("");
              setChooseModel(false);
            }} />}
        </View>
      )}
      {sendingHistory && <Dialog title={label("发送记录")} close={() => setSendingHistory(false)}>
        {!!replyError && <Notice message={replyError} danger />}
        {!sendRecords.length && <Empty text={label("这台设备还没有发送记录。")} />}
        {sendRecords.map((record) => {
          const sent = events.find((event) => event.kind === "user_reply" && event.controlId === record.id);
          return <View key={record.id} style={common.card} testID="send-record">
          <Text style={common.text} numberOfLines={3}>{record.text || record.files.map((file) => file.name).join("、")}</Text>
          {!!record.model && <Text style={common.muted} numberOfLines={1}>
            {models.find((item) => item.id === record.model)?.name || record.model}{record.reasoningEffort ? ` · ${reasoningLabel(record.reasoningEffort)}` : ""}
          </Text>}
          <View style={common.row}>
            <Chip tone={record.problem || record.status?.state === "unknown" ? "warn" : "info"}>
              {record.status?.state === "queued" ? queuedLabel : label(replyLabel(record.status?.state, record.problem))}
            </Chip>
            <Text style={common.muted}>{sessionTime(record.createdAt)}</Text>
          </View>
          {!!(record.problem || record.status?.detail) && <Text style={common.muted}>{label(record.problem || record.status?.detail || "")}</Text>}
          {(!settledReply(record) || !!record.problem) && <View style={common.row}>
            {record.problem && !record.status
              ? <Action label={label("重新发送")} kind="quiet" disabled={!composerReady || replyNeedsUpdate || (record.steerOnly &&
                    (!steering || record.expectedTurnId !== session?.activeTurnId))}
                  onPress={() => { setSendingHistory(false); setResend({ text: record.text, files: [], saved: record }); setResendError(""); }} />
              : <Action label={record.status ? label("查询状态") : label("重试发送")} kind="quiet"
                  disabled={!record.status && replyNeedsUpdate} onPress={() => retrySend(record)} />}
          </View>}
          {recoveryActions(record.id, record.text, record.status?.state ?? (record.problem ? "failed" : undefined),
            record.files.length ? sent?.attachments : [], record.status?.detail)}
        </View>;
        })}
      </Dialog>}
      {handoffRecord && <Dialog title={label("接管 Claude Code 会话")} close={() => { if (!handoffSending) setHandoffRecord(undefined); }}>
        <Text style={common.text}>{label("本机终端空闲后，Worker 会关闭那次 Claude Code 进程，保留历史，并在原会话发送这条消息。")}</Text>
        <Text selectable style={common.muted}>{handoffRecord.text}</Text>
        {!!handoffError && <Notice message={handoffError} danger />}
        <Action label={handoffSending ? label("正在确认…") : label("确认接管并发送")} kind="primary"
          disabled={handoffSending} onPress={() => void confirmHandoff()} />
      </Dialog>}
      {resend && <Dialog title={label("重新发送到原会话")} close={() => { if (!busy) setResend(undefined); }}>
        {running && !resend.saved?.steerOnly && <Text style={common.muted}>{label("当前回合结束后，将作为下一轮回复发送。")}</Text>}
        {!!resend.text && <Text selectable style={common.text}>{resend.text}</Text>}
        {(resend.saved?.files ?? resend.files).map((file, index) => <Text key={index} style={common.muted}>{file.name}</Text>)}
        {!!resendError && <Notice message={resendError} danger />}
        <Action label={busy ? label("正在保存…") : label("确认发送")} kind="primary"
          disabled={!composerReady || replyNeedsUpdate} onPress={() => void confirmResend()} />
      </Dialog>}
      {!!task && ((running && canSteer) || canFollowUp) && (
        <View style={[styles.composer, mobile ? styles.mobileComposer : styles.desktopComposer, detailTab !== "chat" && styles.hidden]}>
          {!!replyError && <Notice message={replyError} danger />}
          {canFollowUp && <Text style={common.muted}>{api.workspace ? "在原会话和工作目录继续，保留未提交的修改。" : label("将在同一项目新建任务，带上原问题和最近输出的摘录。")}</Text>}
          <View testID="reply-box" accessibilityState={{ busy: composer.saving || busy }} style={[styles.replyBox, mobile ? styles.mobileReplyBox : styles.desktopReplyBox, mobile && styles.mobileReplyRow]}>
            <TextInput {...inputProps} editable={!busy && !deletionPending && composer.ready} accessibilityLabel={label(canFollowUp ? "继续追问" : "追加指令")}
              placeholder={canFollowUp ? label("继续追问…") : session?.agent === "claude-code" ? label("当前回合结束后发送…") : label("给当前回合追加指令…")} />
            {mobile && dictation}
            <View style={!mobile && styles.replySendRow}>
              {!mobile && dictation}
              <Action label={label(canFollowUp ? "发送追问" : "发送追加指令")} dense={!mobile} glyph="↑" kind="primary"
                onPress={() => canFollowUp ? void sendFollowup() : void send({ kind: "steer", text: text.trim() })}
                disabled={(!canFollowUp && !session?.online) || busy || !text.trim() || !composer.ready || deletionPending || deleteSending} />
            </View>
          </View>
        </View>
      )}
    </View>
  );
}

function followupText(question: string, answer: string) {
  return label("关于「{p0}」，我的回答是「{p1}」。", { p0: question, p1: answer });
}

function questionStatus(item: Approval) {
  if (item.tool !== codexQuestionTool) return "待回答";
  if (item.decisionState === "failed") return "回答未确认";
  return item.decisionState ? "待确认" : "待回答";
}

function ApprovalCard({ api, approval, devices, open, highlighted, control, onAnswerQueued, inline, shared, deliveryError, allowFollowup, onFollowup }: {
  allowFollowup?: boolean;
  onFollowup?: () => void;
  deliveryError?: string;
  inline?: boolean;
  shared?: React.ComponentProps<typeof ClaudeQuestions>["shared"];
  api: API; approval: Approval; devices: Device[]; open?: () => void; highlighted?: boolean; control: ControlFn;
  onAnswerQueued: (approval: Approval) => void;
}) {
  const [confirm, setConfirm] = useState(false);
  const [busy, setBusy] = useState(false);
  const [queued, setQueued] = useState(false);
  const [reviewAnswer, setReviewAnswer] = useState("");
  const [handoff, setHandoff] = useState<{ approval: string; role: string }>();
  const choices = approval.botChoices;
  const botRole = handoff?.approval === approval.id ? handoff.role : undefined;
  const priorDecision = approval.decisionState;
  const [failure, setFailure] = useState("");
  const place = position(devices, approval.deviceId, approval.projectId);
  if (approval.questions?.length) {
    const taskId = approval.source === "managed" && approval.remoteDecision ? approval.taskId : undefined;
    const codex = approval.tool === codexQuestionTool;
    const manualClaude = approval.source === "manual" && approval.tool === "AskUserQuestion";
    const canAnswer = approval.remoteDecision && (codex || manualClaude || !!taskId);
    const handoffTurn = manualClaude && canAnswer ? approval.claudeHandoffTurnId : undefined;
    const failed = (codex || manualClaude) && priorDecision === "failed";
    const sending = !failed && (queued || !!priorDecision);
    const fallback = codex && failed && canAnswer && allowFollowup && approval.source === "manual" &&
      deliveryError === "当前 Codex 服务未连接提问的原回合，回答尚未发送";
    const draft = shared?.drafts[0];
    const selected = draft?.text.trim() || draft?.choices.join(", ") || "";
    const reviewing = fallback && !!selected && selected === reviewAnswer;
    const queueFollowup = async () => {
      if (!reviewing || busy || sending) return;
      const message = followupText(approval.questions![0]!.question, selected);
      if (message.length > composerTextLimit) return setFailure(label("问题和回答过长，请缩短后再试"));
      setBusy(true);
      setFailure("");
      try {
        const receipt = await api.reply(approval.sessionId, "qnext-" + approval.id, message, [], "", undefined, false, "");
        if (!["queued", "waiting_terminal", "sending", "received", "accepted", "completed"].includes(receipt.state)) {
          return setFailure(receipt.detail || label("已转为普通回复，请查看发送记录"));
        }
        onFollowup?.();
      } catch (err) {
        setFailure(errorMessage(err));
      } finally {
        setBusy(false);
      }
    };
    const answer = async (answers: string[]) => {
      const first = answers[0];
      if (!first || !canAnswer || busy || sending) return;
      setFailure("");
      setBusy(true);
      try {
        if (codex || manualClaude) {
          const result = codex
            ? await api.answerCodexQuestion(approval.sessionId, approval.id, first)
            : await api.answerClaudeQuestion(approval.sessionId, approval.id, answers, handoffTurn);
          if (result.queued) onAnswerQueued(approval);
        } else if (taskId) {
          setQueued(await control(taskId, { kind: "answer", approvalId: approval.id, answers }));
        }
      } catch (error) {
        setFailure((manualClaude || codex) && error instanceof APIError && error.status === 409
          ? label("问题已处理、已过期或回答方式有变，请重新核对原会话。") : errorMessage(error));
      } finally {
        setBusy(false);
      }
    };
    return <View style={common.card} testID={inline ? "inline-question" : codex ? "codex-question-card" : "claude-question-card"}>
      <View style={[common.row, { justifyContent: "space-between" }]}>
        <Text style={[common.label, { flexShrink: 1 }]}>{inline ? label("Codex 提问") : place.device + " / " + place.project}</Text>
        <Chip tone={sending ? "info" : "warn"}>{label(sending ? "待确认" : codex && failed ? "回答未确认" : canAnswer ? (handoffTurn ? "需接管" : "待回答")
          : codex ? "请在 Codex 中回答" : "仅供查看")}</Chip>
      </View>
      {manualClaude && !canAnswer && !sending && <Notice message={label("这个问题暂时只能在原终端回答。下次可通过「派活」启动 Claude Code，在这里回答。")} />}
      <ClaudeQuestions shared={shared} submitLabel={fallback ? label("重试原回合") : undefined} key={JSON.stringify([canAnswer, handoffTurn, approval.questions])} questions={approval.questions}
        handoff={!!handoffTurn} submit={canAnswer ? (answers) => void answer(answers) : undefined}
        disabled={busy || sending} />
      {fallback && <View style={{ gap: 6 }}>
        <Text style={common.muted}>{label("当前回合无法接收回答。可以等它结束后，在同一会话发送新消息，最多排队 15 分钟。")}</Text>
        {reviewing && <Text selectable style={common.label}>{followupText(approval.questions[0]!.question, selected)}</Text>}
        <View style={common.row}>
          {reviewing && <Action label={label("取消")} disabled={busy} onPress={() => setReviewAnswer("")} />}
          <Action label={label(reviewing ? "确认排队发送" : "排队到下一回合")} kind="primary" disabled={!selected || busy}
            onPress={() => reviewing ? void queueFollowup() : setReviewAnswer(selected)} />
        </View>
      </View>}
      {!!failure && <Notice message={failure} danger />}
      {failed && !fallback && !failure && !busy && <Notice message={label(codex ? deliveryError || "Codex 未确认回答，请检查原回合或稍后重试"
        : "Claude Code 未确认回答，请检查原会话后再试。")} danger />}
      {sending && <Text style={common.muted}>{label("已提交，等待原会话接收")}</Text>}
      {open && <View style={common.row}><Action label={label("打开对应会话")} onPress={open} /></View>}
    </View>;
  }
  const decide = async (decision: "accept" | "decline") => {
    if (!approval.remoteDecision || busy || queued || priorDecision) return;
    setFailure("");
    setBusy(true);
    try {
      if (approval.taskId) {
        await control(approval.taskId, { kind: "approve", decision, approvalId: approval.id, botRole: decision === "accept" ? botRole : undefined });
      } else {
        await api.desktopDecision(approval.sessionId, approval.id, decision);
        setQueued(true);
      }
    } catch (error) {
      setFailure(errorMessage(error));
    } finally {
      setBusy(false);
      setConfirm(false);
    }
  };
  return (
    <View style={[common.card, highlighted && styles.chosenCard]}>
      <View style={[common.row, { justifyContent: "space-between" }]}>
        <Text style={common.label}>{place.device} / {place.project}</Text>
        <Chip tone="warn">{approval.remoteDecision ? label("待远程审批") : label("回本机审批")}</Chip>
      </View>
      {!!approval.text && <Text selectable style={common.code}>{approval.text}</Text>}
      {!!choices?.length && approval.remoteDecision && !priorDecision && !queued && approval.canApprove && <>
        <Text style={common.label}>{label("本次交给")}</Text>
        <View style={common.row}>
          {choices.map((item, index) => <Action dense key={item.role} disabled={busy}
            selected={botRole ? botRole === item.role : index === 0}
            label={item.role === "_current" ? label("当前 Agent") : item.name} onPress={() => {
              setHandoff(index ? { approval: approval.id, role: item.role } : undefined);
              setConfirm(false);
            }} />)}
        </View>
      </>}
      {!approval.liveStatus && <Text style={common.muted}>{label("有效至 {time}", { time: localTime(approval.expiresAt) })}</Text>}
      {!!failure && <Notice message={failure} danger />}
      {priorDecision === "failed" ? <Notice message={label("原会话未确认这个决定，请打开会话检查当前状态。")} danger />
        : (queued || priorDecision) && <Text style={common.muted}>{label("等待原会话确认")}</Text>}
      <View style={common.row}>
        {open && <Action label={label("打开对应会话")} onPress={open} />}
        {approval.remoteDecision && !queued && !priorDecision && <>
          <Action label={label("拒绝")} kind="danger" disabled={busy} onPress={() => void decide("decline")} />
          {approval.canApprove && (confirm ? <Action label={label("确认批准")} kind="primary" disabled={busy} onPress={() => void decide("accept")} />
            : <Action label={approval.taskId ? label("批准") : label("批准一次")} onPress={() => setConfirm(true)} disabled={busy} />)}
          {confirm && <Action label={label("取消")} kind="quiet" onPress={() => setConfirm(false)} disabled={busy} />}
        </>}
      </View>
    </View>
  );
}

function DispatchDialog({ api, manageBots, spaceId, originSessionId, devices, knownAgents, close, deviceSettings, projectReady, done }: {
  api: API; manageBots: boolean; spaceId?: string; originSessionId?: string; devices: Device[]; knownAgents?: Record<string, Agent[]>; close: () => void;
  deviceSettings: () => void; projectReady: () => void; done: (id: string, space?: string) => void;
}) {
  const member = api.workspace;
  const mobile = useWindowDimensions().width < 900;
  const options = devices.filter((device) => !device.revoked && (!spaceId || (device.spaceId ?? defaultSpaceId) === spaceId));
  const ready = options.filter((device) => dispatchAgents(device).length > 0 && device.projects.some((project) => !project.observeOnly));
  const initial = ready.find((device) => device.online) ?? ready.find((device) => device.standby || device.peerOnline) ?? ready[0] ?? options[0];
  const [deviceId, setDevice] = useState(initial?.id ?? "");
  const device = deviceId ? options.find((item) => item.id === deviceId) : initial;
  const targetSpace = spaceId ?? device?.spaceId;
  const workflowSpace = targetSpace ?? (device ? defaultSpaceId : undefined);
  useEffect(() => { if (!deviceId && initial) setDevice(initial.id); }, [deviceId, initial]);
  const [agentId, setAgent] = useState("");
  const [projectId, setProject] = useState("");
  const [botPanel, setBotPanel] = useState<"rules" | "bots">();
  const [projectPanel, setProjectPanel] = useState<"pick" | "create" | null>(null);
  const [created, setCreated] = useState<ProjectCreation | null>(null);
  const projects = device?.projects.filter((item) => !item.observeOnly) ?? [];
  if (created && created.deviceId === device?.id && !projects.some((item) => item.id === created.project.id)) {
    projects.push(created.project);
  }
  useEffect(() => {
    if (created && devices.some((item) => item.id === created.deviceId && item.projects.some((project) => project.id === created.project.id))) {
      setCreated(null);
    }
  }, [created, devices]);
  const project = projectId ? projects.find((item) => item.id === projectId) : projects.length === 1 ? projects[0] : undefined;
  const runnable = device ? dispatchAgents(device) : [];
  const agent = agentId ? runnable.find((item) => item === agentId) : runnable[0];
  const [shortcuts, showShortcuts] = useState(false);
  const [choosingModel, setChoosingModel] = useState(false);
  const [selection, setSelection] = useState<{ target: string; value: WorkflowModel }>();
  const target = JSON.stringify([workflowSpace, device?.id, agent]);
  const chosen = selection?.target === target ? selection.value : undefined;
  const unavailable = (!member && device ? knownAgents?.[device.id] ?? [] : []).filter((item) => !runnable.includes(item));
  const [prompt, setPrompt] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const shared = useMemberDispatch(member, device?.id ?? "", busy);
  const plan = useBotDispatch(api, { spaceId: workflowSpace ?? "", deviceId: device?.id ?? "", agent: agent ?? "", projectId: project?.id ?? "" },
    !!device?.botDispatch && !!agent && !!projects.length && (member ? shared.rights.includes("create") && shared.rights.includes("useBot") : manageBots),
    prompt, busy, manageBots ? rules => setBotPanel(rules ? "rules" : "bots") : undefined);
  const request = useRef<{ key: string; id: string } | null>(null);

  async function send(value = prompt) {
    const text = value.trim();
    if (!device || !agent || !project || !text || busy) return;
    setBusy(true);
    setError("");
    try {
      const bot = await plan.pick(text);
      if (member) {
        const result = await api.memberAction({
          Action: "create", Device: device.id, Agent: agent, Project: project.id, Prompt: text,
          ...chosen, ...shared.payload, Bot: bot,
        });
        if (!result?.id) throw new Error("未收到共享任务编号");
        done(result.id, targetSpace);
        return;
      }
      const key = JSON.stringify([target, project.id, chosen, text, bot]);
      if (request.current?.key !== key) request.current = { key, id: randomID("task") };
      const result = await api.create({ id: request.current.id, deviceId: device.id, spaceId: targetSpace, originSessionId, agent, projectId: project.id, prompt: text, bot, ...chosen });
      done(result.id, targetSpace);
    } catch (error) { setError(spaceError(error)); }
    finally { setBusy(false); }
  }
  function applyDictation(transcript: string, sendNow: boolean) {
    const message = appendDictation(prompt, transcript);
    if (message.length > composerTextLimit) {
      setError(label("听写后字数超出上限，请缩短草稿或分段输入"));
      return;
    }
    setPrompt(message);
    if (sendNow) void send(message);
  }
  const chooseProject = (id: string) => {
    setProject(id);
    setError("");
    setProjectPanel(null);
  };

  if (choosingModel && device && agent && workflowSpace) {
    return <TaskModelPicker key={target} api={api} space={workflowSpace} device={device.id} agent={agent}
      value={chosen} close={() => setChoosingModel(false)} apply={(value) => {
        setAgent(agent);
        setSelection(value ? { target, value } : undefined);
        setChoosingModel(false);
        setError("");
      }} />;
  }
  if (botPanel && manageBots && workflowSpace) {
    const available = options.filter(item => (item.spaceId ?? defaultSpaceId) === workflowSpace);
    return <ManageBotsDialog key={workflowSpace} api={api} space={workflowSpace} devices={available}
      initialDevice={device?.id} initialAgent={agent} initialProject={project?.id} initialRules={botPanel === "rules"}
      close={() => { setBotPanel(undefined); plan.refresh(); }} />;
  }
  if (projectPanel === "create" && device) return <NewProjectDialog api={api} devices={devices} initialDevice={device.id} fixedDevice
    close={() => setProjectPanel("pick")} onCreated={(result) => {
      setCreated(result);
      chooseProject(result.project.id);
      projectReady();
    }} />;
  if (projectPanel === "pick" && device) return <ProjectPicker device={device} projects={projects} selected={project?.id}
    close={() => setProjectPanel(null)} choose={chooseProject} create={!member && canCreateProject(device) ? () => setProjectPanel("create") : undefined} />;

  return <Dialog title={label(originSessionId ? "从本会话派活" : "给电脑派活")} close={close}
    footer={<Action label={label("发送任务")} kind="primary" onPress={() => void send()}
      disabled={busy || !plan.valid || !device || !agent || !project || !prompt.trim()} />}>
    <View style={common.block}>
      {!options.length && <Empty text={member ? "当前空间没有已授权的电脑。" : label("先在设备页接入一台电脑。")} />}
      {!!options.length && <>
        <Text style={common.label}>{label("电脑")}</Text>
        <View style={common.row}>{options.map((item) => <Action key={item.id} selected={device?.id === item.id}
          label={item.online || item.standby || item.peerOnline ? item.name : label("{p0} · 离线", { p0: item.name })}
          onPress={() => {
            if (device?.id === item.id) return;
            shared.reset();
            setDevice(item.id);
            setSelection(undefined);
            setAgent("");
            setProject("");
            setError("");
          }} disabled={busy} />)}</View>
        {!!device && <>
          <Text style={common.label}>{label("执行 Agent")}</Text>
          <View style={common.row}>
            {runnable.map((item) => <Action key={item} role="radio" selected={agent === item} label={agentName(item)}
              onPress={() => { if (item !== agent) setSelection(undefined); setAgent(item); setError(""); }} disabled={busy} />)}
          </View>
          {!!agent && <View style={common.row}>
            <Text style={common.label}>{label("模型")}</Text>
            <Action selected={!!chosen} label={chosen ? [chosen.model, chosen.reasoningEffort && reasoningLabel(chosen.reasoningEffort)].filter(Boolean).join(" · ") : label("Agent 默认")}
              disabled={busy} onPress={() => { Keyboard.dismiss(); setChoosingModel(true); }} />
          </View>}
          {!runnable.length && <Notice message={member ? "这台电脑没有已授权且可用的 Agent，请联系 Hub 所有者。" : label("这台电脑未检测到可派活的 Agent。")} />}
          {!!unavailable.length && <Text style={common.muted}>{unavailable.map(agentName).join("、")} {label("暂不可在这台电脑派活。")}</Text>}
          <Text style={common.label}>{label("项目")}</Text>
          <ProjectRow name={project?.name ?? "选择项目"}
            detail={project?.id === defaultWorkspaceID ? label("在 AgentTether 的专用目录里执行") : project?.location}
            onPress={() => setProjectPanel("pick")} disabled={busy || (!projects.length && !canCreateProject(device))} />
        </>}
        {!!device && <>
          {plan.controls}
          {member && !!agent && !!projects.length && shared.controls}
          {!device.online && <Text style={common.muted}>{label("任务会在电脑上线后执行。")}</Text>}
          {project && <View style={common.row}>
            <Action dense label={label("快捷指令")} kind="quiet" onPress={() => showShortcuts(true)} />
            {shortcuts && <ShortcutDialog api={api} device={device.id} project={project.id} agent={agent} draft={prompt} close={() => showShortcuts(false)}
              insert={part => {
                const next = prompt ? prompt+"\n"+part : part;
                if (next.length > composerTextLimit) return label("批注加上原草稿超出字数上限。");
                setPrompt(next);
              }} />}
          </View>}
          <View testID="dispatch-prompt" style={styles.mobileReplyRow}>
            <View style={styles.mobileTaskPrompt}>
              <Field label={label("任务指令")} value={prompt} onChangeText={setPrompt} multiline maxLength={composerTextLimit} placeholder={label("描述要执行的工作")} />
            </View>
            <DictationButton desktop={!mobile} disabled={busy} sendTarget={agent && project ? JSON.stringify([target, project.id, chosen, plan.selection]) : ""}
              onDictated={applyDictation} onError={setError} />
          </View>
        </>}
        {!projects.length && device && <>
          <Notice message={member ? "这台电脑没有可派活的授权项目，请联系 Hub 所有者。" : label("这台电脑暂无可派活的项目。")} />
          {!member && <Action label={label("查看设备")} onPress={deviceSettings} />}
        </>}
      </>}
      {!!error && <Notice danger message={error} />}
    </View>
  </Dialog>;
}

function CodeDialog({ api, sharing, publicOrigin, lanOrigin, desktop = false, close }: { api: API; sharing?: boolean; publicOrigin?: string; lanOrigin?: string; desktop?: boolean; close: () => void }) {
  const [code, setCode] = useState("");
  const [linkOrigin, setLinkOrigin] = useState("");
  const [members, setMembers] = useState<Member[]>([]);
  const [recipient, setRecipient] = useState<Member | "owner" | undefined>(sharing ? undefined : "owner");
  const [manage, setManage] = useState(false);
  const [query, setQuery] = useState("");
  const [loadingMembers, setLoadingMembers] = useState(!!sharing);
  const [loadFailed, setLoadFailed] = useState(false);
  const [retry, setRetry] = useState(0);
  useEffect(() => {
    if (!sharing || manage) return;
    let active = true;
    setLoadingMembers(true);
    setLoadFailed(false);
    api.sharing().then(({ members }) => {
      if (!active) return;
      setMembers(members);
      setRecipient(members.length ? undefined : "owner");
    }).catch(() => { if (active) setLoadFailed(true); })
      .finally(() => { if (active) setLoadingMembers(false); });
    return () => { active = false; };
  }, [api, sharing, manage, retry]);
  const [mode, setMode] = useState<LinkTarget | undefined>(
    desktop ? (publicOrigin ? "mobile-web" : undefined) : "mobile-app",
  );
  const [expires, setExpires] = useState(0);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [copied, setCopied] = useState(false);
  const [tick, setTick] = useState(() => Date.now());
  useEffect(() => {
    if (!code) return;
    const update = () => {
      const now = Date.now();
      setTick(now);
      if (now >= expires) clearInterval(timer);
    };
    const timer = setInterval(update, 1000);
    update();
    return () => clearInterval(timer);
  }, [code, expires]);
  const destination = !mode ? api.origin : mode === "lan-web" ? lanOrigin : publicOrigin || lanOrigin;
  const remaining = Math.max(0, Math.ceil((expires - tick) / 1000));
  const valid = !!code && remaining > 0;
  const countdown = [
    Math.floor(remaining / 60),
    remaining % 60,
  ].map((value) => String(value).padStart(2, "0")).join(":");
  const url = valid && linkOrigin
    ? (!desktop && mode === "mobile-app" ? pairURL : webPairURL)({ origin: linkOrigin, code })
    : "";
  function selectRecipient(next?: Member | "owner") {
    setRecipient(next);
    setQuery("");
    setError("");
    setCode("");
    setCopied(false);
  }
  function selectMode(next?: LinkTarget) {
    if (next === mode) return;
    setCode("");
    setMode(next);
    setError("");
  }
  async function generate() {
    if (busy || !recipient || !destination) return;
    setBusy(true);
    setError("");
    setCopied(false);
    try {
      // Member invites are bound to the member's ID and revision on the Hub.
      // Never issue an owner code if the member grant is stale or unavailable.
      const result = recipient === "owner" ? await api.link(mode) : await api.memberLink(recipient);
      setLinkOrigin(recipient === "owner" ? result.origin : destination);
      setCode(result.code);
      setExpires(result.expiresAt);
      setTick(Date.now());
    } catch (error) { setError(errorMessage(error)); }
    finally { setBusy(false); }
  }
  async function copyLink() {
    try { await copyText(url); setCopied(true); setError(""); }
    catch { setError(label("长按选择并复制原文。")); }
  }
  if (manage) return <Sharing api={api} close={() => setManage(false)} />;
  const matches = members.filter((m) => (m.Name + " " + m.Email).toLowerCase().includes(query.trim().toLowerCase()));
  const inactive = (m: Member) => m.Disabled || (m.Until > 0 && m.Until <= Date.now());
  return <Dialog title={label(desktop ? "配对桌面版" : "连接手机")} close={close}>
    <View style={common.block}>
      <View style={[common.row, { justifyContent: "space-between" }]}>
        <Text style={common.label}>{label("配对用户")}</Text>
        {sharing && <Action compact kind="quiet" label={label("管理成员")} disabled={busy}
          onPress={() => { selectRecipient(); setManage(true); }} />}
      </View>
      {loadingMembers ? <ActivityIndicator color={colors.accent} /> : loadFailed ?
        <Action label={label("重新加载成员")} onPress={() => setRetry((n) => n + 1)} /> :
        recipient ? <View style={common.card}>
          <View style={[common.row, { justifyContent: "space-between" }]}>
            <Text style={[common.label, { flexShrink: 1 }]}>{recipient === "owner" ? label("Hub 所有者") : recipient.Name}</Text>
            {members.length > 0 && <Action compact label={label("更换用户")} disabled={busy} onPress={() => selectRecipient()} />}
          </View>
          {recipient === "owner" ? <Text style={{ color: colors.amber }}>{label("拥有全部管理权限，仅供本人使用。")}</Text>
            : <Text style={common.muted}>{recipient.Email} · {label("沿用该成员的授权")}</Text>}
          {recipient !== "owner" && <Text style={common.muted}>{label("新码会替换该成员未使用的邀请，已登录的设备不受影响。")}</Text>}
        </View> : <>
          {members.length > 5 && <Field label={label("搜索姓名或邮箱")} value={query} onChangeText={setQuery} />}
          <ScrollView nestedScrollEnabled style={{ maxHeight: 220 }} contentContainerStyle={{ gap: 6 }} keyboardShouldPersistTaps="handled">
            {!query.trim() && <Action label={label("Hub 所有者")} onPress={() => selectRecipient("owner")} />}
            {matches.map((m) => <Action key={m.ID}
              label={[m.Name, m.Email, inactive(m) && label("已停用或过期")].filter(Boolean).join(" · ")}
              disabled={inactive(m)} onPress={() => selectRecipient(m)} />)}
            {query.trim() && !matches.length ? <Text style={common.muted}>{label("没有匹配的成员")}</Text> : null}
          </ScrollView>
        </>}
    </View>
    <Text style={common.muted}>{desktop ? label("选择与 Windows 桌面版显示一致的连接地址，再生成一次性链接。")
      : mode === "mobile-app" ? label("在 iOS、Android 或鸿蒙 App 中打开扫码登录。二维码仅能使用一次。")
      : label("用手机相机扫码并在浏览器确认登录。二维码仅能使用一次。")}</Text>
    {desktop && publicOrigin && <View style={common.row}>
      <Action label={label("公网地址")} selected={mode === "mobile-web"} onPress={() => selectMode("mobile-web")} disabled={busy} />
      <Action label={label("管理地址")} selected={!mode} onPress={() => selectMode()} disabled={busy} />
    </View>}
    {!desktop && <View style={common.row}>
      <Action label={label("手机 App")} selected={mode === "mobile-app"} onPress={() => selectMode("mobile-app")} disabled={busy} />
      {lanOrigin && <Action label={label("内网手机浏览器")} selected={mode === "lan-web"} onPress={() => selectMode("lan-web")} disabled={busy} />}
      {publicOrigin && <Action label={label("外网手机浏览器")} selected={mode === "mobile-web"} onPress={() => selectMode("mobile-web")} disabled={busy} />}
    </View>}
    {destination && <Text style={common.muted}>{label("连接地址 {origin}", { origin: valid ? linkOrigin : destination })}</Text>}
    {valid && <>
      {!desktop && <View accessibilityLabel={label("AgentTether 登录二维码")} style={styles.qr}><QRCode value={url} size={170} /></View>}
      <Field label={label(desktop ? "桌面配对链接" : "二维码链接")} value={url} editable={false} selectTextOnFocus />
      <Action label={label(copied ? "已复制" : "复制链接")} onPress={() => void copyLink()} />
    </>}
    {valid && <Text style={common.muted}>
      <Text style={[common.label, { fontVariant: ["tabular-nums"] }]}>
        {label("剩余 {time}", { time: countdown })}
      </Text>{" · "}
      {label("有效至 {time}", { time: localTime(expires) })}
    </Text>}
    {!!code && !valid && <Notice message={label("连接码已过期，请重新生成。")} />}
    {!destination && <Notice message={label("当前地址只能在本机打开。请在 Hub 配置手机可访问的 HTTPS 地址。")} />}
    {!!error && <Notice danger message={error} />}
    <Action label={label(desktop ? "生成配对链接" : "生成登录二维码")} kind="primary" onPress={() => void generate()} disabled={busy || !destination || !recipient || loadingMembers || loadFailed} />
  </Dialog>;
}

const styles = StyleSheet.create({
  root: { flex: 1, minHeight: 0 },
  header: { backgroundColor: colors.panel, borderBottomWidth: 1, borderColor: colors.line, flexDirection: "row", justifyContent: "space-between", gap: 8, alignItems: "center", paddingHorizontal: 22, paddingVertical: 13 },
  compactHeader: { paddingHorizontal: 14, paddingVertical: 9 },
  brand: { flexDirection: "row", alignItems: "center", gap: 8, flexShrink: 1, minWidth: 0 },
  brandMark: { width: 36, height: 36, backgroundColor: colors.accent, borderRadius: 10, alignItems: "center", justifyContent: "center" },
  mark: { color: colors.ink, fontSize: 12, fontWeight: "800" },
  product: { color: colors.text, fontSize: 19, fontWeight: "700" },
  entrance: { color: colors.accent, fontWeight: "700" },
  panelToggle: { width: 32, height: 32, alignItems: "center", justifyContent: "center", borderRadius: 8 },
  panelIcon: { width: 18, height: 15, borderWidth: 1.5, borderColor: colors.text, borderRadius: 4, overflow: "hidden" },
  panelPane: { height: "100%", width: 6, borderRightWidth: 1.5, borderRightColor: colors.text },
  panelVisible: { backgroundColor: colors.line },
  desktopHeader: { paddingHorizontal: 14, paddingVertical: 5, gap: 12 },
  smallMark: { width: 30, height: 30, borderRadius: 8 },
  smallProduct: { fontSize: 16, lineHeight: 19 },
  navDesktop: { flexDirection: "row", alignItems: "center", gap: 3, marginLeft: 8 },
  tools: { flexDirection: "row", alignItems: "center", gap: 5 },
  desktopTitle: { fontSize: 16, lineHeight: 21, color: colors.text, fontWeight: "600" },
  desktopDetail: { backgroundColor: colors.panel },
  readingColumn: { width: "100%", maxWidth: 940, alignSelf: "center" },
  desktopComposer: { width: "100%", maxWidth: 940, alignSelf: "center", borderTopWidth: 0, paddingHorizontal: 14, paddingTop: 4, paddingBottom: 10, gap: 4 },
  desktopReplyBox: { padding: 5, borderRadius: 18, backgroundColor: colors.panel },
  desktopInput: { minHeight: 34, paddingVertical: 5, paddingHorizontal: 9, fontSize: 15 },
  hint: { fontSize: 12, color: colors.subtle },
  navMobile: { flexDirection: "row", paddingHorizontal: 8, paddingVertical: 4, gap: 6, borderTopColor: colors.line, borderTopWidth: 1, backgroundColor: colors.panel },
  mobileNavItem: { flex: 1, minWidth: 0 },
  content: { flex: 1, minHeight: 0 },
  scroll: { flex: 1, minHeight: 0 },
  sidebar: { width: "26%", minWidth: 290, maxWidth: 356, flexShrink: 0, minHeight: 0, borderRightColor: colors.line, borderRightWidth: 1 },
  desktopNavActions: { flexDirection: "row", alignItems: "center", gap: 8, marginLeft: "auto" },
  hidden: { display: "none" },
  page: { padding: 16, gap: 11, maxWidth: 980, width: "100%", alignSelf: "center" },
  board: { gap: 10, paddingTop: 0, paddingBottom: 24, maxWidth: 840 },
  listHeader: { gap: 4, width: "100%", maxWidth: 840, alignSelf: "center", paddingVertical: 8, paddingHorizontal: 16 },
  listHeaderLine: { flexDirection: "row", alignItems: "center", justifyContent: "space-between", gap: 8 },
  listHeading: { minWidth: 0, flexShrink: 1, gap: 2 },
  listActions: { ...common.row, flexShrink: 1, justifyContent: "flex-end", gap: 4 },
  memberFilter: { flexDirection: "row", alignItems: "center", gap: 2 },
  boardTitle: { color: colors.text, fontSize: 22, lineHeight: 28, fontWeight: "700" },
  sessionModes: { flexDirection: "row", alignItems: "center", gap: 2, backgroundColor: colors.raised, borderRadius: 11, padding: 1 },
  deviceOverview: { gap: 5 },
  deviceMeta: { flexGrow: 1, justifyContent: "space-between" },
  historyFilters: { gap: 8 },
  scopeRow: { flexDirection: "row", gap: 8 },
  scopeButton: { minWidth: 0, minHeight: 44, flexDirection: "row", alignItems: "center", justifyContent: "space-between", gap: 6, paddingHorizontal: 10, borderWidth: 1, borderRadius: 10, borderColor: colors.line, backgroundColor: colors.panel },
  scopeFilter: { flex: 1 },
  spaceSwitch: { flexShrink: 1, minWidth: 44, maxWidth: "46%" },
  desktopSpaceSwitch: { minHeight: 32, maxWidth: 155, borderRadius: 8 },
  scopePressed: { backgroundColor: colors.raised },
  scopeValue: { minWidth: 0, flexShrink: 1, color: colors.text, fontSize: 14, fontWeight: "600" },
  searchBox: { flexDirection: "row", alignItems: "center", backgroundColor: colors.panel, borderColor: colors.line, borderWidth: 1, borderRadius: 12, paddingHorizontal: 12, gap: 9 },
  searchIcon: { color: colors.accent, fontSize: 24 },
  searchInput: { minWidth: 0, flex: 1, minHeight: 45, paddingVertical: 10, color: colors.text, fontSize: 15 },
  pending: { borderRadius: 12, backgroundColor: colors.amberWash, flexDirection: "row", alignItems: "center", padding: 11, gap: 8 },
  pendingBody: { minWidth: 0, flex: 1, gap: 3 },
  retryRow: { flexWrap: "wrap", minHeight: 52, paddingHorizontal: 10, paddingVertical: 4, backgroundColor: colors.raised, borderRadius: 10 },
  pendingTitle: { color: colors.amber, fontSize: 15, fontWeight: "700" },
  sessionList: { overflow: "hidden", borderRadius: 12, borderWidth: 1, borderColor: colors.line, backgroundColor: colors.panel },
  sessionRow: { paddingVertical: 9, paddingHorizontal: 11, gap: 4, borderLeftWidth: 3, borderLeftColor: "transparent" },
  projectSessionRow: { paddingLeft: 22 },
  rowDivider: { borderTopWidth: 1, borderTopColor: colors.line },
  waitingRow: { borderLeftColor: colors.amber },
  runningRow: { borderLeftColor: colors.accent },
  chosenRow: { backgroundColor: colors.greenWash },
  rowLine: { flexDirection: "row", alignItems: "center", justifyContent: "space-between", gap: 8 },
  sessionTitle: { flex: 1, minWidth: 0, color: colors.text, fontSize: 15, lineHeight: 20, fontWeight: "700" },
  sessionTime: { color: colors.subtle, fontSize: 12, lineHeight: 18, fontVariant: ["tabular-nums"] },
  sessionMeta: { flex: 1, minWidth: 0, flexDirection: "row", gap: 5, alignItems: "center" },
  sessionDevice: { flexShrink: 1, color: colors.subtle, fontSize: 13, lineHeight: 19, fontWeight: "600" },
  preview: { color: colors.subtle, fontSize: 13, lineHeight: 18 },
  detail: { flex: 1, minWidth: 0, minHeight: 0 },
  detailHeader: { gap: 5, paddingHorizontal: 14, paddingVertical: 8, borderBottomWidth: 1, borderColor: colors.line },
  mobileDetailHeader: { paddingHorizontal: 6, paddingVertical: 4, backgroundColor: colors.panel },
  shortDetailHeader: { paddingVertical: 1 },
  mobileTitleRow: { flexDirection: "row", alignItems: "center", gap: 4 },
  mobileTitleBody: { flex: 1, minWidth: 0, gap: 2 },
  mobileReviewNav: { flexDirection: "row", gap: 2, alignSelf: "flex-start", marginLeft: 6, marginBottom: 3, padding: 1,
    borderRadius: 11, backgroundColor: colors.raised },
  sessionMenuSummary: { gap: 4 },
  sessionMenuReview: { gap: 1, borderWidth: 1, borderColor: colors.line, borderRadius: 11, overflow: "hidden", backgroundColor: colors.line },
  sessionMenuEntry: { flexDirection: "row", justifyContent: "space-between", alignItems: "center", gap: 8,
    minHeight: 44, paddingHorizontal: 11, paddingVertical: 6, backgroundColor: colors.panel },
  sessionMenuChevron: { color: colors.subtle, fontSize: 20, lineHeight: 23 },
  mobileTitle: { color: colors.text, fontSize: 16, lineHeight: 21, fontWeight: "700" },
  mobileSubtitle: { flexDirection: "row", alignItems: "center", gap: 5 },
  mobileStatus: { color: colors.subtle, fontSize: 12, lineHeight: 16, fontWeight: "600" },
  liveStatus: { color: colors.accent },
  mobileLocation: { flex: 1, minWidth: 0, color: colors.subtle, fontSize: 12, lineHeight: 16 },
  timeline: { padding: 14, gap: 9 },
  timelineControls: { gap: 9 },
  timelineOlder: { alignItems: "center" },
  detailApproval: { flexDirection: "row", alignItems: "center", paddingHorizontal: 12, paddingVertical: 6, gap: 10, backgroundColor: colors.amberWash },
  mobileApproval: { paddingVertical: 1 },
  runBar: { flexDirection: "row", alignItems: "center", paddingHorizontal: 12, paddingVertical: 4, gap: 8, borderTopWidth: 1, borderColor: colors.line, backgroundColor: colors.greenWash },
  mobileRunBar: { paddingVertical: 1 },
  runLabel: { flex: 1, minWidth: 0, alignItems: "flex-start", gap: 4 },
  composer: { paddingHorizontal: 12, paddingVertical: 7, borderTopWidth: 1, borderColor: colors.line, backgroundColor: colors.panel, gap: 7 },
  mobileComposer: { paddingHorizontal: 8, paddingVertical: 5, gap: 4 },
  replyBox: { borderRadius: 13, borderWidth: 1, borderColor: colors.line, backgroundColor: colors.bg, padding: 7 },
  mobileReplyBox: { padding: 2 },
  replyFields: { gap: 6 },
  replySendRow: { flexDirection: "row", gap: 5, justifyContent: "flex-end" },
  mobileReplyRow: { position: "relative", flexDirection: "row", alignItems: "flex-end", gap: 4 },
  mobileTaskPrompt: { flex: 1, minWidth: 0 },
  replyInput: { minHeight: 46, maxHeight: 108, paddingHorizontal: 6, paddingVertical: 7, textAlignVertical: "top", color: colors.text, fontSize: 16, lineHeight: 22 },
  mobileReplyInput: { flexGrow: 1, flexBasis: 0, minWidth: 0, height: 44, minHeight: 44, paddingVertical: 10 },
  expandedReplyInput: { height: 88 },
  desktopDraftList: { maxHeight: 78, paddingHorizontal: 5 },
  draftList: { maxHeight: 102 },
  banner: { paddingHorizontal: 14, paddingVertical: 6, backgroundColor: colors.raised },
  chosenCard: { borderColor: colors.accent },
  qr: { alignSelf: "center", padding: 9, backgroundColor: "#fff", borderRadius: 7 },
});
