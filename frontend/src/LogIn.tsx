import React, { useState } from "react";
import { Platform, ScrollView, StyleSheet, Text, View } from "react-native";
import { label } from "./i18n";

import type { PairLink } from "./links";
import { LanguageSelector } from "./LanguageSelector";
import { windowsDesktop } from "./platform";
import ScanPanel from "./ScanPanel";
import { Action, Chip, colors, common, Field, Notice } from "./ui";

export default function LogIn({ pending, pendingWeb, mobileWeb, onURL, onPair, onLogin, onCancel, busy, error }: {
  pending: PairLink | null;
  pendingWeb: boolean;
  mobileWeb: boolean;
  onURL: (url: string) => void;
  onPair: () => void;
  onLogin: (credential: string) => void;
  onCancel: () => void;
  busy: boolean;
  error: string;
}) {
  const [secret, setSecret] = useState("");
  const [pasted, setPasted] = useState("");
  const [scan, setScan] = useState(false);
  const [password, setPassword] = useState(false);
  const desktop = windowsDesktop && Platform.OS === "web";
  const receive = (url: string) => {
    setScan(false);
    onURL(url);
  };
  return (
    <ScrollView keyboardShouldPersistTaps="handled" contentContainerStyle={styles.outer}>
      <View style={styles.inner}>
        <View style={styles.brand}><Text style={styles.mark}>AT</Text></View>
        <View style={common.row}>
          <Text accessibilityRole="header" style={common.title}>AgentTether</Text>
          <Chip tone="good">{windowsDesktop ? label("Windows 桌面版") : Platform.OS === "web" && !mobileWeb ? label("Hub 管理端") : label("手机端")}</Chip>
        </View>
        <LanguageSelector />
        <Text style={common.muted}>{label("查看工作电脑上的 Agent 会话、派活和处理审批。")}</Text>
        <View style={common.card}>
          {pending || pendingWeb ? <>
            <Text accessibilityRole="header" style={common.section}>{label("确认连接 Hub")}</Text>
            <Text selectable style={common.code}>{pending?.origin ?? (Platform.OS === "web" ? window.location.origin : "")}</Text>
            <View style={common.row}>
              <Action label={label("确认登录")} kind="primary" onPress={onPair} disabled={busy} />
              <Action label={label("取消")} onPress={onCancel} disabled={busy} />
            </View>
          </> : desktop && (mobileWeb || !password) ? <>
            <Text accessibilityRole="header" style={common.section}>{label("配对桌面版")}</Text>
            <Text selectable style={common.code}>{label("连接地址 {origin}", { origin: window.location.origin })}</Text>
            <Text style={common.muted}>{mobileWeb
              ? label("在 Hub 管理端打开「设置 → 连接手机 → 外网手机浏览器」，生成二维码后复制下方的「二维码链接」，粘贴到这里。")
              : label("在已登录的 Hub 网页中打开「设置 → 配对桌面版」，生成并复制链接。")}</Text>
            <Field label={label("桌面配对链接")} testID="desktop-pair-link" value={pasted} onChangeText={setPasted}
              autoCapitalize="none" autoCorrect={false} onSubmitEditing={() => { if (!busy && pasted.trim()) receive(pasted); }} />
            <View style={common.row}>
              <Action label={label("使用链接")} kind="primary" disabled={busy || !pasted.trim()} onPress={() => receive(pasted)} />
              {!mobileWeb && <Action label={label("使用 Hub 密码")} kind="quiet" disabled={busy} onPress={() => setPassword(true)} />}
            </View>
          </> : mobileWeb ? <>
            <Text accessibilityRole="header" style={common.section}>{label("扫码登录")}</Text>
            <Text style={common.muted}>{label("在 Hub 管理端选择「设置 → 连接手机 → 外网手机浏览器」，生成二维码后用手机相机扫码。")}</Text>
          </> : Platform.OS === "web" ? <>
            <Text accessibilityRole="header" style={common.section}>{label("登录控制台")}</Text>
            <Field label={label("Hub 密码或管理员令牌")} value={secret} onChangeText={setSecret}
              autoCapitalize="none" autoCorrect={false} autoComplete="current-password" secureTextEntry
              onSubmitEditing={() => { if (!busy && secret.trim()) { onLogin(secret); setSecret(""); } }} />
            <View style={common.row}>
              <Action label={label("登录")} kind="primary" disabled={busy || !secret.trim()} onPress={() => { onLogin(secret); setSecret(""); }} />
              {desktop && <Action label={label("配对桌面版")} kind="quiet" disabled={busy} onPress={() => { setSecret(""); setPassword(false); }} />}
            </View>
          </> : <>
            <Text accessibilityRole="header" style={common.section}>{label("连接你的 Hub")}</Text>
            <Text style={common.muted}>{label("在已登录的网页控制台点「连接手机」，再用这个 App 扫描。")}</Text>
            {scan ? <ScanPanel receive={receive} /> : <Action label={label("扫码登录")} kind="primary" onPress={() => setScan(true)} disabled={busy} />}
            <Field label={label("二维码链接")} value={pasted} onChangeText={setPasted} autoCapitalize="none" autoCorrect={false}
              placeholder={label("也可粘贴 agenttether://… 链接")} />
            <View style={common.row}>
              <Action label={label("使用链接")} onPress={() => { receive(pasted); setPasted(""); }} disabled={busy || !pasted.trim()} />
              {scan && <Action label={label("关闭相机")} kind="quiet" onPress={() => setScan(false)} />}
            </View>
          </>}
          {busy && <Notice message={label("正在连接…")} />}
          {!!error && <Notice message={error} danger />}
        </View>
      </View>
    </ScrollView>
  );
}

const styles = StyleSheet.create({
  outer: { flexGrow: 1, alignItems: "center", justifyContent: "center", padding: 20 },
  inner: { width: "100%", maxWidth: 460, gap: 12 },
  brand: { height: 48, width: 48, borderRadius: 14, backgroundColor: colors.accent, justifyContent: "center", alignItems: "center" },
  mark: { color: colors.ink, fontSize: 17, fontWeight: "800" },
});
