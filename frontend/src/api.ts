import type { PairLink } from "./links";
import type { ReportTarget } from "./reportLinks";
import { LivePages } from "./livePages";
import { requestHTTPS } from "./transport";

export type NativeClient = "ios" | "android";
export type HubPair = { id: string; home: string; office: string; node: "home" | "office"; browserReady?: boolean };
export type HubJoinStatus = { expiresAt?: number; lastSyncAt?: number; approved?: string;
  pending: { id: string; code: string; name: string; identity: string; web: string; worker: string; lan: string }[] };
export type PrimaryUpdateStatus = {
  version: string; checkedAt: number; ready: boolean; canUpgrade: boolean;
  release?: { version: string; sha256: string };
  job?: {
    state: "queued" | "installing" | "succeeded" | "failed" | "rolled_back" | "unavailable" | "expired";
    release: { version: string };
    progress?: { step: string; startedAt: number; failedStep?: string; scriptLine?: number; failure?: string };
  };
};
export type Connection = { origin: string; token?: string; hubPair?: HubPair; storageOrigin?: string };
export type Provider = "web" | "expo" | "harmony";
type DeviceVersions = {
  hubVersion?: string;
  latestWorkerVersion?: string;
  windowsWorkerPackage?: boolean;
  windowsWorkerVersion?: string;
};
export type Member = { ID:string; Name:string; Author:string; Email:string; Revision:string; Deadline:number; Disabled:boolean; Until:number;
 Grant:{Blocked?:Record<string,string[]>;All:boolean; Devices:string[]; Projects:string[]; AllProjects:boolean; Rights:string[]; Git:string; Skills:string[]; AllSkills:boolean} };
export type SharedHome = {devices:Device[]; member:Member; tasks:(Task & {Creator:string})[]; skills:Record<string,string>};
export type ShareInfo = {members:Member[]; devices:Device[]; audit:{Actor:string;Target:string;Action:string;Stamp:number}[]};
export type MemberStat = { ID: string; Name: string; Total: number; Active: number; Completed: number; Failed: number; Pending: number };
export type Profile = DeviceVersions & {
  member?:Member;
  sharing?:boolean;
  memberWorkspace?: boolean;
  memberOverview?: boolean;
  client: "web" | "mobile-web" | NativeClient;
  expiresAt: number;
  pushProviders: Provider[];
  webPushKey?: string;
  mobileWebOrigin?: string;
  lanPhoneOrigin?: string;
  macWorkerVersions?: { arch: "amd64" | "arm64"; version: string }[];
  replyScope?: string;
  hubPair?: HubPair;
  workflows?: boolean;
  workflowAcceptance?: boolean;
  linkedDispatches?: boolean;
  managedFollowups?: boolean;
  persistentLive?: boolean;
};
export type LoginSession = {
  memberName?: string; memberEmail?: string;
  id: string; client: Profile["client"]; expiresAt: number; current?: boolean;
  createdAt?: number; lastActiveAt?: number; label?: string; name?: string;
  device?: {
    browser?: string; browserVersion?: string; system?: string; systemVersion?: string;
    type?: "phone" | "tablet" | "desktop"; family?: string; model?: string;
  };
};
export type LoginManagementAccess = { token: string; expiresAt: number };
export type Registration = { provider: Provider; address: string; key?: string; auth?: string };
export type LinkCode = PairLink & { expiresAt: number };
export type LinkTarget = "mobile-app" | "lan-web" | "mobile-web";
export type ProjectFolderRoot = { id: string; name: string; location: string };
export type Project = { id: string; name: string; observeOnly?: boolean; canCreateProjects?: boolean; canUseAsSource?: boolean; canBrowseFolders?: boolean; folderRoots?: ProjectFolderRoot[]; recent?: boolean; location?: string };
export type ProjectSourceFolder = { projectId: string; path: string };
export type ProjectCreation = {
  id: string;
  deviceId: string;
  project: Project;
  sourceProjectId?: string;
  sourcePath?: string;
  state: "pending" | "ready" | "failed" | "expired";
  error?: string;
  expiresAt: number;
};
export type Device = { id: string; spaceId?: string; name: string; platform: "windows" | "darwin" | "linux"; online: boolean; standby?: boolean; peerOnline?: boolean; connection?: "direct" | "tunnel"; revoked: boolean; lastSeen?: number; workerVersion?: string; workerReleases?: { arch: "amd64" | "arm64"; version: string }[]; projects: Project[]; dispatchAgents?: Agent[]; workflowTasks?: boolean; botDispatch?: boolean };
export type Space = { id: string; name: string };
export type SpaceList = { items: Space[]; selectedId: string; editable: boolean; currentDeleted?: boolean; notifications?: Record<string, "on" | "off"> };
export type WorkerCode = { code: string; expiresAt: number; invite?: string; endpoints?: { lan?: string; tunnel?: string } };
export type WorkerUpdateMode = "auto" | "manual";
export type WorkerUpdateJob = { id: string; version: string; state: "queued" | "downloading" | "waiting" | "installing" | "succeeded" | "failed" | "rolled_back" | "canceled"; detail?: string };
export type WorkerUpdateStatus = { capable: boolean; checkedAt?: number; availableVersion?: string; job?: WorkerUpdateJob };
export type WorkerUpdates = { defaultMode: WorkerUpdateMode; configured: boolean; devices: Record<string, WorkerUpdateStatus> };
export type Agent = string;
export const allAgentSessionsID = "_agent_sessions";
export const defaultWorkspaceID = "_default_workspace";
const historyPageSize = 40;
export type SessionDeletion = { id: string; state: "queued" | "sending" | "deleted" | "failed" | "unknown"; detail?: string };
export type Session = { sharedTurn?: number; creatorId?: string; creatorName?: string; archived?: boolean; canFollowUp?: boolean; id: string; spaceId?: string; deviceId: string; projectId: string; source: "manual" | "managed" | "workflow"; workflowId?: string; originSessionId?: string; agent?: Agent; workspace?: string; reference: string; title?: string; preview?: string; status: string; updatedAt: number; online: boolean; canReply?: boolean; codexService?: "checking" | "desktop" | "worker" | "unavailable"; replyNeedsUpdate?: boolean; activeTurnId?: string; textReplyOnly?: boolean; canDelete?: boolean; deletion?: SessionDeletion };
export type SessionProject = { key: string; deviceId: string; name: string; location?: string; count: number; updatedAt: number };
export type SessionSubagent = { id: string; name?: string; preview?: string; status: string; updatedAt: number };
export type HistoryFilter = { creator?: string; archived?: boolean; deviceId?: string; agent?: Agent; search?: string; project?: string; space?: string; source?: "conversation" | "managed" };
export type Question = { question: string; header?: string; options: { label: string; description?: string }[]; multiSelect?: boolean };
export const codexQuestionTool = "request_user_input_async";
export type Approval = { botChoices?: { role: string; name: string }[]; tool?: string; sessionId: string; deviceId: string; projectId: string; taskId?: string; source: "manual" | "managed"; id: string; text?: string; questions?: Question[]; canApprove: boolean; remoteDecision: boolean; claudeHandoffTurnId?: string; expiresAt: number; liveStatus?: boolean; decisionState?: string };
export type Attachment = { id: string; name: string; mediaType: string; size: number };
export type CodexModel = { default?: boolean; id: string; name: string; images: boolean; reasoningEfforts?: string[]; defaultReasoningEffort?: string };
export type ReplyStage = "queued" | "waiting_terminal" | "sending" | "received" | "accepted" | "completed" | "interrupted" | "failed" | "expired" | "unknown" | "cancelled";
export type ReplyStatus = { id: string; state: ReplyStage; revision: number; detail?: string; canHandoff?: boolean; expiresAt: number; workerReceivedAt?: number; agentReceivedAt?: number; finishedAt?: number };
export type TimelineEvent = { seq: number; model?: string; reasoningEffort?: string; kind: string; text?: string; tool?: string; toolTarget?: string; createdAt?: number; turnId?: string; approvalId?: string; questions?: Question[]; controlId?: string; replyState?: ReplyStage; success?: boolean; attachments?: Attachment[] };
export type TimelineCursor = { createdAt: number; seq: number };
export type TimelinePage = { latestModel?: Pick<TimelineEvent, "turnId" | "model" | "reasoningEffort">; events: TimelineEvent[]; before?: TimelineCursor; through: number; byTime?: boolean };
export type WorkspaceRequest = {
  kind: "files" | "file" | "quota" | "sources" | "terminal-open" | "terminal-poll" | "terminal-input" | "terminal-close"
    | "preview-open" | "preview-poll" | "preview-reload" | "preview-click" | "preview-input" | "preview-scroll" | "preview-close";
  path?: string; search?: string; offset?: number; handle?: string; sequence?: number;
  input?: string; url?: string; x?: number; y?: number; mobile?: boolean;
};
export type WorkspaceResult = {
  entries?: { name: string; directory?: boolean; size?: number }[];
  sources?: string[]; windows?: { minutes: number; used: number; reset: number }[];
  updated?: number; text?: string; content?: string; media?: string; more?: boolean; offset?: number;
  exited?: boolean; sequence?: number;
};
export type SessionDiff = { base?: string; taskBase?: boolean; patch: string; untracked?: string[]; truncated?: boolean };
export type SessionReport = { seq: number; createdAt: number; title?: string } & (ReportTarget | { file: Attachment });
export type SessionReportPage = { items: SessionReport[]; nextBefore?: number };
export type SessionDispatch = {
  id: string; title?: string; device: string; agent: Agent; status: string; initiator: "agent" | "operator";
  initiatorAgent: Agent; result?: string; pendingApproval?: boolean; createdAt: number;
};
export type Task = Partial<WorkflowModel> & { id: string; deviceId: string; projectId: string; agent: Agent; prompt: string; status: string };
export type BotScope = { spaceId: string; deviceId: string; agent: string; projectId: string };
export type BotRule = { role: string; mode: "auto" | "ask" | "stay"; botId?: string; keyword?: string };
export type BotRuleSet = BotScope & { rules: BotRule[] };
export type BotMatch = { role?: string; mode: BotRule["mode"] | "choose"; source?: "project" | "device"; botId?: string };
export type BotPick = { mode: "manual" | "auto"; botId?: string; expectedMode?: BotRule["mode"] };
export type WorkflowRole = "requirements" | "pr-review" | "coordinator" | "develop" | "review" | "regression" | "ba" | "pm" | "architect" | "devops" | "custom";
export type WorkflowModel = { model: string; reasoningEffort?: string };
export type WorkflowCatalog = Record<string, Record<string, CodexModel[]>>;
export type WorkflowProfile = WorkflowLocation & {
  spaceId: string; models?: Record<string, WorkflowModel | undefined>; skills?: string; instructions?: string; retries: number;
  template?: string; templates?: Record<string, WorkflowRole[]>; serial?: Partial<Record<WorkflowRole, boolean>>;
  team?: Partial<Record<WorkflowRole, string[]>>;
};
export type WorkflowBot = {
  rolePrompt?: string; memory?: string; specialty?: string; skills?: string;
  id: string; name: string; role: WorkflowRole; deviceId: string; agent: Agent; instructions?: string; model?: string; reasoningEffort?: string;
};
export type WorkflowLocation = { deviceId: string; projectId: string; repository?: string };
export type WorkflowSelection = WorkflowLocation & Partial<WorkflowModel> & { botId: string; stage?: number; role?: WorkflowRole; agent?: string; assignment?: string };
export type WorkflowInput = { version?: number; template?: string; instructions?: string; skills?: string; retries?: number; id: string; spaceId: string; prompt: string; module?: string; baseRef: string; steps: WorkflowSelection[] };
export type WorkflowStep = {
  stage?: number; model?: string; reasoningEffort?: string; started?: number; updated?: number; prompt?: string;
  role: WorkflowRole | "prepare" | "integrate"; taskId: string; sessionId: string; bot: string; agent: Agent; deviceId: string; device: string;
  project: string; repository?: string; status: string; checkedCommit?: string; detail?: string; preview?: string; online: boolean;
};
export type WorkflowDecision = "accepted" | "changes_requested";
export type WorkflowAcceptance = {
  candidate: string; decision?: WorkflowDecision; note?: string; revisionId?: string; writable: boolean;
};
export type WorkflowAcceptanceItem = { id: string; title: string; candidate: string };
export type WorkflowRun = {
  round?: number; next?: string;
  peerSyncPending?: boolean;
  id: string; sessionId: string; spaceId: string; status: string; prompt: string; module?: string;
  baseRef: string; base?: string; candidate?: string; steps: WorkflowStep[];
  revisionOf?: string; acceptance?: WorkflowAcceptance;
};
export type Control = { id: string } & (
  { kind: "steer"; text: string } | { kind: "stop" } | { kind: "approve"; botRole?: string; approvalId: string; decision: "accept" | "decline" } |
  { kind: "answer"; approvalId: string; answers: string[] }
);

export class APIError extends Error {
  constructor(readonly status: number, message: string, readonly mobileWeb = false) { super(message); }
}

export function apiFor(connection: Connection, workspace?: Member) {
  const livePages = new LivePages();
  async function responseFor(path: string, options: RequestInit = {}): Promise<Response> {
    const headers = new Headers(options.headers);
    if (connection.token) headers.set("Authorization", `Bearer ${connection.token}`);
    const scoped = workspace && /^\/(?:devices|approvals|workflow-models|workflow-bots|bot-match|session-agents|session-projects|sessions|spaces|space-view)(?:[/?]|$)/.test(path);
    const response = await requestHTTPS(connection.origin + "/v1/app" + (scoped ? "/workspace" : "") + path, {
      ...options,
      headers,
      credentials: connection.token ? "omit" : "same-origin",
      redirect: "error",
    });
    if (!response.ok) {
      let reason = `Hub 请求失败（${response.status}）`;
      try {
        const body = await response.json();
        if (typeof body?.error === "string") reason = body.error;
      } catch { /* The error may originate at the HTTPS ingress. */ }
      throw new APIError(response.status, reason, response.headers.get("X-AgentTether-Mobile-Web") === "1");
    }
    return response;
  }
  async function request<T>(path: string, options?: RequestInit): Promise<T> {
    const response = await responseFor(path, options);
    if (response.status === 204) return undefined as T;
    return response.json() as Promise<T>;
  }
  const post = <T>(path: string, body?: unknown, signal?: AbortSignal) => request<T>(path, {
    method: "POST", signal, ...(body === undefined ? {} : { body: JSON.stringify(body), headers: { "Content-Type": "application/json" } }),
  });
  const sessionPath = (id: string) => `/sessions/${encodeURIComponent(id)}`;
  const spacePath = (id: string) => `/spaces/${encodeURIComponent(id)}`;
  const querySpace = (id?: string) => id ? `?space=${encodeURIComponent(id)}` : "";
  const change = (path: string, method: "PATCH" | "PUT", data: object) => request<void>(path, {
    method, body: JSON.stringify(data), headers: { "Content-Type": "application/json" },
  });
  const attachmentPath = (id: string, file: string) => `${sessionPath(id)}/attachments/${encodeURIComponent(file)}`;
  const localReportLink = (sessionId: string, target: ReportTarget, seq?: number) => {
    const query = new URLSearchParams(
      target.localFile !== undefined ? { localFile: target.localFile } :
        target.artifact !== undefined ? { artifact: target.artifact } : { url: target.url },
    );
    if (seq !== undefined) query.set("seq", String(seq));
    return `${connection.origin}/v1/app${workspace ? "/workspace" : ""}${sessionPath(sessionId)}/local-report?${query}`;
  };
  const managementHeaders = (access?: LoginManagementAccess) => access ? { "X-AgentTether-Login-Management": access.token } : undefined;
  return {
    livePages,
    origin: connection.origin,
    storageOrigin: connection.storageOrigin ?? connection.origin,
    workspace,
    memberStats: () => request<MemberStat[]>("/sharing/stats"),
    archive: (id: string, archived: boolean) => change(sessionPath(id) + "/archive", "PUT", { archived }),
    sharing: () => request<ShareInfo>("/sharing"),
    manageMember: (Action:string, Member:Member) => post<LinkCode>("/sharing",{Action,Member}),
    memberLink: ({ ID, Revision }: Member) => post<LinkCode>("/sharing", { Action: "reinvite", Member: { ID, Revision } }),
    memberHome: () => request<SharedHome>("/shared"),
    memberEvents: (id:string) => request<(TimelineEvent & {canApprove?:boolean})[]>("/shared/"+encodeURIComponent(id)),
    memberAction: (body:object) => post<{id:string}|undefined>("/shared",body),
    me: (signal?: AbortSignal) => request<Profile>("/me", { signal }),
    login: (credential: string) => post<Profile>("/login", { token: credential }),
    pairRecipient: (code: string, signal: AbortSignal) => post<{ role: "owner" | "member"; name?: string }>("/pair/recipient", { code }, signal),
    pair: (code: string, client: "web" | NativeClient) => post<Profile & { token?: string }>("/pair", { code, client }),
    logout: () => post<void>("/logout"),
    browserHandoff: (signal?: AbortSignal) => post<{ origin: string; code: string }>("/hub-pair/browser-link", undefined, signal),
    desktopHandoff: () => post<{ origin: string; code: string }>("/hub-pair/desktop-link"),
    acceptBrowserHandoff: (code: string) => post<void>("/hub-pair/browser", { code }),
    hubJoinStatus: (signal?: AbortSignal) => request<HubJoinStatus>("/hub-pair/enrollment", { signal }),
    changeHubJoin: (action: "open" | "close" | "approve", id?: string, code?: string) =>
      post<HubJoinStatus>("/hub-pair/enrollment", { action, id, code }),
    primaryUpdateStatus: (signal?: AbortSignal) => request<PrimaryUpdateStatus>("/hub-pair/primary-update", { signal }),
    requestPrimaryUpdate: (sha256: string) => post<PrimaryUpdateStatus>("/hub-pair/primary-update", { sha256 }),
    ownLoginSession: (signal?: AbortSignal) => request<LoginSession>("/login-session", { signal }),
    nameLoginSession: (name: string) => post<void>("/login-session/name", { name }),
    unlockLoginManagement: (credential: string) => post<LoginManagementAccess>("/login-management/unlock", { credential }),
    changeAdminPassword: (current: string, password: string) => post<void>("/login-management/password", { current, password }),
    loginSessions: (signal?: AbortSignal) => request<LoginSession[]>("/login-sessions", { signal }),
    revokeLoginSession: (id: string, access?: LoginManagementAccess) =>
      request<void>(`/login-sessions/${encodeURIComponent(id)}`, { method: "DELETE", headers: managementHeaders(access) }),
    link: (target?: LinkTarget) => post<LinkCode>(target ? `/link-codes?target=${target}` : "/link-codes"),
    desktopDecision: (sessionId: string, approval: string, decision: "accept" | "decline") =>
      post<{ queued: boolean }>(`${sessionPath(sessionId)}/approvals/${encodeURIComponent(approval)}/decision`, { decision }),
    answerCodexQuestion: (sessionId: string, approval: string, answer: string) =>
      post<{ queued: boolean }>(`${sessionPath(sessionId)}/approvals/${encodeURIComponent(approval)}/decision`, { decision: "answer", answer }),
    answerClaudeQuestion: (sessionId: string, approval: string, answers: string[], claudeHandoffTurnId?: string) =>
      post<{ queued: boolean }>(`${sessionPath(sessionId)}/approvals/${encodeURIComponent(approval)}/decision`,
        { decision: "claude_answer", answers, claudeHandoffTurnId }),
    workerCode: () => post<WorkerCode>("/worker-codes"),
    skills: (revision:number,signal?:AbortSignal)=>request<SkillPage>("/skills?revision="+revision,{signal}),
    skillFile: (revision:number,file:string,signal?:AbortSignal)=>request<string>("/skills?revision="+revision+"&file="+encodeURIComponent(file),{signal}),
    manageSkills:(body:SkillAction,signal?:AbortSignal)=>post<{revision?:number; ID?:string}>("/skills",body,signal),
    workerUpdates: (signal?: AbortSignal) => request<WorkerUpdates>("/worker-updates", { signal }),
    workerUpdatePolicy: (mode: WorkerUpdateMode) => post<void>("/worker-updates/policy", { mode }),
    requestWorkerUpdate: (device: string, version: string) =>
      post<WorkerUpdateJob>(`/devices/${encodeURIComponent(device)}/updates`, { version }),
    ping: (signal?: AbortSignal) => request<{ status: "ok" }>("/ping", { signal, cache: "no-store" }),
    liveTicket: (signal?: AbortSignal) => post<{ ticket: string }>("/live-ticket", undefined, signal),
    spaces: (selected?: string, signal?: AbortSignal) => request<SpaceList>(`/spaces${querySpace(selected)}`, { signal }),
    devices: (space?: string, signal?: AbortSignal) => request<Device[]>(`/devices${querySpace(space)}`, { signal }),
    createSpace: (id: string, name: string, deviceIds: string[]) => post<Space>("/spaces", { id, name, deviceIds }),
    renameSpace: (id: string, name: string) => change(spacePath(id), "PATCH", { name }),
    deleteSpace: (id: string, target: string) => request<void>(`${spacePath(id)}?moveTo=${encodeURIComponent(target)}`, { method: "DELETE" }),
    assignSpaceDevices: (id: string, deviceIds: string[]) => post<void>(`${spacePath(id)}/devices`, { deviceIds }),
    saveSpaceView: (spaceId: string) => change("/space-view", "PUT", { spaceId }),
    notificationRule: (rule: string, mode: "on" | "off") => change("/notification-rules/" + encodeURIComponent(rule), "PUT", { mode }),
    spaceNotifications: (space: string, mode: "on" | "off") => change(`${spacePath(space)}/notifications`, "PUT", { mode }),
    deviceOverview: async (space?: string, signal?: AbortSignal) => {
      const segment = querySpace(space);
      const path = `/devices${segment ? `${segment}&view=overview` : "?view=overview"}`;
      const snapshot = await request<Device[] | { devices: Device[]; versions: DeviceVersions }>(path, { signal });
      return Array.isArray(snapshot) ? { devices: snapshot, versions: undefined } : snapshot;
    },
    approvals: (space?: string, signal?: AbortSignal) => request<Approval[]>(`/approvals${querySpace(space)}`, { signal }),
    sessionAgents: (space?: string, signal?: AbortSignal) =>
      request<Record<string, Agent[]>>(`/session-agents${querySpace(space)}`, { signal }),
    sessionProjects: (deviceId?: string, signal?: AbortSignal, space?: string, creator?: string) => {
      const query = new URLSearchParams({ excludeManaged: "1" });
      if (creator) query.set("creator", creator);
      if (deviceId) query.set("deviceId", deviceId);
      if (space) query.set("space", space);
      const params = query.toString();
      return request<SessionProject[]>(`/session-projects${params ? `?${params}` : ""}`, { signal });
    },
    history: async (filter: HistoryFilter, before?: Session, signal?: AbortSignal, size = historyPageSize) => {
      const query = new URLSearchParams({ limit: String(size + 1) });
      if (filter.creator) query.set("creator", filter.creator);
      if (filter.archived) query.set("archived", "1");
      if (filter.deviceId) query.set("deviceId", filter.deviceId);
      if (filter.space) query.set("space", filter.space);
      if (filter.agent) query.set("agent", filter.agent);
      if (filter.search) query.set("q", filter.search);
      if (filter.project) query.set("project", filter.project);
      if (filter.source === "conversation") query.set("excludeManaged", "1");
      if (filter.source === "managed") query.set("source", "managed");
      if (before) query.set("before", `${before.updatedAt}.${before.id}`);
      const get = (signal?: AbortSignal) => request<Session[]>(`/sessions?${query}`, { signal });
      const first = !filter.creator && !filter.archived && !before && size === 10 && filter.source === "conversation" && !filter.deviceId && !filter.agent && !filter.search && !filter.project;
      const page = await (first ? livePages.read({ kind: "recent", space: filter.space }, signal, get) : get(signal));
      return { items: page.slice(0, size), more: page.length > size };
    },
    summary: (sessionId: string, signal?: AbortSignal) =>
      livePages.read({ kind: "summary", session: sessionId }, signal, signal => request<Session>(sessionPath(sessionId), { signal })),
    sessionDispatches: (id: string, signal: AbortSignal) => request<SessionDispatch[]>(`${sessionPath(id)}/dispatches`, { signal }),
    subagents: (sessionId: string, signal: AbortSignal) => request<SessionSubagent[]>(`${sessionPath(sessionId)}/subagents`, { signal }),
    timeline: (sessionId: string, before?: TimelineCursor, signal?: AbortSignal) => {
      const get = (signal?: AbortSignal) => request<TimelinePage>(`${sessionPath(sessionId)}/timeline${before ? `?before=${before.createdAt}.${before.seq}` : ""}`, { signal });
      return before ? get(signal) : livePages.read({ kind: "timeline", session: sessionId }, signal, get);
    },
    memberUpdates: (id: string, after: number, signal: AbortSignal) =>
      request<TimelineEvent[]>(`${sessionPath(id)}/events?after=${after}`, { signal }),
    workspaceTool: (sessionId: string, input: WorkspaceRequest, signal?: AbortSignal) =>
      post<WorkspaceResult>(sessionPath(sessionId) + "/tools", input, signal),
    sessionDiff: (sessionId: string, signal: AbortSignal) => request<SessionDiff>(`${sessionPath(sessionId)}/diff`, { signal }),
    sessionReports: (sessionId: string, signal: AbortSignal, before?: number) =>
      request<SessionReportPage>(`${sessionPath(sessionId)}/reports${before ? `?before=${before}` : ""}`, { signal }),
    localReportLink,
    reportImageSource: (sessionId: string, target: ReportTarget, seq?: number) => ({
      uri: localReportLink(sessionId, target, seq),
      ...(connection.token ? { headers: { Authorization: `Bearer ${connection.token}` } } : {}),
    }),
    openLocalReport: (sessionId: string, target: ReportTarget, seq?: number, signal?: AbortSignal) =>
      post<{ path: string }>(`${sessionPath(sessionId)}/local-report`, { url: target.url, artifact: target.artifact, localFile: target.localFile, seq }, signal),
    reply: (sessionId: string, id: string, text: string, attachments: string[], model: string, reasoningEffort: string | undefined, steerOnly: boolean, expectedTurnId: string, signal?: AbortSignal) =>
      post<ReplyStatus>(`${sessionPath(sessionId)}/replies`, { id, text, attachments, model, reasoningEffort: reasoningEffort || undefined, steerOnly, expectedTurnId, durable: true }, signal),
    replyStatus: (sessionId: string, id: string, signal?: AbortSignal) =>
      request<ReplyStatus>(`${sessionPath(sessionId)}/replies/${encodeURIComponent(id)}`, { signal }),
    cancelReply: (sessionId: string, id: string) =>
      request<ReplyStatus>(`${sessionPath(sessionId)}/replies/${encodeURIComponent(id)}`, { method: "DELETE" }),
    handoffReply: (sessionId: string, id: string) =>
      post<ReplyStatus>(`${sessionPath(sessionId)}/replies/${encodeURIComponent(id)}/handoff`),
    sessionAction: (sessionId: string, id: string, kind: "stop", turnId: string) =>
      post<{ id: string; expiresAt: number }>(`${sessionPath(sessionId)}/actions`, { id, kind, turnId }),
    deleteSession: (sessionId: string, id: string, updatedAt: number, signal?: AbortSignal) =>
      post<SessionDeletion>(`${sessionPath(sessionId)}/deletion`, { id, updatedAt }, signal),
    sessionDeletion: (sessionId: string, signal?: AbortSignal) =>
      request<SessionDeletion>(`${sessionPath(sessionId)}/deletion`, { signal }),
    models: (sessionId: string, signal?: AbortSignal) => request<CodexModel[]>(`${sessionPath(sessionId)}/models`, { signal }),
    upload: (sessionId: string, name: string, body: BodyInit, signal?: AbortSignal) =>
      request<Attachment>(`${sessionPath(sessionId)}/attachments?name=${encodeURIComponent(name)}`, {
        method: "POST", body, signal, headers: { "Content-Type": "application/octet-stream" },
      }),
    attachmentSource: (sessionId: string, id: string, download = false) => ({
      uri: `${connection.origin}/v1/app${workspace ? "/workspace" : ""}${attachmentPath(sessionId, id)}${download ? "?download=1" : ""}`,
      ...(connection.token ? { headers: { Authorization: `Bearer ${connection.token}` } } : {}),
    }),
    attachmentBytes: async (sessionId: string, id: string) =>
      (await responseFor(attachmentPath(sessionId, id))).arrayBuffer(),
    projectFolders: (device: string, source: ProjectSourceFolder, after: string, signal: AbortSignal) => {
      const query = new URLSearchParams({ source: source.projectId, path: source.path, after });
      return request<{ folders: string[]; more?: boolean; selectionError?: string }>(`/devices/${encodeURIComponent(device)}/project-folders?${query}`, { signal });
    },
    createProject: (device: string, id: string, name: string, source?: ProjectSourceFolder) =>
      post<ProjectCreation>(`/devices/${encodeURIComponent(device)}/projects`, { id, name, sourceProjectId: source?.projectId, sourcePath: source?.path || undefined }),
    projectCreation: (device: string, id: string, signal: AbortSignal) =>
      request<ProjectCreation>(`/devices/${encodeURIComponent(device)}/project-creations/${encodeURIComponent(id)}`, { signal }),
    resumeMemberTask: (id: string, requestID: string, turn: number, prompt: string) =>
      post<Task>("/shared", { Action: "resume", ID: id, RequestID: requestID, Turn: turn, Prompt: prompt }),
    create: (task: Omit<Task, "status"> & { bot?: BotPick; spaceId?: string; continueFrom?: string; originSessionId?: string }) => post<Task>("/tasks", task),
    workflowModels: (space: string, signal?: AbortSignal) => request<WorkflowCatalog>(`/workflow-models${querySpace(space)}`, { signal }),
    workflowProfile: (space: string, source: WorkflowLocation, signal?: AbortSignal) => {
      const query = new URLSearchParams({ space, deviceId: source.deviceId, projectId: source.projectId, repository: source.repository ?? "" });
      return request<WorkflowProfile>(`/workflow-profile?${query}`, { signal });
    },
    saveWorkflowProfile: (profile: WorkflowProfile) => request<WorkflowProfile>("/workflow-profile", {
      method: "PUT", body: JSON.stringify(profile), headers: { "Content-Type": "application/json" },
    }),
    botMatch: (scope: BotScope, prompt: string, signal?: AbortSignal) =>
      post<BotMatch>("/bot-match" + querySpace(scope.spaceId), { ...scope, prompt }, signal),
    botRules: ({ spaceId, deviceId, agent, projectId }: BotScope, signal?: AbortSignal) => {
      const query = new URLSearchParams({ space: spaceId, deviceId, agent, projectId });
      return request<BotRuleSet>("/bot-rules?" + query, { signal });
    },
    saveBotRules: (payload: BotRuleSet) => request<BotRuleSet>("/bot-rules", {
      method: "PUT", headers: { "Content-Type": "application/json" }, body: JSON.stringify(payload),
    }),
    workflowBots: (space: string, signal?: AbortSignal) => request<WorkflowBot[]>(`/workflow-bots${querySpace(space)}`, { signal }),
    saveWorkflowBot: (bot: WorkflowBot) => request<WorkflowBot>(`/workflow-bots/${encodeURIComponent(bot.id)}`, {
      method: "PUT", body: JSON.stringify(bot), headers: { "Content-Type": "application/json" },
    }),
    removeWorkflowBot: (id: string) => request<void>(`/workflow-bots/${encodeURIComponent(id)}`, { method: "DELETE" }),
    workflowLocations: (space: string, source: WorkflowLocation, signal?: AbortSignal) => {
      const query = new URLSearchParams({ space, deviceId: source.deviceId, projectId: source.projectId, repository: source.repository ?? "" });
      return request<WorkflowLocation[]>(`/workflow-project-locations?${query}`, { signal });
    },
    createWorkflow: (input: WorkflowInput) => post<WorkflowRun>("/workflows", input),
    workflow: (id: string, signal?: AbortSignal) => request<WorkflowRun>(`/workflows/${encodeURIComponent(id)}`, { signal }),
    workflowAcceptances: (space?: string, signal?: AbortSignal) =>
      livePages.read({ kind: "acceptances", space }, signal, signal => request<WorkflowAcceptanceItem[]>(`/workflow-acceptances${querySpace(space)}`, { signal })),
    decideWorkflowAcceptance: (id: string, candidate: string, decision: WorkflowDecision, note: string, signal?: AbortSignal) =>
      post<WorkflowAcceptance>(`/workflows/${encodeURIComponent(id)}/acceptance`, { candidate, decision, note }, signal),
    task: (id: string, signal?: AbortSignal) => request<Task>(`/tasks/${encodeURIComponent(id)}`, { signal }),
    control: (id: string, data: Control) => workspace
      ? post<void>("/shared", { Action: "control", ID: id, Control: data }).then(() => ({ id: data.id }))
      : post<{ id: string }>(`/tasks/${encodeURIComponent(id)}/controls`, data),
    register: (data: Registration) => post<void>("/notifications", data),
    removePush: (provider: Provider) => request<void>(`/notifications/${provider}`, { method: "DELETE" }),
  };
}

export type API = ReturnType<typeof apiFor>;
export type DeviceOverview = Awaited<ReturnType<API["deviceOverview"]>>;

export function randomID(prefix: string): string {
  // These are idempotency labels, not credentials.
  return `${prefix}-${Date.now().toString(36)}-${Math.random().toString(36).slice(2)}`;
}

export function errorMessage(error: unknown): string {
  if (error instanceof APIError) return error.message;
  if (error instanceof Error && /network request failed|failed to fetch|load failed/i.test(error.message)) {
    return "无法连接 Hub，请检查 HTTPS 地址和网络连接";
  }
  return error instanceof Error ? error.message : "操作失败";
}

export type SkillMode = "sync" | "receive" | "pinned";
export type SkillTarget = { device: string; agent: string; mode: SkillMode; pin?: number; useHub?: boolean };
export type SkillAction = {
  Action: "assign" | "create" | "edit" | "archive" | "delete" | "restore" | "compare" | "confirm" | "dismiss" | "pause" | "resume" | "sync" | "import";
  ReviewID?: string; Agents?: string[]; Choices?: SkillChoice[];
  Base?: number; Name?: string; Text?: string; Path?: string; Archive?: string; Revision?: number;
  Assignments?: Record<string, SkillTarget[]>; Device?: string; Agent?: string; Folder?: string; Previous?: string; Checksum?: string;
};
export type LocalSkill = { Name: string; Agent: string; Files: number; Checksum?: string; Error?: string };
export type SkillInstall = { Checkout?: string; LocalAgent?: string; Name: string; Agent: string; Version: number; Source: "hub" | "same" | "local" | "alias" | "blocked"; Error?: string; Checksum?: string };
export type SkillChoice = { Name: string; Action: "upload" | "replace" | "download" | "reuse" };
export type SkillReviewItem = { Name: string; Files: number; Checksum?: string; Error?: string };
export type SkillReview = { ID: string; Directory: string; Previous: string; Base: number; Expires: number; Exists: boolean; Items: SkillReviewItem[] };
export type SkillReport = {
  DirectorySetup?: boolean; Suggested?: string; Ack?: string; Review?: SkillReview; SetupError?: string;
  Seen: number; Directory: string; BaseDir?: string; Paused: boolean; Error: string; Revision: number; Conflicts: number;
  Command: { ID: string }; Center?: boolean; Agents?: string[]; Installs?: SkillInstall[]; Local?: LocalSkill[];
};
export type SkillPage = {
  checksums: Record<string, string>;
  primary: boolean; now: number; versions: { Revision: number; Time: number; Device: string }[];
  files: Record<string, { size: number; digest: string; executable?: boolean }>;
  reports: Record<string, SkillReport>; devices: Device[]; history: Record<string, number[]>;
  targets: Record<string, SkillTarget[]>; enrolled: Record<string, string[]>;
};
