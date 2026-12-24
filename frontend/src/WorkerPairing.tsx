import React, { useEffect, useState } from "react";
import { Linking, Platform, Text, View } from "react-native";
import { label, language } from "./i18n";

import { errorMessage, type API, type Profile, type WorkerCode } from "./api";
import { copyText } from "./platform";
import { Action, common, Dialog, Field, Notice } from "./ui";

const platforms = [
  { id: "windows", title: "Windows x64", file: "agenttether-worker-windows-amd64.exe", path: "windows-x64.zip" },
  { id: "arm64", title: "Mac Apple 芯片", file: "agenttether-worker-darwin-arm64", path: "macos/arm64" },
  { id: "amd64", title: "Mac Intel", file: "agenttether-worker-darwin-amd64", path: "macos/amd64" },
] as const;

export function WorkerPairing({ api, profile, close }: { api: API; profile: Profile; close: () => void }) {
  const [platform, setPlatform] = useState<(typeof platforms)[number]>(platforms[0]);
  const [pairing, setPairing] = useState<WorkerCode>();
  const [now, setNow] = useState(() => Date.now());
  const [busy, setBusy] = useState(false);
  const [copied, setCopied] = useState(false);
  const [share, setShare] = useState(true);
  const [error, setError] = useState("");
  useEffect(() => {
    if (!pairing) return;
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, [pairing]);

  const valid = !!pairing && now < pairing.expiresAt * 1000;
  const invite = pairing?.invite ?? "";
  const windows = platform.id === "windows";
  const available = windows ? profile.windowsWorkerPackage : profile.macWorkerVersions?.some((entry) => entry.arch === platform.id);
  const options = share ? " -observe-agents" : " -observe-agents=false";
  const command = valid && /^at-worker-v[12]\.[A-Za-z0-9_-]+$/.test(invite)
    ? windows ? `.\\${platform.file} install -invite '${invite}'${options}`
      : `chmod +x ./${platform.file} && ./${platform.file} install -invite '${invite}'${options}`
    : "";

  async function generate() {
    setBusy(true);
    setCopied(false);
    setError("");
    try {
      setPairing(await api.workerCode());
      setNow(Date.now());
    } catch (problem) {
      setError(errorMessage(problem));
    } finally {
      setBusy(false);
    }
  }

  return <Dialog title={label("添加电脑")} close={close}>
    <View style={common.row}>{platforms.map((item) => <Action key={item.id} label={label(item.title)} selected={item.id === platform.id}
      onPress={() => { setPlatform(item); setCopied(false); }} />)}</View>
    <Text style={common.muted}>{windows
      ? label("在目标电脑解压接入包，从解压目录用 PowerShell 执行安装命令。")
      : label("在目标 Mac 下载 Worker，在终端进入下载文件所在目录后执行安装命令。")}</Text>
    {Platform.OS === "web" && available && <Action label={windows ? label("下载 Windows x64 接入包") : label("下载 Mac Worker")}
      onPress={() => void Linking.openURL(`${api.origin}/v1/app/installers/${platform.path}`).catch((problem) => setError(errorMessage(problem)))} />}
    <Action label={label("同步这台电脑当前用户的 Agent 会话")} selected={share}
      onPress={() => { setShare(!share); setCopied(false); }} />
    {share && <Text style={common.muted}>{label("Hub 所有者可查看本机历史和新增会话。共享成员默认不可见，需单独授权。")}</Text>}
    {valid && !!command && <>
      <Field label={label("安装命令")} value={command} editable={false} selectTextOnFocus />
      <Action label={copied ? label("已复制") : label("复制安装命令")} onPress={() => void copyText(command)
        .then(() => setCopied(true)).catch(() => setError(label("请选中安装命令并手动复制。")))} />
      {!!pairing.endpoints?.tunnel && <Text style={common.muted}>{label("已配置备用隧道。局域网不可达时，Worker 会尝试备用入口。")}</Text>}
    </>}
    {valid && !command && <Field label={label("一次性配对码")} value={pairing.code} editable={false} selectTextOnFocus />}
    {valid && <Text style={common.muted}>{label("配对信息仅能使用一次，有效至 {time}。", {
      time: new Date(pairing.expiresAt * 1000).toLocaleTimeString(language()),
    })}</Text>}
    {!!pairing && !valid && <Notice message={label("接入命令已过期，请重新生成。")} />}
    {!!error && <Notice danger message={error} />}
    <Action label={label("生成安装命令")} kind="primary" onPress={() => void generate()} disabled={busy} />
  </Dialog>;
}
