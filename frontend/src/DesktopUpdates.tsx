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

type Update = { status: keyof typeof messages; latest?: string; step?: keyof typeof steps; percent?: number };

export function DesktopUpdates() {
  const bridge = window.chrome?.webview;
  const [update, setUpdate] = useState<Update>({ status: "checking" });
  const [repair, setRepair] = useState<"checking" | "ready" | "failed">();

  useEffect(() => {
    if (!bridge) return;
    const receive = (event: MessageEvent) => {
      const result = event.data;
      if (!result || result.kind !== "desktop-update" || !Object.hasOwn(messages, result.status)) return;
      const step = Object.hasOwn(steps, result.step) ? result.step as keyof typeof steps : undefined;
      const percent = step === "download" && Number.isFinite(result.received) && Number.isFinite(result.total) && result.total > 0
        ? Math.max(0, Math.min(100, Math.round(result.received / result.total * 100))) : undefined;
      setUpdate({ status: result.status, latest: typeof result.latest === "string" ? result.latest : undefined, step, percent });
    };
    bridge.addEventListener("message", receive);
    bridge.postMessage({ kind: "desktop-update-state" });
    return () => bridge.removeEventListener("message", receive);
  }, [bridge]);

  const current = window.AgentTetherDesktopVersion;
  if (!bridge || !current) return <Notice message={label("旧版未编号，请先安装最新版桌面程序")} />;

  const manual = update.status === "unconfigured";
  async function downloadPackage() {
    setRepair("checking");
    const url = manual ? "/desktop-releases/AgentTether-Windows.zip" : "/desktop-releases/AgentTether-Upgrade.exe";
    try {
      const response = await fetch(url, { method: "HEAD", cache: "no-store" });
      if (!response.ok) throw new Error("Desktop repair tool is unavailable");
      const link = document.createElement("a");
      link.href = url;
      link.download = url.split("/").pop()!;
      document.body.appendChild(link);
      link.click();
      link.remove();
      setRepair("ready");
    } catch {
      setRepair("failed");
    }
  }

  const needsRepair = current === "0.1.1";
  const offerUpdate = !!update.latest && (update.status === "available" || update.status === "failed");
  const installing = update.status === "installing" || update.status === "restarting";
  const busy = installing || update.status === "checking";
  const progress = update.step ? label(steps[update.step]) : label(messages[update.status]);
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
    </View> : <Notice message={update.status === "failed" && update.step ?
      label("桌面版更新在「{step}」阶段失败", { step: progress }) : label(messages[update.status])}
      danger={update.status === "unavailable" || update.status === "failed"} />}
    {!busy && <View style={common.row}>
      {manual || (offerUpdate && needsRepair) ? <Action label={label(manual ? "下载桌面版安装包" : "修复自动更新")} kind="primary" disabled={repair === "checking"}
        onPress={() => void downloadPackage()} /> : offerUpdate ? <Action label={label("安装并重启桌面版")} kind="primary"
        onPress={() => bridge.postMessage({ kind: "desktop-install-update" })} /> :
        <Action label={label("检查桌面版更新")} onPress={() => bridge.postMessage({ kind: "desktop-check-update" })} />}
    </View>}
    {manual && <Notice message={label(repair === "failed" ? "此 Hub 暂未提供桌面版安装包。" :
      "首次更新请退出桌面版，解压后只替换原程序，保留 hub-url.txt 和证书。以后可在此直接升级。")} danger={repair === "failed"} />}
    {offerUpdate && needsRepair && <Notice message={label(repair === "ready" ?
      "请打开下载的修复工具，并按提示选择旧版程序。" : repair === "failed" ?
      "这个 Hub 暂未提供自动更新修复工具。" : "此版本需修复一次，之后可在应用内自动安装更新。")} danger={repair === "failed"} />}
  </>;
}

const styles = StyleSheet.create({
  progress: { gap: 6, paddingVertical: 5 },
  progressLine: { flexDirection: "row", alignItems: "center", gap: 8 },
  percent: { marginLeft: "auto", fontVariant: ["tabular-nums"] },
  track: { height: 6, borderRadius: 3, backgroundColor: colors.raised, overflow: "hidden" },
  fill: { height: "100%", backgroundColor: colors.accent },
});
