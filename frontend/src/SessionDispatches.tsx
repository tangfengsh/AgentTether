import React, { useEffect, useState } from "react";
import { Text, View } from "react-native";

import { APIError, type API, type SessionDispatch } from "./api";
import { label } from "./i18n";
import { timedRequest } from "./requestTimeout";
import { Action, Chip, common, Empty, Notice } from "./ui";

export function SessionDispatches({ api, id, open, statusLabel, agentName, onExpired }: {
  api: API; id: string; open: (task: string) => void;
  statusLabel: (status: string) => string; agentName: (agent: string) => string; onExpired: () => void;
}) {
  const [items, setItems] = useState<SessionDispatch[]>();
  const [expanded, setExpanded] = useState<string>();
  const [error, setError] = useState(false);

  useEffect(() => {
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    async function read() {
      try {
        const next = await timedRequest(controller.signal, 8_000, (signal) => api.sessionDispatches(id, signal));
        if (controller.signal.aborted) return;
        setItems(next);
        setError(false);
      } catch (failure) {
        if (controller.signal.aborted) return;
        if (failure instanceof APIError && failure.status === 401) {
          onExpired();
          return;
        }
        setError(true);
      }
      timer = setTimeout(() => void read(), 5000);
    }
    void read();
    return () => { controller.abort(); clearTimeout(timer); };
  }, [api, id, onExpired]);

  return <View style={common.block} testID="conversation-dispatches">
    {error && <Notice message={label("暂时无法刷新派活记录")} />}
    {!error && !items?.length && <Empty text={label(items ? "本会话暂无派活。" : "正在读取派活记录…")} />}
    {items?.map((item) => {
      const initiator = item.initiator === "agent" ? agentName(item.initiatorAgent) : label("Hub 操作员");
      const showResult = expanded === item.id;
      return <View key={item.id} style={common.card}>
        <View style={[common.row, { justifyContent: "space-between" }]}>
          <Text numberOfLines={2} style={[common.label, { flex: 1 }]}>{item.title || label("派给 {device}", { device: item.device })}</Text>
          <Chip tone={item.pendingApproval ? "warn" : item.status === "failed" ? "error" : item.status === "completed" ? "good" : "neutral"}>
            {item.pendingApproval ? label("待审批") : statusLabel(item.status)}
          </Chip>
        </View>
        <Text style={common.muted}>{item.title ? `${label("派给 {device}", { device: item.device })} · ` : ""}{agentName(item.agent)} · {label("{initiator} 发起", { initiator })}</Text>
        {showResult && <Text selectable style={common.text}>{item.result}</Text>}
        <View style={common.row}>
          {!!item.result && <Action label={label(showResult ? "收起结果" : "查看结果")} compact onPress={() => setExpanded(showResult ? undefined : item.id)} />}
          <Action label={label(item.pendingApproval ? "查看审批" : "任务详情")} compact kind="quiet" onPress={() => open(item.id)} />
        </View>
      </View>;
    })}
  </View>;
}
