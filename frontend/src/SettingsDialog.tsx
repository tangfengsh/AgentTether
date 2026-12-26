import React, { useEffect, useState } from "react";
import { Platform, Pressable, StyleSheet, Switch, Text, View, useWindowDimensions } from "react-native";

import { errorMessage, type API, type Profile } from "./api";
import { appearanceModes, setAppearancePreference, useAppearancePreference } from "./appearance";
import type { DesktopNotificationSettings } from "./DesktopNotifications";
import { DesktopUpdates } from "./DesktopUpdates";
import { HubLatency } from "./HubLatency";
import { peerOrigin, trustedHubPair } from "./hubPair";
import { PrimaryHubUpdate } from "./PrimaryHubUpdate";
import { label, languages, t, useLanguage } from "./i18n";
import { LanguageOptions } from "./LanguageSelector";
import { copyText, harmonySettings, notificationRegistration, notificationUnavailable, readNotificationPreference, saveNotificationPreference, windowsDesktop, type supportedProvider } from "./platform";
import { Action, colors, common, Dialog, Notice } from "./ui";

export function SettingsRow({ title, value, detail, onPress, disabled = false, expanded, navigate = true }: {
  title: string; value?: string; detail?: string; onPress: () => void; disabled?: boolean; expanded?: boolean; navigate?: boolean;
}) {
  return <Pressable accessibilityRole="button" accessibilityLabel={title} accessibilityHint={detail ?? value}
    accessibilityState={{ disabled, expanded }} onPress={onPress} disabled={disabled}
    style={({ pressed }) => [styles.row, pressed && styles.pressed, disabled && styles.disabled]}>
    {detail ? <View style={styles.rowBody}>
      <Text style={common.label}>{title}</Text>
      <Text style={common.muted}>{detail}</Text>
    </View> : <Text style={styles.rowTitle}>{title}</Text>}
    {!!value && <Text style={styles.rowValue}>{value}</Text>}
    {navigate && <Text accessible={false} style={styles.chevron}>{expanded ? "⌄" : "›"}</Text>}
  </Pressable>;
}

function DesktopUpdateSettings() {
  const [expanded, setExpanded] = useState(false);
  if (Platform.OS !== "web" || !windowsDesktop) return null;
  return <>
    <SettingsRow title={label("桌面版")} value={window.AgentTetherDesktopVersion ? `v${window.AgentTetherDesktopVersion}` : undefined}
      expanded={expanded} onPress={() => setExpanded((open) => !open)} />
    {expanded && <View style={styles.options}><DesktopUpdates /></View>}
  </>;
}

export function SettingsDialog({ onRules, hubMenu, api, profile, provider, desktopNotifications, close, onMemberAccount, onSkills, onSpaces, onLink, onDesktopLink, onUpdates, onHubJoin, onSessions, onPassword, onLogout, onSwitchHub, onFeed, onSharing, onBots, onWorkflows }: {
  api: API; profile: Profile; provider: ReturnType<typeof supportedProvider>; desktopNotifications: DesktopNotificationSettings; close: () => void;
  hubMenu?: React.ReactNode; onRules?: () => void;
  onFeed: () => void; onSharing?: () => void; onBots?: () => void; onWorkflows?: () => void;
  onHubJoin?: () => void;
  onMemberAccount: () => void; onSkills: () => void; onSpaces?: () => void; onLink?: () => void; onDesktopLink?: () => void; onUpdates?: () => void; onSessions: () => void; onPassword: () => void;
  onLogout: () => Promise<void>; onSwitchHub?: () => Promise<void>;
}) {
  const preference = useLanguage();
  const appearance = useAppearancePreference();
  const { width } = useWindowDimensions();
  const [languageOpen, setLanguageOpen] = useState(false);
  const [appearanceOpen, setAppearanceOpen] = useState(false);
  const [primaryUpdate, setPrimaryUpdate] = useState(false);
  const canManagePrimary = !profile.member && profile.client === "web" && profile.hubPair?.node === "office";
  const [rules, setRules] = useState<Record<string, "on" | "off">>();
  const [notificationDetails, setNotificationDetails] = useState(false);
  const [latency, setLatency] = useState(false);
  const [copied, setCopied] = useState(false);
  const [showAddress, setShowAddress] = useState(false);
  const [enabled, setEnabled] = useState(false);
  const [busy, setBusy] = useState(false);
  const [status, setStatus] = useState("");
  const [error, setError] = useState("");
  const [switching, setSwitching] = useState(false);
  const [switchError, setSwitchError] = useState("");
  useEffect(() => {
    let active = true;
    void readNotificationPreference(profile.replyScope).then((value) => { if (active) setEnabled(value); }).catch(() => {});
    return () => { active = false; };
  }, []);

  async function run(operation: () => Promise<void>) {
    setBusy(true);
    setError("");
    setStatus("");
    try { await operation(); }
    catch (failure) { setError(errorMessage(failure)); }
    finally { setBusy(false); }
  }
  const enable = () => run(async () => {
    await api.register(await notificationRegistration(profile));
    await saveNotificationPreference(true, profile.replyScope);
    setEnabled(true);
    setStatus("本设备的通知订阅已登记");
  });
  const disable = (notificationProvider: NonNullable<typeof provider>) => run(async () => {
    await api.removePush(notificationProvider);
    await saveNotificationPreference(false, profile.replyScope);
    setEnabled(false);
    setStatus("本设备已停止接收通知");
  });
  async function copyAddress() {
    try { await copyText(api.origin); setCopied(true); setShowAddress(false); }
    catch { setShowAddress(true); }
  }
  async function switchHub() {
    if (!onSwitchHub || switching) return;
    setSwitching(true);
    setSwitchError("");
    try { await onSwitchHub(); }
    catch (failure) { setSwitchError(errorMessage(failure)); }
    finally { setSwitching(false); }
  }

  const currentLanguage = languages.find((item) => item.id === preference)?.name ?? t("systemLanguage");
  const appearanceLabels = { system: t("systemLanguage"), light: label("浅色"), dark: label("深色") };
  const currentAppearance = appearance.preference === "system"
    ? appearanceLabels.system + " · " + appearanceLabels[appearance.scheme] : appearanceLabels[appearance.preference];
  const openAppSettings = harmonySettings();
  // Older shells include a leading v and an internal build number. Show only the installed version.
  const shellVersion = openAppSettings && Platform.OS === "web"
    ? window.AgentTetherHarmonyVersion?.match(/^v?(\d+\.\d+\.\d+)(?: #\d+)?$/)?.[1] : undefined;
  const ota = openAppSettings && Platform.OS === "web"
    ? document.querySelector<HTMLMetaElement>('meta[name="agenttether-ota"]')?.content.match(/^[1-9]\d{0,8}$/)?.[0] : undefined;
  const pair = trustedHubPair(profile.hubPair);
  const peer = pair && peerOrigin(pair, api.origin);
  const primary = api.origin === pair?.home;
  return <Dialog title={label("设置")} close={close} bottom={width < 600} footer={
    <View style={styles.footer}>
      <Pressable accessibilityRole="button" accessibilityLabel={label("退出登录")} disabled={busy} onPress={() => void run(onLogout)}
        style={({ pressed }) => [styles.logout, pressed && styles.pressed, busy && styles.disabled]}>
        <Text style={styles.logoutText}>{label("退出登录")}</Text>
      </Pressable>
    </View>
  }>
    <View style={styles.group} testID="current-hub">
      <View style={styles.summary}>
        <View style={styles.summaryBody}>
          <Text accessibilityRole="header" style={styles.summaryTitle}>{label("当前 Hub")}{peer ? " · " + label(primary ? "主线路" : "备用线路") : ""}</Text>
          <Text selectable style={styles.address}>{showAddress ? api.origin : api.origin.replace(/^https?:\/\//, "")}</Text>
        </View>
        <Action label={label(copied ? "已复制" : "复制地址")} kind="quiet" compact onPress={() => void copyAddress()} />
      </View>
      {showAddress && <View style={styles.options}><Notice message={label("长按选择并复制原文。")} /></View>}
      {!!onSwitchHub && !!peer &&
        <SettingsRow title={label(primary ? "切换到备用线路" : "切回主线路")}
          detail={peer.replace(/^https?:\/\//, "")} value={switching ? label("正在切换…") : label("同一 Hub")}
          disabled={busy || switching} onPress={() => void switchHub()} />}
      {!!switchError && <View style={styles.options}><Notice message={switchError} danger /></View>}
      <SettingsRow title={label(peer ? "测试主备线路延迟" : "测试当前 Hub 延迟")} expanded={latency} onPress={() => setLatency((open) => !open)} />
      {latency && <View style={styles.options}><HubLatency origin={api.origin} hubPair={profile.hubPair} /></View>}
      {!!onHubJoin && <SettingsRow title={label("主备配对")} onPress={onHubJoin} />}
    </View>
    <View style={styles.group} testID="hub-directory">
      {hubMenu}
      <SettingsRow title={label("跨 Hub 会话")} onPress={onFeed} />
    </View>
    <View style={styles.section}>
      <Text accessibilityRole="header" style={styles.sectionTitle}>{label("当前 Hub 设置")}</Text>
      <View style={styles.group}>
        {!!onSharing && <SettingsRow title={label("共享与用户")} onPress={onSharing} />}
        {!!onBots && <SettingsRow title={label("管理 Bot")} onPress={onBots} />}
        {!!onWorkflows && <SettingsRow title={label("多机工作流")} onPress={onWorkflows} />}
        {profile.member
          ? <SettingsRow title={label("共享账号")} value={profile.member.Name} onPress={onMemberAccount} />
          : <SettingsRow title={label("技能中心")} value={label("Worker 目录与同步")} onPress={onSkills} />}
        {!!onSpaces && <SettingsRow title={t("manageSpaces")} onPress={onSpaces} />}
        {canManagePrimary && <>
          <SettingsRow title={label("升级主 Hub")} expanded={primaryUpdate} onPress={() => setPrimaryUpdate((open) => !open)} />
          {primaryUpdate && <View style={styles.options}><PrimaryHubUpdate api={api} /></View>}
        </>}
        {!!onLink && <SettingsRow title={label("连接手机")} onPress={onLink} />}
        {!!onDesktopLink && <SettingsRow title={label("配对桌面版")} onPress={onDesktopLink} />}
        {!!onUpdates && <SettingsRow title={label("Worker 更新")} onPress={onUpdates} />}
      </View>
    </View>
    <View style={styles.section}>
      <Text accessibilityRole="header" style={styles.sectionTitle}>{label("使用偏好")}</Text>
      <View style={styles.group}>
        {appearance.available && <>
          <SettingsRow title={label("外观")} value={currentAppearance} expanded={appearanceOpen}
            onPress={() => setAppearanceOpen((open) => !open)} />
          {appearanceOpen && <View accessibilityRole="radiogroup" accessibilityLabel={label("外观")} style={[styles.options, common.row]}>
            {appearanceModes.map((mode) => <Action key={mode} role="radio" label={appearanceLabels[mode]}
              selected={mode === appearance.preference} onPress={() => setAppearancePreference(mode)} />)}
          </View>}
        </>}
        {!profile.member && <SettingsRow title={label("通知分类")} expanded={!!rules} onPress={() => {
          if (rules) setRules(undefined);
          else void run(async () => setRules((await api.spaces()).notifications ?? {}));
        }} />}
        {rules && [["approval","操作审批"],["question","等待回答"],["completed","任务完成"],["failed","任务失败"],["local","本机会话回合结果"]].map(([id, name]) => {
          const rule = "event-" + id;
          const checked = (rules[rule] ?? (id === "local" ? "off" : "on")) === "on";
          return <View key={id} style={styles.row}>
            <Text style={styles.rowTitle}>{label(name!)}</Text>
            <Switch value={checked} accessibilityLabel={label(name!)} disabled={busy} onValueChange={yes => void run(async () => {
              const mode = yes ? "on" : "off";
              await api.notificationRule(rule,mode);
              setRules({ ...rules, [rule]: mode }); onRules?.();
            })} />
          </View>;
        })}
        <DesktopUpdateSettings />
        {openAppSettings && <SettingsRow title={shellVersion ? t("appVersion") : t("appSettings")}
          detail={[shellVersion && "App " + shellVersion, ota && "OTA " + ota].filter(Boolean).join("   ·   ")} onPress={openAppSettings} />}
        <SettingsRow title={t("language")} value={currentLanguage} expanded={languageOpen} onPress={() => setLanguageOpen((open) => !open)} />
        {languageOpen && <View style={styles.options}><LanguageOptions /></View>}
        {windowsDesktop ? desktopNotifications.available ? <>
          <View style={styles.row}>
            <View style={styles.notificationLabel}>
              <Text style={styles.rowTitle}>{label("桌面通知")}</Text>
              <Text style={common.muted}>{label("后台提醒审批、待回答和本机派发的任务结果。")}</Text>
            </View>
            <Switch accessibilityLabel={label("桌面通知")} value={desktopNotifications.enabled}
              disabled={!desktopNotifications.ready || desktopNotifications.saving} onValueChange={desktopNotifications.change}
              trackColor={{ false: colors.line, true: colors.accent }} />
          </View>
          {desktopNotifications.failed && <View style={styles.options}><Notice danger message={label("无法保存桌面通知设置")}/></View>}
        </> : <>
          <SettingsRow title={label("桌面通知")} value={label("暂不可用")} expanded={notificationDetails}
            onPress={() => setNotificationDetails((open) => !open)} />
          {notificationDetails && <View style={styles.options}><Notice message={label(notificationUnavailable(profile))} /></View>}
        </> : provider ? <>
          <SettingsRow title={label(enabled ? "刷新通知订阅" : "开启通知")} onPress={() => void enable()} disabled={busy} navigate={false} />
          {enabled && <SettingsRow title={label("关闭本设备通知")} onPress={() => void disable(provider)} disabled={busy} navigate={false} />}
        </> : <>
          <SettingsRow title={label("通知")} value={label("暂不可用")} expanded={notificationDetails}
            onPress={() => setNotificationDetails((open) => !open)} />
          {notificationDetails && <View style={styles.options}><Notice message={label(notificationUnavailable(profile))} /></View>}
        </>}
      </View>
    </View>
    {!profile.member && <View style={styles.section}>
      <Text accessibilityRole="header" style={styles.sectionTitle}>{label("账号管理")}</Text>
      <View style={styles.group}>
        <SettingsRow title={label("登录会话")} onPress={onSessions} />
        <SettingsRow title={label("Hub 密码")} onPress={onPassword} />
      </View>
    </View>}
    {!!status && <Notice message={label(status)} />}
    {!!error && <Notice danger message={label(error)} />}
  </Dialog>;
}

const styles = StyleSheet.create({
  summary: { flexDirection: "row", alignItems: "center", gap: 4, paddingHorizontal: 11, paddingVertical: 7,
    backgroundColor: colors.greenWash },
  summaryBody: { flex: 1, minWidth: 0, gap: 3 },
  summaryTitle: { ...common.label, color: colors.accent },
  address: { ...common.muted, flexShrink: 1 },
  section: { gap: 5 },
  sectionTitle: { ...common.muted, fontWeight: "600", paddingLeft: 2 },
  group: { gap: 1, borderWidth: 1, borderColor: colors.line, backgroundColor: colors.line, borderRadius: 11, overflow: "hidden" },
  row: { minHeight: 44, paddingVertical: 6, paddingHorizontal: 11, backgroundColor: colors.panel,
    flexDirection: "row", alignItems: "center", gap: 8 },
  rowTitle: { ...common.text, fontWeight: "600", flex: 1, minWidth: 0 },
  rowBody: { flex: 1, minWidth: 0, gap: 2 },
  notificationLabel: { flex: 1, minWidth: 0, gap: 2 },
  rowValue: { ...common.muted, flexShrink: 1, minWidth: 0, maxWidth: "55%" },
  chevron: { color: colors.subtle, fontSize: 20, lineHeight: 23 },
  options: { padding: 9, backgroundColor: colors.bg },
  footer: { alignItems: "flex-start", borderTopWidth: 1, borderColor: colors.line, paddingTop: 2 },
  logout: { minHeight: 44, paddingHorizontal: 10, justifyContent: "center", borderRadius: 9 },
  logoutText: { ...common.label, color: colors.danger },
  pressed: { backgroundColor: colors.raised },
  disabled: { opacity: 0.55 },
});
