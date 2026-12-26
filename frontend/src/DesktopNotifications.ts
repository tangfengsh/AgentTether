import { useEffect, useRef, useState } from "react";
import { Platform } from "react-native";

import { APIError, type API, type Approval, type Device, type Session, type SpaceList } from "./api";
import { label } from "./i18n";
import { defaultSpaceId, sessionRoute } from "./links";
import { timedRequest } from "./requestTimeout";

type Watch = { scope: string; sessionId: string; spaceId?: string; target?: string };
type State = { enabled: boolean; watches?: Watch[] | null; failed?: boolean };

export function useDesktopNotifications(api: API, scope: string | undefined, spaces: SpaceList | undefined,
  devices: Device[] | undefined, approvals: Approval[] | undefined, sessions: Session[] | undefined) {
  const bridge = Platform.OS === "web" && window.AgentTetherDesktopNotifications ? window.chrome?.webview : undefined;
  const [state, setState] = useState<State>();
  const [saving, setSaving] = useState(false);
  const seenApprovals = useRef<Set<string> | undefined>(undefined);
  const latestSessions = useRef(sessions);
  latestSessions.current = sessions;
  const spacePreferences = useRef(spaces?.notifications);
  const enabled = !!bridge && state?.enabled === true;
  spacePreferences.current = spaces?.notifications;

  useEffect(() => {
    if (!bridge) return;
    const onMessage = (event: MessageEvent) => {
      const value = event.data;
      if (value?.kind !== "desktop-notifications-state" || typeof value.enabled !== "boolean") return;
      setState(value);
      setSaving(false);
    };
    bridge.addEventListener("message", onMessage);
    bridge.postMessage({ kind: "desktop-notifications-state" });
    return () => bridge.removeEventListener("message", onMessage);
  }, [bridge]);

  useEffect(() => {
    seenApprovals.current = undefined;
  }, [enabled, api]);

  useEffect(() => {
    if (!bridge || !enabled || !approvals) return;
    const previous = seenApprovals.current;
    if (!previous) {
      seenApprovals.current = new Set(approvals.map((item) => item.id));
      return;
    }
    if (!devices) return;
    for (const approval of approvals) {
      if (previous.has(approval.id)) continue;
      previous.add(approval.id);
      const space = devices.find((device) => device.id === approval.deviceId)?.spaceId ?? defaultSpaceId;
      const route = sessionRoute({ sessionId: approval.sessionId, approvalId: approval.id });
      if (spacePreferences.current?.[space] === "off" || spacePreferences.current?.["mute-" + approval.sessionId] === "off" ||
        spacePreferences.current?.[approval.questions?.length ? "event-question" : "event-approval"] === "off" || !route?.approvalId) continue;
      bridge.postMessage({
        kind: "desktop-notifications-show",
        notification: { ...route, body: label(approval.questions?.length ? "Agent 正在等待你的回答" : "有一项操作等待审批") },
      });
    }
    if (previous.size > 512) seenApprovals.current = new Set([...previous].slice(-512));
  }, [api, approvals, devices, bridge, enabled]);

  function watch(sessionId: string, spaceId?: string, target?: string) {
    if (!bridge || !enabled || !scope) return;
    bridge.postMessage({ kind: "desktop-notifications-watch", watch: { scope, sessionId, spaceId, target } });
  }

  const watches = state?.watches;
  useEffect(() => {
    if (!bridge || !enabled || !scope || !watches?.some((item) => item.scope === scope)) return;
    const request = new AbortController();
    const pending = watches.filter((item) => item.scope === scope);
    let timer: ReturnType<typeof setTimeout>;
    const inspect = async (item: Watch) => {
      const recent = latestSessions.current?.find((session) => session.id === item.sessionId);
      let status = recent?.status;
      let space = recent?.spaceId ?? item.spaceId ?? defaultSpaceId;
      try {
        if (!status) {
          const key = item.sessionId.slice(2);
          if (item.sessionId.startsWith("w-")) {
            const run = await timedRequest(request.signal, 6000, (signal) => api.workflow(key, signal));
            status = run.status;
            space = run.spaceId;
          } else {
            status = (await timedRequest(request.signal, 6000, (signal) => api.task(key, signal))).status;
          }
        }
      } catch (error) {
        if (error instanceof APIError && error.status === 401) request.abort();
        return;
      }
      if (request.signal.aborted || !["completed", "failed", "stopped", "cancelled"].includes(status)) return;
      const body = spacePreferences.current?.[space] === "off" || spacePreferences.current?.["mute-" + item.sessionId] === "off" ||
        spacePreferences.current?.["event-" + status] === "off" ? "" :
        status === "completed" ? label("你派发的任务已完成") : status === "failed" ? label("你派发的任务执行失败") : "";
      bridge.postMessage({ kind: "desktop-notifications-finish", watch: item, notification: { body } });
    };
    const refresh = async () => {
      await Promise.all(pending.map(inspect));
      if (!request.signal.aborted) timer = setTimeout(() => void refresh(), 8000);
    };
    void refresh();
    return () => { request.abort(); clearTimeout(timer); };
  }, [api, bridge, enabled, scope, watches]);

  function change(value: boolean) {
    if (!bridge || saving) return;
    setSaving(true);
    bridge.postMessage({ kind: "desktop-notifications-change", enabled: value });
  }

  return { available: !!bridge, ready: !!state, enabled, saving, failed: state?.failed, change, watch };
}

export type DesktopNotificationSettings = Pick<ReturnType<typeof useDesktopNotifications>,
  "available" | "ready" | "enabled" | "saving" | "failed" | "change">;
