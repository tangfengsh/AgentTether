import React, { useEffect, useState } from "react";
import { Text, View } from "react-native";

import { errorMessage, type API, type PrimaryUpdateStatus } from "./api";
import { label } from "./i18n";
import { Action, colors, common, Notice } from "./ui";

const jobLabels = {
  queued: "已安排升级，等待主 Hub 领取",
  installing: "主 Hub 正在安装并检查启动",
  succeeded: "主 Hub 升级完成",
  failed: "升级包下载或校验失败",
  rolled_back: "升级未完成，原版本仍可用",
  unavailable: "升级后暂时无法确认主 Hub 恢复",
  expired: "主 Hub 未及时领取升级，可重新发起",
} as const;

const stepLabels: Record<string, string> = {
  queued: "等待主 Hub 领取任务",
  downloading: "下载签名升级包",
  verifying: "校验并解压升级包",
  preparing: "准备 Windows 安装",
  check_location: "检查安装目录和权限",
  check_task: "核对 Windows 服务任务",
  check_storage: "检查安装位置",
  rebuild_hub: "重建并校验主 Hub 程序",
  rebuild_web: "重建并校验管理网页",
  rebuild_windows: "校验 Windows Worker 安装包",
  rebuild_mac: "校验 macOS Worker 安装包",
  check_volume: "核对安装卷",
  pin_directory: "锁定目录并检查文件权限",
  check_identity: "核对目录标识",
  prepare_boot: "准备启动程序",
  check_tree: "核对原目录权限",
  check_binary: "验证新版本和现有配置",
  stage_assets: "准备程序和网页文件",
  check_downloads: "检查已有安装包",
  preflight_failed: "安装前检查未通过",
  check_running: "核实运行中的主 Hub",
  stop_service: "停止原 Hub 服务",
  backup_database: "备份数据库和证书",
  replace_files: "替换程序文件",
  start_service: "启动主 Hub 服务",
  check_startup: "检查新版本是否正常启动",
  finalizing: "保存安装状态",
  cleanup: "清理临时文件并确认版本",
  rollback: "恢复原版本",
};

export function PrimaryHubUpdate({ api }: { api: API }) {
  const [status, setStatus] = useState<PrimaryUpdateStatus>();
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [confirmation, setConfirmation] = useState<PrimaryUpdateStatus["release"]>();
  useEffect(() => {
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    async function refresh() {
      try {
        const value = await api.primaryUpdateStatus(controller.signal);
        if (controller.signal.aborted) return;
        setStatus(value);
        setError("");
      } catch (failure) {
        if (controller.signal.aborted) return;
        setError(errorMessage(failure));
      }
      timer = setTimeout(() => void refresh(), 3500);
    }
    void refresh();
    return () => { controller.abort(); clearTimeout(timer); };
  }, [api]);

  async function upgrade() {
    if (!confirmation || busy) return;
    setBusy(true);
    setError("");
    try {
      setStatus(await api.requestPrimaryUpdate(confirmation.sha256));
      setConfirmation(undefined);
    } catch (failure) {
      setError(errorMessage(failure));
      setConfirmation(undefined);
    } finally {
      setBusy(false);
    }
  }

  const release = status?.release;
  const job = status?.job;
  const pending = job?.state === "queued" || job?.state === "installing";
  const progress = job?.progress;
  const step = progress && stepLabels[progress.step];
  const failedStep = progress?.failedStep && stepLabels[progress.failedStep];
  const reasons: Record<string, string> = { timeout: "超时", access: "权限不足", missing: "缺少文件", io: "文件读写失败",
    integrity: "文件校验不一致", configuration: "配置检查未通过", system: "系统错误" };
  const age = progress ? Math.max(0, Date.now() - progress.startedAt) : 0;
  const overdue = pending && age >= (progress?.step === "downloading" ? 180_000 : 90_000);
  return <View style={{ gap: 8 }}>
    {!status && !error && <Text style={common.muted}>{label("正在读取主 Hub 更新状态…")}</Text>}
    {!!status?.version && <Text style={common.text}>{label("主 Hub {version}", { version: "v" + status.version })}</Text>}
    {!!release && <Text style={common.muted}>{label("已发布 {version}", { version: "v" + release.version })}</Text>}
    {job && <View style={common.card}>
      <Notice danger={job.state === "failed" || job.state === "unavailable"}
        message={label(pending && step && progress?.step !== "queued" ? "主 Hub 正在升级" : jobLabels[job.state]) + " · v" + job.release.version} />
      {pending && step && <View style={{ gap: 5 }}>
        <Text style={common.label}>{label(step)}</Text>
        <Text style={common.muted}>
          {label("此步骤已耗时 {seconds} 秒", { seconds: String(Math.floor(age / 1000)) })}
        </Text>
      </View>}
      {!!failedStep && <Text style={common.text}>{label("出错步骤 · {step}", { step: label(failedStep) })}</Text>}
      {!!failedStep && !!progress?.failure && <Text style={common.muted}>
        {label(reasons[progress.failure] ?? "系统错误")}{progress.scriptLine ? " · install-primary-hub.ps1 L" + progress.scriptLine : ""}
      </Text>}
      {overdue && <Text style={[common.muted, { color: colors.amber }]}>
        {label("长时间没有收到下一步进度，正在继续等待 Windows 升级组件回报。")}
      </Text>}
      {pending && !step && status?.checkedAt && Date.now() - status.checkedAt >= 90_000
        ? <Text style={[common.muted, { color: colors.amber }]}>{label("等待主 Hub 的升级组件重新连接。")}</Text>
        : null}
    </View>}
    {!pending && status && !status.ready && <Text style={common.muted}>
      {label(status.checkedAt ? "等待主 Hub 的升级组件重新连接。" : "请先在 Windows 主 Hub 安装带升级组件的安装包。")}
    </Text>}
    {!pending && status?.ready && !release && <Text style={common.muted}>{label("暂无签名升级包。")}</Text>}
    {!pending && status?.ready && release && !status.canUpgrade && <Text style={common.muted}>{label("已是最新版本")}</Text>}
    {!confirmation && !pending && status?.canUpgrade && release && <View style={common.row}>
      <Action label={label("升级到 {version}", { version: "v" + release.version })} kind="primary"
        disabled={busy} onPress={() => setConfirmation(release)} />
    </View>}
    {!!error && <Notice message={label(error)} danger />}
    {!!confirmation && <View style={{ gap: 8 }}>
      <Text style={common.text}>{label("升级到 {version} 时主 Hub 会短暂重启，期间可继续使用备用 Hub。",
        { version: "v" + confirmation.version })}</Text>
      <View style={common.row}>
        <Action label={label("取消")} kind="quiet" disabled={busy} onPress={() => setConfirmation(undefined)} />
        <Action label={label("开始升级")} kind="primary" disabled={busy} onPress={() => void upgrade()} />
      </View>
    </View>}
  </View>;
}
