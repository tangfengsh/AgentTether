import React, { useEffect, useState } from "react";
import { Text, View } from "react-native";
import { label, language } from "./i18n";

import { APIError, errorMessage, type API, type LoginManagementAccess, type LoginSession } from "./api";
import { Action, Chip, common, Dialog, Field, Notice } from "./ui";

const clients: Record<LoginSession["client"], string> = {
  web: "Hub 管理端", "mobile-web": "公网浏览器", ios: "iOS App", android: "Android App",
};
const deviceTypes = { phone: "手机", tablet: "平板", desktop: "电脑" };

function formatTime(timestamp: number) {
  return new Date(timestamp).toLocaleString(language());
}

export function LoginSessionsDialog({ api, adminConsole, access, onAccessChange, active, close, onLogout }: {
  api: API; adminConsole: boolean; access?: LoginManagementAccess; onAccessChange: (access?: LoginManagementAccess) => void;
  active: boolean; close: () => void; onLogout: () => Promise<void>;
}) {
  const [items, setItems] = useState<LoginSession[]>();
  const [credential, setCredential] = useState("");
  const [nameDraft, setNameDraft] = useState<string>();
  const [confirm, setConfirm] = useState<string>();
  const [busy, setBusy] = useState(false);
  const [loadError, setLoadError] = useState("");
  const [error, setError] = useState("");
  const needsCredential = !adminConsole && !access;
  useEffect(() => {
    if (!active || busy) return;
    const request = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    async function refresh() {
      try {
        const items = await api.loginSessions(request.signal);
        if (!request.signal.aborted) { setItems(items); setLoadError(""); }
      } catch (error) {
        if (request.signal.aborted) return;
        setLoadError(errorMessage(error));
      }
      if (!request.signal.aborted) timer = setTimeout(() => void refresh(), 4_000);
    }
    void refresh();
    return () => { request.abort(); clearTimeout(timer); };
  }, [api, active, busy]);

  async function perform(action: () => Promise<void>) {
    setBusy(true);
    setError("");
    try { await action(); }
    catch (error) { setError(errorMessage(error)); }
    finally { setBusy(false); }
  }

  function disconnect(id: string) {
    const value = credential;
    setCredential("");
    return perform(async () => {
      const authorization = needsCredential ? await api.unlockLoginManagement(value) : access;
      if (needsCredential) onAccessChange(authorization);
      try { await api.revokeLoginSession(id, authorization); }
      catch (error) {
        if (authorization && error instanceof APIError && error.status === 403) onAccessChange(undefined);
        if (!(error instanceof APIError && error.status === 404)) throw error;
      }
      setItems((items) => items?.filter((item) => item.id !== id));
      setConfirm(undefined);
    });
  }

  function saveName() {
    const name = nameDraft?.trim() ?? "";
    return perform(async () => {
      await api.nameLoginSession(name);
      setItems((items) => items?.map((item) => item.current ? { ...item, name } : item));
      setNameDraft(undefined);
    });
  }

  return <Dialog title={label("登录会话")} close={close}>
    {!!loadError && <Notice danger message={label(loadError)} />}
    {!confirm && !!error && <Notice danger message={label(error)} />}
    {!items && !loadError && <Notice message={label("正在加载登录会话…")} />}
    {items?.map((item) => {
      const client = item.memberName && item.client === "web" ? label("浏览器") : label(clients[item.client] ?? item.client);
      const device = item.device;
      const title = item.memberName || item.name || device?.model || device?.family || item.label || client;
      const reference = label("会话编号 {p0}", { p0: item.id.slice(-8) });
      const recent = !!item.lastActiveAt && Date.now() - item.lastActiveAt < 60_000;
      const nativeSystem = item.client === "ios" ? "iOS" : item.client === "android" ? "Android" : "";
      const system = device?.system || nativeSystem;
      const deviceType = device?.type && deviceTypes[device.type];
      const mobileDevice = device?.type === "phone" || device?.type === "tablet";
      return <View key={item.id} style={common.card} testID="login-session-card">
        <View style={[common.row, { justifyContent: "space-between" }]}>
          <Text style={[common.label, { flexShrink: 1 }]}>{title}</Text>
          {item.current ? <Chip tone="good">{label("当前会话")}</Chip> : recent ? <Chip tone="info">{label("近 1 分钟活跃")}</Chip> : null}
        </View>
        <Text style={common.muted}>{item.memberName ? label("成员 · {email}", { email: item.memberEmail ?? "" }) : label("Hub 所有者")}</Text>
        <Text style={common.muted}>{[title !== client && client, !device && title !== item.label && item.label, reference].filter(Boolean).join(" · ")}</Text>
        <Text style={common.muted}>{label("最近活动")} {item.lastActiveAt ? formatTime(item.lastActiveAt) : label("暂无记录")}</Text>
        {!!device?.browser && <Text style={common.muted}>{label("浏览器")} {[device.browser, device.browserVersion].filter(Boolean).join(" ")}</Text>}
        {!!system && <Text style={common.muted}>{label("系统")} {[system, device?.systemVersion].filter(Boolean).join(" ")}</Text>}
        {!!deviceType && <Text style={common.muted}>{label("设备类型")} {[label(deviceType), device?.family !== title && device?.family].filter(Boolean).join(" · ")}</Text>}
        {!!device?.model && device.model !== title && <Text style={common.muted}>{label("型号")} {device.model}</Text>}
        {mobileDevice && !device?.model && <Text style={common.muted}>{label("具体型号 浏览器未提供")}</Text>}
        {!item.memberName && !device && !item.label && !nativeSystem && <Text style={common.muted}>{label("设备信息待上报")}</Text>}
        {!!item.createdAt && <Text style={common.muted}>{label("登录时间")} {formatTime(item.createdAt)}</Text>}
        {!!item.expiresAt && <Text style={common.muted}>{label("有效至 {time}", { time: formatTime(item.expiresAt) })}</Text>}
        {item.current ? <>
          {nameDraft !== undefined && <Field label={label("设备名称")} placeholder={label("例如：我的手机、公司电脑")}
            value={nameDraft} onChangeText={setNameDraft} editable={!busy} maxLength={40} />}
          <View style={common.row}>
            {nameDraft !== undefined ? <>
              <Action label={label("保存名称")} kind="primary" disabled={busy} onPress={() => void saveName()} />
              <Action label={label("取消")} disabled={busy} onPress={() => { setError(""); setNameDraft(undefined); }} />
            </> : <Action label={item.name ? label("修改设备名称") : label("设置设备名称")} disabled={busy}
              onPress={() => { setError(""); setNameDraft(item.name ?? ""); }} />}
            <Action label={label("退出登录")} kind="danger" disabled={busy} onPress={() => void perform(onLogout)} />
          </View>
        </> : confirm === item.id ? <>
          <Notice message={label("断开「{p0}」（{p1}）后，该设备需要重新登录。", { p0: title, p1: reference })} />
          {needsCredential && <>
            <Field label={label("Hub 密码或管理员令牌")} value={credential} onChangeText={setCredential}
              autoCapitalize="none" autoCorrect={false} autoComplete="current-password" secureTextEntry editable={!busy} />
            <Text style={common.muted}>{label("首次设置密码前可使用管理员令牌。")}</Text>
          </>}
          {!!error && <Notice danger message={label(error)} />}
          <View style={common.row}>
            <Action label={label("确认断开")} kind="danger" disabled={busy || (needsCredential && !credential.trim())}
              onPress={() => void disconnect(item.id)} />
            <Action label={label("取消")} disabled={busy} onPress={() => { setConfirm(undefined); setCredential(""); setError(""); }} />
          </View>
        </> : <View style={common.row}>
          <Action label={label("断开会话")} disabled={busy} onPress={() => { setError(""); setCredential(""); setConfirm(item.id); }} />
        </View>}
      </View>;
    })}
  </Dialog>;
}
