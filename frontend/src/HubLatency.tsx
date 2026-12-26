import React, { useEffect, useMemo, useState } from "react";
import { Text, View } from "react-native";

import type { HubPair } from "./api";
import { trustedHubPair } from "./hubPair";
import { label } from "./i18n";
import { timedRequest } from "./requestTimeout";
import { requestHTTPS } from "./transport";
import { Action, common } from "./ui";

const latencyPath = "/v1/app/latency";

async function sampleLatency(origin: string, signal: AbortSignal): Promise<number | null> {
  try {
    return await timedRequest(signal, 6000, async (probeSignal) => {
      const start = performance.now();
      const response = await requestHTTPS(origin + latencyPath, {
        signal: probeSignal, credentials: "omit", cache: "no-store", redirect: "error",
      });
      return response.status === 204 ? performance.now() - start : null;
    });
  } catch { return null; }
}

export function HubLatency({ origin, hubPair }: { origin: string; hubPair?: HubPair }) {
  const [runs, setRuns] = useState(0);
  const [results, setResults] = useState<Record<string, number | null>>({});
  const pair = trustedHubPair(hubPair);
  const home = pair?.home;
  const office = pair?.office;
  const peers = useMemo(() => home && office && (origin === home || origin === office) ? [home, office] : [origin], [origin, home, office]);
  const measuring = peers.some((target) => results[target] === undefined);
  const testing = label("正在测试延迟…");

  useEffect(() => {
    const request = new AbortController();
    setResults({});
    async function measure(target: string) {
      const warmup = await sampleLatency(target, request.signal);
      const samples: number[] = [];
      for (let attempt = 0; warmup !== null && attempt < 3 && !request.signal.aborted; attempt++) {
        const sample = await sampleLatency(target, request.signal);
        if (sample !== null) samples.push(sample);
      }
      const [lowest, middle, highest] = samples.sort((left, right) => left - right);
      const median = lowest === undefined || middle === undefined ? null : highest === undefined ? (lowest + middle) / 2 : middle;
      if (!request.signal.aborted) setResults((current) => ({ ...current, [target]: median === null ? null : Math.round(median) }));
    }
    for (const target of peers) void measure(target);
    return () => request.abort();
  }, [peers, runs]);

  return <View style={common.block}>
    <View style={common.row}>
      <Action label={measuring ? testing : label("重新测试延迟")} disabled={measuring} onPress={() => {
        setResults({});
        setRuns((previous) => previous + 1);
      }} />
    </View>
    {peers.map((target) => {
      const name = label(target === home ? "主线路" : target === office ? "备用线路" : "当前 Hub");
      const result = results[target];
      return <View key={target} style={{ gap: 2 }}>
        <Text accessibilityLiveRegion="polite" style={common.label}>{name} · {result === undefined ? testing
          : result === null ? label("超时或无法连接") : `${result} ms`}</Text>
        <Text selectable style={common.muted}>{target}{peers.length > 1 && target === origin ? " · " + label("当前使用") : ""}</Text>
      </View>;
    })}
    <Text style={common.muted}>{label("预热后测量 HTTPS 响应时间，取有效样本的中位数")}</Text>
  </View>;
}
