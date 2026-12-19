import React, { useState } from "react";
import { Text, View } from "react-native";

import { errorMessage } from "./api";
import { label, t } from "./i18n";
import { copyText, harmonySettings, harmonyShell, navigateHubPair } from "./platform";
import type { SessionRoute } from "./links";
import { Action, common, Dialog, Notice } from "./ui";

export function HubSwitchAction({ title, onSwitch }: { title: string; onSwitch: () => Promise<void> }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  async function switchHub() {
    setBusy(true);
    setError("");
    try { await onSwitch(); }
    catch (failure) { setError(label(errorMessage(failure))); }
    finally { setBusy(false); }
  }
  return <>
    <Action label={busy ? label("正在切换…") : title} disabled={busy} onPress={() => void switchHub()} />
    {!!error && <Notice message={error} danger />}
  </>;
}

export type ManualHubTarget = { origin: string; route: SessionRoute | null; title: string };

// ArkWeb only permits navigation to the origin selected in the native shell.
// If the current Hub can't issue a handoff, expose only the verified HTTPS origin.
export function ManualHubSwitch({ target, close }: { target: ManualHubTarget; close: () => void }) {
  const [copied, setCopied] = useState(false);
  const [copyFailed, setCopyFailed] = useState(false);
  const settings = harmonySettings();
  async function copy() {
    try { await copyText(target.origin); setCopied(true); setCopyFailed(false); }
    catch { setCopyFailed(true); }
  }
  return <Dialog title={target.title} close={close}>
    <Text selectable style={common.text}>{target.origin}</Text>
    <Notice message={label("当前 Hub 无法转交登录，打开后可能需要重新扫码。")} />
    {harmonyShell() ? <>
      <Notice message={label("复制地址，点「切换 Hub」，粘贴后点「打开 Hub」。")} />
      <View style={common.row}>
        <Action label={label(copied ? "已复制" : "复制地址")} kind="primary" onPress={() => void copy()} />
        {settings && <Action label={t("appSettings")} onPress={settings} />}
      </View>
      {copyFailed && <Notice message={label("长按选择并复制原文。")} />}
    </> : <Action label={target.title} kind="primary" onPress={() => navigateHubPair(target.origin, target.route, undefined, true)} />}
  </Dialog>;
}
