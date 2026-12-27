import React, { useEffect, useState } from "react";
import { ActivityIndicator, StyleSheet, Text, View } from "react-native";

import { label } from "./i18n";
import { Action, colors, common, Notice } from "./ui";

const messages = {
  checking: "正在检查桌面版更新…",
  current: "已经是最新版本",
  available: "有新版本可安装",
  unavailable: "暂时无法检查桌面版更新",
  unconfigured: "这个安装包没有配置桌面版更新渠道",
  installing: "正在安装桌面版更新…",
  restarting: "正在重启桌面版…",
  failed: "更新未完成，请重试",
} as const;

const steps = {
  download: "下载更新",
  verify: "校验更新",
  replace: "安装更新",
  restart: "正在重启桌面版…",
} as const;

const reasons = {
  busy: "另一项桌面更新正在进行，请稍后重试。",
  locked: "程序文件正被占用。",
  denied: "Windows 拒绝访问，请检查程序目录的写入权限。",
  changed: "原程序已变更。请退出桌面版，重新打开后检查版本。",
  disk: "磁盘空间不足，请清理后重试。",
  restore: "无法恢复旧程序。请保留 .previous 备份，用安装包恢复。",
} as const;
type Update = { status: keyof typeof messages; latest?: string; step?: keyof typeof steps; percent?: number;
  reason?: keyof typeof reasons; code?: number };
type Download = { kind: "repair" | "zip"; state: "checking" | "ready" | "failed" };

export function DesktopUpdates() {
  const bridge = window.chrome?.webview;
  const [update, setUpdate] = useState<Update>({ status: "checking" });
  const [download, setDownload] = useState<Download>();

  useEffect(() => {
    if (!bridge) return;
    // An independent Hub can display the settings page, but the desktop
    // only answers update requests from its configured Hub and paired sites.
    const timeout = window.setTimeout(() => setUpdate({ status: "unavailable" }), 5000);
    const receive = (event: MessageEvent) => {
      const result = event.data;
      if (!result || result.kind !== "desktop-update" || !Object.hasOwn(messages, result.status)) return;
      window.clearTimeout(timeout);
      const step = Object.hasOwn(steps, result.step) ? result.step as keyof typeof steps : undefined;
      const percent = step === "download" && Number.isFinite(result.received) && Number.isFinite(result.total) && result.total > 0
        ? Math.max(0, Math.min(100, Math.round(result.received / result.total * 100))) : undefined;
      const reason = Object.hasOwn(reasons, result.reason) ? result.reason as keyof typeof reasons : undefined;
      const code = Number.isInteger(result.code) && result.code > 0 && result.code <= 0xffffffff ? result.code : undefined;
      setUpdate({ status: result.status, latest: typeof result.latest === "string" ? result.latest : undefined, step, percent, reason, code });
      setDownload(undefined);
    };
    bridge.addEventListener("message", receive);
    bridge.postMessage({ kind: "desktop-update-state" });
    return () => {
      window.clearTimeout(timeout);
      bridge.removeEventListener("message", receive);
    };
  }, [bridge]);

  const current = window.AgentTetherDesktopVersion;
  if (!bridge || !current) return <Notice message={label("旧版未编号，请先安装最新版桌面程序")} />;

  async function downloadPackage(kind: Download["kind"]) {
    setDownload({ kind, state: "checking" });
    const url = kind === "zip" ? "/desktop-releases/AgentTether-Windows.zip" : "/desktop-releases/AgentTether-Upgrade.exe";
    try {
      const response = await fetch(url, { method: "HEAD", cache: "no-store", redirect: "error" });
      if (!response.ok || response.headers.get("Content-Type")?.startsWith("text/html")) throw new Error("Download unavailable");
      const link = document.createElement("a");
      link.href = url;
      link.download = url.split("/").pop()!;
      document.body.appendChild(link);
      link.click();
      link.remove();
      setDownload({ kind, state: "ready" });
    } catch {
      setDownload({ kind, state: "failed" });
    }
  }

  const failed = update.status === "failed";
  const manual = update.status === "unconfigured" || (failed && update.reason === "restore");
  const offerUpdate = !!update.latest && (update.status === "available" || update.status === "failed");
  const legacy = offerUpdate && current === "0.1.1";
  const repair = !manual && (legacy || (failed && (update.step === "replace" || update.step === "restart")));
  const downloading = download?.state === "checking";
  const installing = update.status === "installing" || update.status === "restarting";
  const busy = installing || update.status === "checking";
  const progress = update.step ? label(steps[update.step]) : label(messages[update.status]);
  const failure = update.reason ? label(reasons[update.reason]) : update.step ?
    label("桌面版更新在「{step}」阶段失败", { step: progress }) : label(messages.failed);
  const hint = download?.state === "failed" ? (download.kind === "zip" ?
    "此 Hub 暂未提供桌面版安装包。" : "这个 Hub 暂未提供自动更新修复工具。") :
    download?.kind === "zip" || update.reason === "restore" ? "退出桌面版，解压后只替换原来的 .exe，保留 hub-url.txt 和证书。" :
    repair ? "下载修复工具后退出桌面版，运行 AgentTether-Upgrade.exe，选择原来的桌面程序。" :
    manual ? "首次更新请退出桌面版，解压后只替换原程序，保留 hub-url.txt 和证书。以后可在此直接升级。" : undefined;
  return <>
    <Text style={common.muted}>{label("当前版本 {version}", { version: `v${current}` })}</Text>
    {!!update.latest && <Text style={common.muted}>{label("最新版本 {version}", { version: `v${update.latest}` })}</Text>}
    {installing ? <View style={styles.progress}>
      <View style={styles.progressLine}>
        {update.percent === undefined && <ActivityIndicator color={colors.accent} />}
        <Text accessibilityLiveRegion="polite" style={common.label}>{progress}</Text>
        {update.percent !== undefined && <Text style={[common.muted, styles.percent]}>{update.percent}%</Text>}
      </View>
      {update.percent !== undefined && <View accessibilityRole="progressbar" accessibilityLabel={progress}
        accessibilityValue={{ min: 0, max: 100, now: update.percent }}
        aria-valuemin={0} aria-valuemax={100} aria-valuenow={update.percent} style={styles.track}>
        <View style={[styles.fill, { width: `${update.percent}%` }]} />
      </View>}
    </View> : <Notice message={failed ? failure + (update.code ? ` (Windows ${update.code})` : "") : label(messages[update.status])}
      danger={update.status === "unavailable" || failed} />}
    {!!hint && <Notice message={label(hint)} danger={download?.state === "failed"} />}
    {!busy && <View style={common.row}>
      {repair && <Action label={label(legacy ? "修复自动更新" : "下载修复工具")} kind="primary" disabled={downloading}
        onPress={() => void downloadPackage("repair")} />}
      {!manual && !legacy && (offerUpdate ? <Action label={label(failed ? "重试更新" : "安装并重启桌面版")}
        kind={repair ? "quiet" : "primary"} disabled={downloading} onPress={() => bridge.postMessage({ kind: "desktop-install-update" })} /> :
        <Action label={label("检查桌面版更新")} disabled={downloading} onPress={() => bridge.postMessage({ kind: "desktop-check-update" })} />)}
      {(manual || failed || update.status === "unavailable" || (legacy && download?.state === "failed")) &&
        <Action label={label("下载桌面版安装包")} kind={manual ? "primary" : "quiet"} disabled={downloading}
          onPress={() => void downloadPackage("zip")} />}
    </View>}
  </>;
}

const styles = StyleSheet.create({
  progress: { gap: 6, paddingVertical: 5 },
  progressLine: { flexDirection: "row", alignItems: "center", gap: 8 },
  percent: { marginLeft: "auto", fontVariant: ["tabular-nums"] },
  track: { height: 6, borderRadius: 3, backgroundColor: colors.raised, overflow: "hidden" },
  fill: { height: "100%", backgroundColor: colors.accent },
});
