import React, { useEffect, useState } from "react";
import { Text, View } from "react-native";

import { type API, type HubJoinStatus, errorMessage } from "./api";
import { label } from "./i18n";
import { Action, common, Dialog, Notice } from "./ui";

export function HubJoinDialog({ api, close }: { api: API; close: () => void }) {
  const [status, setStatus] = useState<HubJoinStatus | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    if (busy) return;
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    async function load() {
      try {
        setStatus(await api.hubJoinStatus(controller.signal));
        if (!controller.signal.aborted) setError("");
      } catch (e) {
        if (!controller.signal.aborted) setError(errorMessage(e));
      } finally {
        if (!controller.signal.aborted) timer = setTimeout(() => void load(), 2000);
      }
    }
    void load();
    return () => {
      controller.abort();
      clearTimeout(timer);
    };
  }, [api, busy]);

  async function change(action: "open" | "close" | "approve", id?: string, code?: string) {
    setBusy(true);
    setError("");
    try {
      setStatus(await api.changeHubJoin(action, id, code));
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  }

  const connected = status?.lastSyncAt && Date.now() - status.lastSyncAt < 60_000;
  const open = Boolean(status?.expiresAt && status.expiresAt > Date.now());
  return <Dialog title={label("添加备用 Hub")} close={close}>
    {!!error && <Notice danger message={label(error)} />}
    {connected ? <Notice message={label("备用 Hub 已连接并完成同步。")} /> :
      status && !open ? <>
        <Text style={common.muted}>{label("开启配对后，请在备用 Hub 上输入本 Hub 的公网 HTTPS 地址。")}</Text>
        <Action label={label("开启配对窗口（10 分钟）")} disabled={busy} kind="primary" onPress={() => void change("open")} />
      </> : open && status ? <>
        <Notice message={label(status.approved ? "已授权，等待备用 Hub 连接并完成同步。" : "请核对备用 Hub 显示的短码。")} />
        {!status.pending.length && <Text style={common.muted}>{label("正在等待备用 Hub 发起请求。")}</Text>}
        {status.pending.map((candidate) => <View key={candidate.id} style={{ gap: 5 }}>
          <Text style={common.label}>{candidate.name}</Text>
          <Text selectable style={common.muted}>{candidate.web}</Text>
          <Text selectable style={common.label}>{candidate.code}</Text>
          {!status.approved && <Action label={label("短码一致，允许连接")} disabled={busy}
            onPress={() => void change("approve", candidate.id, candidate.code)} />}
        </View>)}
        {!status.approved && <Action label={label("关闭配对窗口")} disabled={busy} kind="quiet" onPress={() => void change("close")} />}
      </> : <Text style={common.muted}>{label("正在读取…")}</Text>}
  </Dialog>;
}
