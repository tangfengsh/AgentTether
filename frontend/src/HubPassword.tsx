import React, { useState } from "react";
import { Text } from "react-native";
import { label } from "./i18n";

import { errorMessage, type API } from "./api";
import { Action, common, Dialog, Field, Notice } from "./ui";

export function HubPasswordDialog({ api, close, onChanged }: { api: API; close: () => void; onChanged: () => void }) {
  const [current, setCurrent] = useState("");
  const [password, setPassword] = useState("");
  const [confirmation, setConfirmation] = useState("");
  const [busy, setBusy] = useState(false);
  const [saved, setSaved] = useState(false);
  const [error, setError] = useState("");
  const length = Array.from(password).length;
  const mismatch = !!confirmation && confirmation !== password;
  const secure = { secureTextEntry: true, autoCapitalize: "none" as const, autoCorrect: false, editable: !busy };

  async function save() {
    setBusy(true);
    setError("");
    try {
      await api.changeAdminPassword(current, password);
      setSaved(true);
      onChanged();
      setPassword("");
      setConfirmation("");
    } catch (error) {
      setError(errorMessage(error));
    } finally {
      setCurrent("");
      setBusy(false);
    }
  }

  return <Dialog title={label("Hub 密码")} close={close}>
    {saved ? <>
      <Notice message={label("Hub 密码已保存。")} />
      <Action label={label("完成")} kind="primary" onPress={close} />
    </> : <>
      <Text style={common.muted}>{label("首次设置时填部署时的管理员令牌。修改时填当前密码。")}</Text>
      <Field label={label("当前凭据")} value={current} onChangeText={setCurrent} {...secure} autoComplete="current-password" />
      <Field label={label("新密码")} value={password} onChangeText={setPassword} {...secure} autoComplete="new-password" />
      <Text style={common.muted}>{label("新密码须包含 15 到 128 个字符。")}</Text>
      <Field label={label("确认新密码")} value={confirmation} onChangeText={setConfirmation} {...secure} autoComplete="new-password" />
      {mismatch && <Notice message={label("两次输入的新密码不一致。")} danger />}
      {!!error && <Notice message={label(error)} danger />}
      <Action label={label("保存密码")} kind="primary" onPress={() => void save()} disabled={busy || !current.trim() ||
        !password.trim() || length < 15 || length > 128 || confirmation !== password} />
    </>}
  </Dialog>;
}
