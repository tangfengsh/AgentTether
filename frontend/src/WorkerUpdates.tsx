import React, { useCallback, useEffect, useRef, useState } from "react";
import { Text, View } from "react-native";
import { label, language } from "./i18n";

import { errorMessage, type API, type Device, type WorkerUpdateJob, type WorkerUpdates } from "./api";
import { Action, Chip, common, Dialog, Notice } from "./ui";

const modes = { auto: "自动更新", manual: "手动更新" };
const stages: Record<WorkerUpdateJob["state"], string> = {
  queued: "等待电脑接收", downloading: "正在下载", waiting: "等待空闲", installing: "正在安装",
  succeeded: "更新成功", failed: "更新失败", rolled_back: "已恢复上一版", canceled: "更新已取消",
};
const activeStates = new Set<WorkerUpdateJob["state"]>(["queued", "downloading", "waiting", "installing"]);

function useWorkerUpdates(api: API, enabled: boolean) {
  const [data, setData] = useState<WorkerUpdates>();
  const [error, setError] = useState("");
  const requests = useRef(0);
  const refresh = useCallback(async (signal?: AbortSignal) => {
    const request = ++requests.current;
    try {
      const next = await api.workerUpdates(signal);
      if (request === requests.current && !signal?.aborted) { setData(next); setError(""); }
    } catch (error) {
      if (request === requests.current && !signal?.aborted) setError(errorMessage(error));
    }
  }, [api]);
  useEffect(() => {
    if (!enabled) return;
    const request = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    const poll = async () => {
      await refresh(request.signal);
      if (!request.signal.aborted) timer = setTimeout(poll, 2000);
    };
    void poll();
    return () => { request.abort(); clearTimeout(timer); };
  }, [enabled, refresh]);
  return { data, error, refresh };
}

export function WorkerUpdateDialog({ api, devices, active, close }: {
  api: API; devices: Device[]; active: boolean; close: () => void;
}) {
  const monitor = useWorkerUpdates(api, active);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const data = monitor.data;
  const workers = devices.filter((device) => !device.revoked);
  async function change(run: () => Promise<unknown>) {
    setBusy(true);
    setError("");
    try { await run(); await monitor.refresh(); }
    catch (error) { setError(errorMessage(error)); }
    finally { setBusy(false); }
  }
  return <Dialog title={label("Worker 更新")} close={close}>
    {!!(error || monitor.error) && <Notice message={error || monitor.error} danger />}
    {!data && !monitor.error && <Notice message={label("正在加载 Worker 更新状态…")} />}
    {!!data && !data.configured && <Notice message={label("Hub 尚未配置 Worker 发布公钥和更新包。")} />}
    {!!data && <View style={common.block}>
      <Text style={common.label}>{label("所有电脑的更新策略")}</Text>
      <View accessibilityRole="radiogroup" accessibilityLabel={label("更新策略")} style={common.row}>
        {(["auto", "manual"] as const).map((mode) =>
          <Action key={mode} label={label(modes[mode])} role="radio" selected={mode === data.defaultMode} disabled={busy}
            onPress={() => void change(() => api.workerUpdatePolicy(mode))} />)}
      </View>
      <Text style={common.muted}>{data.defaultMode === "auto"
        ? label("Worker 默认自动更新，等正在执行的任务和回复结束后安装。你也可以为某台电脑点「立即更新」。")
        : label("有新版本时，点对应电脑的「立即更新」。Worker 会在空闲时安装。")}</Text>
    </View>}
    {!!data && !workers.length && <Notice message={label("还没有接入电脑。")} />}
    {!!data && workers.map((device) => {
      const status = data.devices[device.id];
      const available = status?.availableVersion;
      const job = status?.job;
      const updating = !!job && activeStates.has(job.state);
      const failed = job?.state === "failed" || job?.state === "rolled_back";
      return <View key={device.id} style={common.card}>
        <View style={[common.row, { justifyContent: "space-between" }]}>
          <Text style={common.label}>{device.name}</Text>
          <Chip tone={device.online ? "good" : "neutral"}>{device.online ? label("在线") : label("离线")}</Chip>
        </View>
        <View style={common.row}>
          <Text style={common.muted}>{device.workerVersion ? label("当前版本 v{p0}", { p0: device.workerVersion }) : label("当前版本未上报")}</Text>
          {!!available && <Chip tone="info">{label("可更新至 v{version}", { version: available })}</Chip>}
          {!!job && <Chip tone={failed ? "warn" : job.state === "succeeded" ? "good" : "neutral"}>{label(stages[job.state])}</Chip>}
        </View>
        {!!status?.checkedAt && <Text style={common.muted}>{label("上次检查 {time}", { time: new Date(status.checkedAt).toLocaleString(language()) })}</Text>}
        {!!job?.detail && <Notice message={job.detail} danger={failed} />}
        {status?.capable ? <>
          {!available && !updating && <Text style={common.muted}>{label("暂无可安装的更新。")}</Text>}
          <Action label={label("立即更新")} kind={available && !updating ? "primary" : "secondary"} disabled={!available || updating || busy}
            onPress={() => { if (available) void change(() => api.requestWorkerUpdate(device.id, available)); }} />
        </> : <Text style={common.muted}>{status?.checkedAt
          ? label("请先在这台电脑上安装支持自更新的 Worker。") : label("等待 Worker 上报更新状态。")}</Text>}
      </View>;
    })}
  </Dialog>;
}
