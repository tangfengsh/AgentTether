import React, { useEffect, useState } from "react";
import { Platform, Text, View } from "react-native";
import { errorMessage, type API, type Profile } from "./api";
import { desktopPairCode, hubOrigin, pairURL, parsePairURL, webPairURL } from "./links";
import { changeHubs, directoryEntries, forgetHub, hubs, type SavedHub } from "./hubDirectory";
import { peerOrigin, trustedHubPair } from "./hubPair";
import { harmonySettings, harmonyShell } from "./platform";
import { label } from "./i18n";
import { SettingsRow } from "./SettingsDialog";
import ScanPanel from "./ScanPanel";
import { Action, Chip, common, Dialog, Field, Notice } from "./ui";

export function HubMenu({
  api,
  profile,
  choose,
  receive,
}: {
  api: API | null;
  profile: Profile | null;
  choose: (h: SavedHub) => Promise<void>;
  receive: (url: string) => void;
}) {
  const [open, setOpen] = useState(false);
  const [list, items] = useState<SavedHub[]>([]);
  const [value, input] = useState("");
  const [error, fail] = useState("");
  const [scan, camera] = useState(false);
  const [editing, edit] = useState("");
  const [name, rename] = useState("");
  const web = Platform.OS === "web";
  const pair = trustedHubPair(profile?.hubPair);
  const peer = pair && api && peerOrigin(pair, api.origin);
  const entries = api && profile ? directoryEntries(api.origin, profile, list) : list;
  const current = profile && api ? entries[0] : undefined;
  const reload = () =>
    hubs()
      .then(items)
      .catch((e) => fail(errorMessage(e)));
  useEffect(() => {
    void reload();
  }, [open, profile]);
  function add(raw: string) {
    camera(false);
    try {
      if (!web) {
        const { origin } = new URL(raw.trim());
        const code = desktopPairCode(raw, origin);
        receive(pairURL(code ? { origin, code } : parsePairURL(raw)));
        setOpen(false);
        return;
      }
      const url = new URL(raw.trim());
      const target = url.protocol === "agenttether:" ? webPairURL(parsePairURL(raw)) : url.href;
      const u = new URL(target);
      const origin = hubOrigin(u.origin);
      const sameHub = !!profile && (origin === api?.origin || origin === peer);
      if (u.username || u.password || u.search || u.pathname !== "/" || (u.hash && !/^#pair=[\w-]{43}$/.test(u.hash)))
        throw Error("请使用 Hub 地址或邀请链接");
      if (sameHub) {
        // A visible peer entry belongs to a separate saved login. Opening
        // it must not trigger a route handoff for the current account.
        if (u.hash || (origin === peer && entries.some(h => h.origin === origin))) return window.location.assign(target);
        return fail(label(origin === peer ? "这是当前 Hub 的另一条线路，请在设置中切换线路。" : "已连接这个 Hub。"));
      }
      if (u.hostname === window.location.hostname && origin !== window.location.origin) {
        throw Error("浏览器会在同一主机的不同端口共享登录，请为独立 Hub 使用不同主机名");
      }
      void changeHubs(async (all) => (all.some((h) => h.origin === origin) ? all : [...all, { origin }]))
        .then(() => {
          input("");
          window.location.assign(target);
        })
        .catch((e) => fail(errorMessage(e)));
    } catch (e) {
      fail(errorMessage(e));
    }
  }
  const manageHubs = () => {
    fail("");
    setOpen(true);
  };
  // The desktop directory spans origins. Older clients only have the web list.
  const [major = 0, minor = 0, patch = 0] = web ? (window.AgentTetherDesktopVersion ?? "").split(".").map(Number) : [];
  const bridge = web && (major > 0 || minor > 1 || (minor === 1 && patch >= 142)) ? window.chrome?.webview : undefined;
  return (
    <>
      <SettingsRow title={label("切换到其他 Hub")} value={profile ? label("独立的电脑和会话") : undefined} onPress={() => {
        if (web && harmonyShell()) {
          const shell = window.AgentTetherHarmony;
          if (shell?.openHubDirectory) return shell.openHubDirectory();
          const settings = harmonySettings();
          if (settings) return settings();
          setOpen(true);
          return fail("请升级鸿蒙客户端后切换 Hub");
        }
        if (!bridge) return manageHubs();
        try {
          const bookmarks = entries.map(({ origin, name, role }) => ({ origin, name, role }));
          bridge.postMessage({ kind: "desktop-hub-open", hubs: bookmarks });
        } catch {
          manageHubs();
        }
      }} />
      {!!bridge && <SettingsRow title={label("管理 Hub 列表")} value={label("添加、重命名或移除")} onPress={manageHubs} />}
      {open && (
        <Dialog
          title={label(bridge ? "管理 Hub 列表" : "切换到其他 Hub")}
          close={() => {
            setOpen(false);
            camera(false);
            input("");
            edit("");
          }}
        >
          <Text style={common.muted}>{label(peer ? "每个 Hub 有各自的电脑和会话。要切换主备线路，请返回设置。" : "每个 Hub 有各自的电脑和会话。")}</Text>
          {entries.map((h) => {
            const same = !!current && (h.origin === current.origin || h.origin === peer);
            const status = current === h ? label("当前 Hub") + (peer ? " · " + label(h.origin === pair?.home ? "主线路" : "备用线路") : "") :
              label(same ? "同一 Hub 的其他账号" : "其他 Hub");
            const key = h.scope ?? h.origin;
            return (
              <View key={key} style={common.card}>
                <View style={[common.row, { justifyContent: "space-between" }]}>
                  <View style={{ gap: 4, flex: 1, minWidth: 0 }}>
                    <Chip tone={current === h ? "good" : "neutral"}>{status}</Chip>
                    {!!h.role && <Text style={common.muted}>{h.role === "所有者" ? label("所有者") : h.role}</Text>}
                  </View>
                  {current !== h && (
                    <Action kind="primary" label={label(same ? "切换账号" : "进入此 Hub")}
                      onPress={() => void choose(h).then(() => setOpen(false)).catch(e => fail(errorMessage(e)))} />
                  )}
                </View>
                <Text style={common.label}>{h.name || h.origin}</Text>
                {!!h.name && <Text style={common.muted}>{h.origin}</Text>}
                {editing === key ? (
                  <>
                    <Field label={label("显示名称")} value={name} maxLength={64} onChangeText={rename} />
                    <View style={common.row}>
                      <Action label={label("保存")} kind="primary" onPress={() =>
                        void changeHubs(async all => all.map(x => (x.scope ?? x.origin) === key ? { ...x, name: name.trim() } : x))
                          .then(() => { edit(""); void reload(); })
                          .catch(e => fail(errorMessage(e)))
                      } />
                      <Action label={label("取消")} kind="quiet" onPress={() => edit("")} />
                    </View>
                  </>
                ) : (
                  <View style={common.row}>
                    {web && !harmonyShell() && (
                      <Action dense label={label("新窗口")} onPress={() => window.open(h.origin, "_blank", "noopener,noreferrer")} />
                    )}
                    <Action dense label={label("重命名")} onPress={() => { edit(key); rename(h.name ?? ""); }} />
                    {current !== h && (
                      <Action dense kind="quiet" label={label("移除")} onPress={() =>
                        void forgetHub(h.origin, h.scope).then(reload).catch(e => fail(errorMessage(e)))
                      } />
                    )}
                  </View>
                )}
              </View>
            );
          })}
          <Field
            label={label(web ? "HTTPS 地址或邀请链接" : "App 配对链接")}
            value={value}
            autoCapitalize="none"
            autoCorrect={false}
            onChangeText={text => { input(text); fail(""); }}
          />
          <View style={common.row}>
            <Action kind="primary" label={label("添加 Hub")} disabled={!value.trim()} onPress={() => add(value)} />
            {!web && <Action label={label("扫描二维码")} onPress={() => camera(!scan)} />}
          </View>
          {scan && <ScanPanel receive={add} />}
          {!!error && <Notice danger message={error} />}
        </Dialog>
      )}
    </>
  );
}
