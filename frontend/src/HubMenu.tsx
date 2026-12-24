import React, { useEffect, useState } from "react";
import { Platform, Text, View } from "react-native";
import { errorMessage, type API, type Profile } from "./api";
import { desktopPairCode, hubOrigin, pairURL, parsePairURL, webPairURL } from "./links";
import { changeHubs, forgetHub, hubs, type SavedHub } from "./hubDirectory";
import { harmonySettings, harmonyShell } from "./platform";
import { label } from "./i18n";
import { SettingsRow } from "./SettingsDialog";
import { Sharing } from "./Sharing";
import ScanPanel from "./ScanPanel";
import { Action, common, Dialog, Field, Notice } from "./ui";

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
  const [sharing, manage] = useState(false);
  const [editing, edit] = useState("");
  const [name, rename] = useState("");
  const web = Platform.OS === "web";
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
      if (u.hostname === window.location.hostname && origin !== window.location.origin) {
        throw Error("浏览器会在同一主机的不同端口共享登录，请为独立 Hub 使用不同主机名");
      }
      if (u.username || u.password || u.search || u.pathname !== "/" || (u.hash && !/^#pair=[\w-]{43}$/.test(u.hash)))
        throw Error("请使用 Hub 地址或邀请链接");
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
  if (sharing && api) return <Sharing api={api} close={() => manage(false)} />;
  const current = list.find((h) => (profile?.replyScope ? h.scope === profile.replyScope : h.origin === api?.origin));
  const manageHubs = () => {
    fail("");
    setOpen(true);
  };
  // The desktop directory spans origins. Older clients only have the web list.
  const [major = 0, minor = 0, patch = 0] = web ? (window.AgentTetherDesktopVersion ?? "").split(".").map(Number) : [];
  const bridge = web && (major > 0 || minor > 1 || (minor === 1 && patch >= 142)) ? window.chrome?.webview : undefined;
  return (
    <>
      <SettingsRow title={label("切换 Hub")} value={current?.name || api?.origin} onPress={() => {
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
          const bookmarks = list.map(({ origin, name, role }) => ({ origin, name, role }));
          bridge.postMessage({ kind: "desktop-hub-open", hubs: bookmarks });
        } catch {
          manageHubs();
        }
      }} />
      {!!bridge && <SettingsRow title={label("我的 Hub")} value={label("添加、重命名或移除")} onPress={manageHubs} />}
      {!!profile?.sharing && !profile.member && <SettingsRow title="共享与用户" onPress={() => manage(true)} />}
      {open && (
        <Dialog
          title={label("我的 Hub")}
          close={() => {
            setOpen(false);
            camera(false);
          }}
        >
          {list.map((h) => (
            <View key={h.scope ?? h.origin} style={common.card}>
              <Text style={common.label}>
                {h.name || h.origin} · {h.role ?? "已保存"}
              </Text>
              {h.name && <Text style={common.muted}>{h.origin}</Text>}
              <View style={common.row}>
                <Action
                  compact
                  disabled={current === h && !!profile}
                  selected={current === h && !!profile}
                  label={current === h && profile ? "当前 Hub" : "切换"}
                  onPress={() =>
                    void choose(h)
                      .then(() => setOpen(false))
                      .catch((e) => fail(errorMessage(e)))
                  }
                />
                {web && !harmonyShell() && (
                  <Action compact label="新窗口" onPress={() => window.open(h.origin, "_blank", "noopener,noreferrer")} />
                )}
                <Action
                  compact
                  label="重命名"
                  onPress={() => {
                    edit(h.scope ?? h.origin);
                    rename(h.name ?? "");
                  }}
                />
                {current !== h && (
                  <Action
                    compact
                    label="移除"
                    onPress={() =>
                      void forgetHub(h.origin, h.scope)
                        .then(reload)
                        .catch((e) => fail(errorMessage(e)))
                    }
                  />
                )}
              </View>
              {editing === (h.scope ?? h.origin) && (
                <>
                  <Field label="显示名称" value={name} onChangeText={rename} />
                  <Action
                    label="保存"
                    onPress={() =>
                      void changeHubs(async (all) =>
                        all.map((x) => ((x.scope ?? x.origin) === editing ? { ...x, name: name.trim() } : x)),
                      )
                        .then(() => {
                          edit("");
                          void reload();
                        })
                        .catch((e) => fail(errorMessage(e)))
                    }
                  />
                </>
              )}
            </View>
          ))}
          <Field
            label={web ? "HTTPS 地址或邀请链接" : "App 配对链接"}
            value={value}
            autoCapitalize="none"
            autoCorrect={false}
            onChangeText={input}
          />
          <View style={common.row}>
            <Action kind="primary" label="添加 Hub" disabled={!value.trim()} onPress={() => add(value)} />
            {!web && <Action label="扫描二维码" onPress={() => camera(!scan)} />}
          </View>
          {scan && <ScanPanel receive={add} />}
          {!!error && <Notice danger message={error} />}
        </Dialog>
      )}
    </>
  );
}
