import React, { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { ActivityIndicator, KeyboardAvoidingView, Platform, StatusBar, StyleSheet, View } from "react-native";
import { label } from "./i18n";
import { SafeAreaProvider, SafeAreaView, initialWindowMetrics } from "react-native-safe-area-context";

import { APIError, apiFor, errorMessage, type API, type Connection, type Profile } from "./api";
import { HubMenu } from "./HubMenu";
import { MemberDashboard } from "./Sharing";
import { rememberHub, forgetHub, hubs, connectSavedHub, type SavedHub } from "./hubDirectory";
import Dashboard from "./Dashboard";
import { HubSwitchAction, ManualHubSwitch, type ManualHubTarget } from "./HubSwitch";
import { browserHubReady, loadPairedNativeHub, peerOrigin, trustedHubPair, waitForBrowserHub } from "./hubPair";
import { restoreLanguage, t, useLanguage } from "./i18n";
import { useKeyboardPadding } from "./keyboard";
import { desktopPairCode, parsePairURL, type PairLink, type SessionRoute } from "./links";
import LogIn from "./LogIn";
import { temporaryReadFailure, useHubLive, type ReadHealth, type ReadSource } from "./live";
import { RequestTimeoutError, timedRequest } from "./requestTimeout";
import {
  activeState, cacheHubPairLauncher, canSwitchBrowserHub, client, harmonySettings, harmonyShell, initialRoute, listenActivity, listenBrowserHandoff, listenNotifications, listenPairLinks, listenRoutes, listenWebPair,
  navigateHubPair, openRoute, preferCurrentBrowserHub, prepareRoute, readConnection, rememberDesktopHubPair, replaceRoute, saveConnection, saveNotificationPreference, suppressHomeSwipe, switchBrowserHub, updateBrowserSpace, windowsDesktop,
} from "./platform";
import { Action, colors, common, Notice } from "./ui";

async function loadProfile(api: API, request: AbortController) {
  return timedRequest(request.signal, 6000, (signal) => api.me(signal));
}

export default function App() {
  useLanguage();
  useEffect(() => { void restoreLanguage(); }, []);
  return <SafeAreaProvider initialMetrics={Platform.OS === "web" ? undefined : initialWindowMetrics}>
    <SafeAreaView style={styles.root} edges={["top", "right", "bottom", "left"]} testID="app-safe-area">
      {Platform.OS !== "web" && <StatusBar barStyle="dark-content" />}
      <KeyboardShell><Entry /></KeyboardShell>
    </SafeAreaView>
  </SafeAreaProvider>;
}

function KeyboardShell({ children }: { children: React.ReactNode }) {
  if (Platform.OS === "ios") return <KeyboardAvoidingView style={styles.root} behavior="padding">{children}</KeyboardAvoidingView>;
  if (Platform.OS === "android") return <AndroidKeyboardShell>{children}</AndroidKeyboardShell>;
  return <View style={styles.root}>{children}</View>;
}

function AndroidKeyboardShell({ children }: { children: React.ReactNode }) {
  const paddingBottom = useKeyboardPadding();
  return <View style={[styles.root, { paddingBottom }]} testID="keyboard-shell">{children}</View>;
}

function Entry() {
  const [connection, setConnection] = useState<Connection | null>(null);
  const [profile, setProfile] = useState<Profile | null>(null);
  const [route, setRoute] = useState<SessionRoute | null>(initialRoute);
  const [pending, setPending] = useState<PairLink | null>(null);
  const [webCode, setWebCode] = useState<string | null>(null);
  const [browserHandoff, setBrowserHandoff] = useState<string | null>(null);
  const [manualTarget, setManualTarget] = useState<ManualHubTarget | null>(null);
  const [mobileWeb, setMobileWeb] = useState<boolean | null>(null);
  const retryNow = useRef<(() => void) | null>(null);
  const [retrying, setRetrying] = useState(false);
  const profileFailures = useRef(0);
  const [active, setActive] = useState(activeState);
  const [startup, setStartup] = useState(true);
  const [restoring, setRestoring] = useState(false);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const checkedPreferredHub = useRef(preferCurrentBrowserHub());
  const desktopHandoffStarted = useRef(false);
  const workspace = profile?.memberWorkspace ? profile.member : undefined;
  const api = useMemo(() => connection ? apiFor(connection, workspace) : null, [connection, workspace]);

  const acceptProfile = useCallback((result: Profile) => {
    profileFailures.current = 0;
    setProfile(result);
    setMobileWeb(result.client === "mobile-web");
    setRestoring(false);
    setError("");
  }, []);

  const expire = useCallback(() => {
    profileFailures.current = 0;
    setRestoring(false);
    setProfile(null);
    setError(label("登录已过期，请重新连接"));
    if (Platform.OS !== "web") {
      setConnection(null);
      void saveConnection(null).catch(() => {});
    }
  }, []);
  const profileUnavailable = useCallback((failure: unknown, initial = false) => {
    if (failure instanceof APIError && failure.status === 401) {
      setMobileWeb(failure.mobileWeb);
      if (!initial || Platform.OS !== "web") expire();
      return;
    }
    profileFailures.current = temporaryReadFailure(failure) ? 1 : 0;
    setRestoring(true);
  }, [expire]);
  const hubLive = useHubLive(profile?.persistentLive ? api : null, active, expire);
  const liveStatus = useRef(hubLive?.status);
  liveStatus.current = hubLive?.status;
  // A successful overview poll must not reset a failing message request.
  const failedReads = useMemo(() => new Map<ReadSource, number>(), [api]);
  const degradedReads = useCallback(() => Array.from(failedReads.values()).some((count) => count >= 2), [failedReads]);
  const [composing, setComposing] = useState(false);
  const onReadHealth = useCallback<ReadHealth>((source, healthy) => {
    if (healthy) failedReads.delete(source);
    else failedReads.set(source, (failedReads.get(source) ?? 0) + 1);
  }, [failedReads]);

  const acceptRoute = useCallback((next: SessionRoute) => {
    openRoute(next);
    setRoute(next);
  }, []);

  const receiveURL = useCallback((url: string) => {
    if (windowsDesktop && Platform.OS === "web") {
      const code = desktopPairCode(url, window.location.origin);
      if (code) setWebCode(code);
      setError(code ? "" : label("链接无效或地址不匹配。请在「配对桌面版」选择 {origin}，重新生成链接。", { origin: window.location.origin }));
      return;
    }
    try {
      const origin = new URL(url.trim()).origin;
      const code = desktopPairCode(url, origin);
      setPending(code ? { origin, code } : parsePairURL(url));
      setError("");
    }
    catch (error) { setError(errorMessage(error)); }
  }, []);

  useEffect(() => listenWebPair((code) => { setWebCode(code); setError(""); }), []);
  useEffect(() => listenBrowserHandoff((code) => { setBrowserHandoff(code); setError(""); }), []);
  useEffect(() => listenRoutes(setRoute), []);
  const onHome = !!profile && !route && !webCode && !pending;
  useLayoutEffect(() => {
    if (onHome) return suppressHomeSwipe();
  }, [onHome]);
  useEffect(() => { if (profile && !webCode && !pending) prepareRoute(); }, [profile, webCode, pending]);
  useEffect(() => {
    if (connection && profile) void rememberHub(connection, profile).catch(() => {});
  }, [connection, profile]);

  const switchingHub = useRef<AbortController | undefined>(undefined);
  useEffect(() => () => switchingHub.current?.abort(), [connection]);
  const chooseHub = useCallback(async (item: SavedHub, target?: SessionRoute) => {
    if (Platform.OS === "web") {
      if (item.origin !== window.location.origin) window.location.assign(item.origin);
      return;
    }
    if (target?.hubScope && target.hubScope !== item.scope) throw new Error(label("请重新连接"));
    switchingHub.current?.abort();
    const request = new AbortController();
    switchingHub.current = request;
    // A temporarily unreachable Hub must not replace the last working login.
    const selected = await timedRequest(request.signal, 7000, signal => connectSavedHub(item,signal));
    if (request.signal.aborted) return;
    await saveConnection(selected.connection);
    if (request.signal.aborted) return;
    setManualTarget(null);
    setPending(null);
    setRoute(target ?? null);
    setConnection(selected.connection);
    acceptProfile(selected.profile);
  }, [acceptProfile]);
  useEffect(() => {
    if (startup) return;
    return listenNotifications((next) => {
      if (!next.hubScope || profile?.replyScope === next.hubScope) return acceptRoute(next);
      void hubs().then((all) => {
        const item = all.find((h) => h.scope === next.hubScope);
        if (item) return chooseHub(item, next);
      }).catch(() => {});
    });
  }, [acceptRoute, chooseHub, profile?.replyScope, startup]);
  useEffect(() => listenPairLinks(receiveURL), [receiveURL]);
  useEffect(() => listenActivity(setActive), []);

  useEffect(() => {
    let alive = true;
    const request = new AbortController();
    void readConnection().then(async (value) => {
      if (!alive) return;
      setConnection(value);
      if (!value) return;
      try {
        const selected = value.token && value.hubPair ? await loadPairedNativeHub(value, request.signal) : null;
        const result = selected ? selected.profile : await loadProfile(apiFor(value), request);
        if (alive) {
          if (selected) setConnection(selected.connection);
          acceptProfile(result);
        }
      } catch (error) {
        if (alive) profileUnavailable(error, true);
      }
    }).catch((error) => { if (alive) setError(errorMessage(error)); })
      .finally(() => { if (alive) setStartup(false); });
    return () => { alive = false; request.abort(); };
  }, [acceptProfile, profileUnavailable]);

  useEffect(() => {
    const pair = trustedHubPair(profile?.hubPair);
    if (!pair || !connection) return;
    if (profile?.client === "mobile-web") {
      void cacheHubPairLauncher(pair).catch(() => {});
      if (windowsDesktop && peerOrigin(pair, connection.origin)) rememberDesktopHubPair("ready", pair);
    } else if (connection.token && (connection.hubPair?.id !== pair.id || connection.hubPair.home !== pair.home || connection.hubPair.office !== pair.office)) {
      const next = { ...connection, hubPair: pair, storageOrigin: connection.storageOrigin ?? connection.origin };
      setConnection(next);
      void saveConnection(next).catch(() => {});
    }
  }, [profile, connection]);

  useEffect(() => {
    if (!windowsDesktop || !api || !profile || profile.client !== "web" || webCode || preferCurrentBrowserHub() || desktopHandoffStarted.current) return;
    const pair = trustedHubPair(profile.hubPair);
    if (!pair || profile.mobileWebOrigin !== pair[pair.node]) return;
    desktopHandoffStarted.current = true;
    void api.desktopHandoff().then((grant) => {
      if (grant.origin !== pair[pair.node]) return;
      rememberDesktopHubPair("pair", pair);
      navigateHubPair(grant.origin, initialRoute(), grant.code);
    }).catch(() => {});
  }, [api, profile, webCode]);

  useEffect(() => {
    const pair = trustedHubPair(profile?.hubPair ?? connection?.hubPair);
    if (Platform.OS !== "web" || harmonyShell() || !active || !pair?.browserReady || !connection || webCode || browserHandoff || pending || manualTarget || composing || profile?.client === "web") return;
    const other = peerOrigin(pair, connection.origin);
    if (!other) return;
    const request = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    let failures = 0;
    let primarySuccesses = 0;
    const reachable = (origin: string) => browserHubReady(origin, pair, request.signal, 5000);
    const probe = async () => {
      // A working status endpoint does not guarantee authenticated reads.
      // For a partial outage, keep the selection on the synced peer until
      // the user switches back. A status probe alone cannot prove recovery.
      const degraded = () => connection.origin === pair.home && (windowsDesktop || !initialRoute()) &&
        (profile ? (windowsDesktop || liveStatus.current === "live") && degradedReads() : profileFailures.current >= 2);
      // If the current Hub itself is unreachable, use normal failover and
      // keep probing for recovery, even when its last sync was very recent.
      const workingStream = () => liveStatus.current === "live" && !degraded();
      const ready = workingStream() || await reachable(connection.origin);
      if (request.signal.aborted) return;
      if (ready && degraded() && await browserHubReady(other, pair, request.signal, 5000, true) &&
        !request.signal.aborted && degraded()) {
        navigateHubPair(other, initialRoute(), undefined, true);
        return;
      }
      if (request.signal.aborted) return;
      failures = ready || workingStream() ? 0 : failures + 1;
      if (failures >= 2 && await reachable(other) && !request.signal.aborted && !workingStream()) {
        navigateHubPair(other, initialRoute());
        return;
      }

      if (!failures && profile && connection.origin === pair.office && !checkedPreferredHub.current) {
        const primaryReady = (windowsDesktop || !initialRoute()) && await reachable(pair.home);
        if (request.signal.aborted) return;
        primarySuccesses = primaryReady ? primarySuccesses + 1 : 0;
        if (!windowsDesktop && !primaryReady) checkedPreferredHub.current = true;
        if (primarySuccesses >= 2 && (windowsDesktop || !initialRoute())) {
          if (!windowsDesktop) {
            navigateHubPair(pair.home, null);
            return;
          }
          try {
            const grant = api && await timedRequest(request.signal, 8000, (signal) => api.browserHandoff(signal));
            if (grant?.origin === pair.home && !request.signal.aborted) {
              navigateHubPair(pair.home, initialRoute(), grant.code);
              return;
            }
          } catch { /* Stay connected to the standby hub and retry. */ }
        }
      } else {
        primarySuccesses = 0;
      }
      if (!request.signal.aborted) timer = setTimeout(() => void probe(), 2600);
    };
    void probe();
    return () => { request.abort(); clearTimeout(timer); };
  }, [api, connection, profile, webCode, browserHandoff, pending, manualTarget, composing, active, degradedReads]);

  useEffect(() => {
    const pair = trustedHubPair(connection?.hubPair);
    if (!api || !profile || !connection?.token || !pair || !active || loading || pending) return;
    const request = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    const loop = async () => {
      try {
        const degraded = connection.origin === pair.home && degradedReads() && !route &&
          await browserHubReady(pair.office, pair, request.signal, 5000, true) && degradedReads();
        const selected = degraded ? await loadPairedNativeHub({ ...connection, origin: pair.office }, request.signal, true)
          : connection.origin === pair.home && liveStatus.current === "live" ? null : await loadPairedNativeHub(connection, request.signal, true);
        if (!request.signal.aborted && selected && selected.connection.origin !== connection.origin) {
          setConnection(selected.connection);
          setProfile(selected.profile);
          await saveConnection(selected.connection).catch(() => {});
          return;
        }
      } catch (failure) {
        if (!request.signal.aborted && failure instanceof APIError && failure.status === 401) expire();
      }
      if (!request.signal.aborted) timer = setTimeout(() => void loop(), 3500);
    };
    timer = setTimeout(() => void loop(), 3500);
    return () => { request.abort(); clearTimeout(timer); };
  }, [api, connection, active, loading, pending, profile, expire, route, degradedReads]);

  useEffect(() => {
    if (!api || !browserHandoff) return;
    let stopped = false;
    let retries = 0;
    let timer: ReturnType<typeof setTimeout>;
    const accept = async () => {
      try {
        await api.acceptBrowserHandoff(browserHandoff);
        if (stopped) return;
        try {
          const next = await loadProfile(api, new AbortController());
          if (!stopped) acceptProfile(next);
        } catch (failure) {
          if (!stopped) profileUnavailable(failure);
        }
        if (!stopped) setBrowserHandoff(null);
      } catch (failure) {
        if (stopped) return;
        if (failure instanceof APIError && failure.status === 409 && ++retries <= 20) {
          timer = setTimeout(() => void accept(), 750);
          return;
        }
        setError(errorMessage(failure));
        setBrowserHandoff(null);
      }
    };
    void accept();
    return () => { stopped = true; clearTimeout(timer); };
  }, [api, browserHandoff, acceptProfile, profileUnavailable]);

  useEffect(() => {
    if (!restoring || !api || !active || loading || profile || webCode || browserHandoff || pending) return;
    let alive = true;
    let request: AbortController | undefined;
    let timer: ReturnType<typeof setTimeout>;
    let delay = 1000;
    const reconnect = async () => {
      if (request || !alive) return;
      clearTimeout(timer);
      request = new AbortController();
      setRetrying(true);
      try {
        const selected = connection?.token && connection.hubPair ? await loadPairedNativeHub(connection, request.signal) : null;
        const result = selected ? selected.profile : await loadProfile(api, request);
        if (!alive) return;
        if (selected) setConnection(selected.connection);
        acceptProfile(result);
      } catch (error) {
        if (!alive) return;
        if (error instanceof APIError && error.status === 401) {
          setMobileWeb(error.mobileWeb);
          expire();
          return;
        }
        profileFailures.current = temporaryReadFailure(error) ? profileFailures.current + 1 : 0;
        delay = Math.min(delay * 2, 10_000);
        timer = setTimeout(() => void reconnect(), delay);
      } finally {
        request = undefined;
        if (alive) setRetrying(false);
      }
    };
    const online = () => void reconnect();
    retryNow.current = online;
    setRetrying(false);
    timer = setTimeout(online, delay);
    if (Platform.OS === "web") window.addEventListener("online", online);
    return () => {
      alive = false;
      retryNow.current = null;
      request?.abort();
      clearTimeout(timer);
      if (Platform.OS === "web") window.removeEventListener("online", online);
    };
  }, [active, api, browserHandoff, connection, expire, loading, pending, profile, restoring, webCode, acceptProfile]);

  useEffect(() => {
    if ((!workspace && Platform.OS !== "web") || !api || !profile || !active) return;
    let current = true;
    const interval = setInterval(() => {
      void api.me().then((next) => {
        if (current && workspace && next.member?.Revision !== workspace.Revision) acceptProfile(next);
      }).catch((error: unknown) => {
        if (current && error instanceof APIError && error.status === 401) expire();
      });
    }, workspace ? 4000 : 24 * 60 * 60 * 1000);
    return () => { current = false; clearInterval(interval); };
  }, [api, profile, active, expire, workspace, acceptProfile]);

  async function signIn(credential: string) {
    if (!api || loading) return;
    setLoading(true); setError("");
    try { await api.login(credential); acceptProfile(await api.me()); }
    catch (error) { setError(errorMessage(error)); }
    finally { setLoading(false); }
  }

  async function pair() {
    if (loading) return;
    setLoading(true); setError("");
    try {
      if (Platform.OS === "web" && api && webCode) {
        await api.pair(webCode, "web");
        // The one-time code is consumed. Retry only the profile if the response is lost.
        setProfile(null);
        try { acceptProfile(await loadProfile(api, new AbortController())); }
        catch (failure) { profileUnavailable(failure); }
        setWebCode(null);
        return;
      } else if (pending) {
        const result = await apiFor({ origin: pending.origin }).pair(pending.code, client);
        if (!result.token) throw new Error(label("Hub 未返回 App 会话"));
        const next = { origin: pending.origin, token: result.token };
        if (connection && profile) await rememberHub(connection, profile);
        await saveConnection(next);
        setRoute(null);
        setConnection(next);
        setProfile(null);
        setPending(null);
        try { acceptProfile(await apiFor(next).me()); }
        catch (failure) { profileUnavailable(failure); return; }
      }
      setRestoring(false);
    } catch (error) { setError(errorMessage(error)); }
    finally { setLoading(false); }
  }

  async function logout() {
    if (!api) return;
    await api.logout();
    await forgetHub(api.origin, profile?.replyScope).catch(() => {});
    await saveNotificationPreference(false,profile?.replyScope);
    await saveConnection(null);
    setRestoring(false);
    setProfile(null);
    setError("");
    setRoute(null);
    updateBrowserSpace();
    replaceRoute(null);
    if (Platform.OS !== "web") setConnection(null);
  }

  async function retry() {
    if (!api) return;
    setLoading(true); setError("");
    try { setProfile(await api.me()); setRestoring(false); }
    catch (error) {
      if (error instanceof APIError && error.status === 401) expire();
      else setError(errorMessage(error));
    } finally { setLoading(false); }
  }

  // Only use a cached pair while restoring. An authenticated profile supersedes
  // the cache, including when the user has unpaired this Hub.
  const switchPair = profile ? profile.hubPair : restoring ? connection?.hubPair : undefined;
  const paired = trustedHubPair(switchPair);
  const other = paired && connection && profile?.client !== "web" ? peerOrigin(paired, connection.origin) : undefined;
  const switchTitle = label(other === paired?.office ? "切换到备用 Hub" : "切换到主 Hub");
  const switchPairedHub = async (selectedRoute: SessionRoute | null) => {
    if (!paired || !other || !api || !connection) return;
    if (!connection.token) {
      if (!await waitForBrowserHub(other, paired)) {
        throw new Error(label("{target} 暂时无法连接，仍使用{current}", {
          target: label(paired.node === "home" ? "备用 Hub" : "主 Hub"), current: label(paired.node === "home" ? "主 Hub" : "备用 Hub"),
        }));
      }
      const withoutHandoff = () => {
        if (paired.browserReady && !harmonyShell()) navigateHubPair(other, selectedRoute, undefined, true);
        else setManualTarget({ origin: other, route: selectedRoute, title: switchTitle });
      };
      if (!profile || liveStatus.current === "offline" || !canSwitchBrowserHub()) return withoutHandoff();
      let grant;
      try {
        grant = await timedRequest(new AbortController().signal, 8000, (signal) => api.browserHandoff(signal));
      } catch (failure) {
        if (failure instanceof TypeError || failure instanceof RequestTimeoutError ||
          failure instanceof APIError && failure.status >= 500) return withoutHandoff();
        throw failure;
      }
      if (grant.origin !== other) throw new Error(label("备用地址与已配置的 Hub 不符"));
      if (!await switchBrowserHub(other, selectedRoute, grant.code, paired.id)) {
        if (harmonyShell()) return withoutHandoff();
        throw new Error(label("暂时无法切换 Hub，仍使用当前 Hub。"));
      }
      return;
    }
    const selected = await loadPairedNativeHub({ ...connection, origin: other, hubPair: paired }, undefined, true);
    if (selected.connection.origin === connection.origin) return;
    setConnection(selected.connection);
    acceptProfile(selected.profile);
    if (selectedRoute) setRoute(selectedRoute);
    await saveConnection(selected.connection);
  };

  if (startup || browserHandoff) return <View style={styles.center}><ActivityIndicator color={colors.accent} /></View>;
  const manualSwitch = manualTarget && manualTarget.origin === other &&
    <ManualHubSwitch target={manualTarget} close={() => setManualTarget(null)} />;
  const hubMenu = <HubMenu api={api} profile={profile} choose={chooseHub} receive={receiveURL} />;
  if (api && profile && !webCode && !pending) {
    if (profile.member && !workspace) return <>{hubMenu}<MemberDashboard profile={profile} key={profile.replyScope} api={api} logout={logout} expire={expire} initial={route?.sessionId.slice(2)} /></>;
    return <>
      <Dashboard chooseHub={chooseHub} hubMenu={hubMenu} key={JSON.stringify([profile.replyScope, workspace?.Revision])} api={api} profile={profile} route={route} active={active} hubLive={hubLive} onReadHealth={onReadHealth}
        onComposing={setComposing} onRoute={setRoute} onExpired={expire} onLogout={logout} onSwitchHub={other ? switchPairedHub : undefined} />
      {manualSwitch}
    </>;
  }
  const settings = harmonySettings();
  const retrySwitch = other ? <HubSwitchAction title={switchTitle} onSwitch={() => switchPairedHub(route)} />
    : settings && <Action label={t("appSettings")} onPress={settings} />;
  // A failed profile request says nothing about whether the cookie is valid.
  // Keep explicit pairing links usable, but never mount a login form while retrying.
  if (Platform.OS === "web" && restoring && !pending && !webCode) {
    return <View style={[styles.center, styles.retry]}>
      <ActivityIndicator color={colors.accent} />
      <Notice message={label("正在重新连接 Hub，已保存的发送记录会自动恢复。")} />
      <View style={common.row}>
        <Action label={label("重试连接")} disabled={retrying} onPress={() => retryNow.current?.()} />
        {retrySwitch}
      </View>
      {manualSwitch}
    </View>;
  }
  const qrOnly = Platform.OS === "web" && (mobileWeb !== false || harmonyShell() || (!windowsDesktop && !!connection?.hubPair));
  return <View style={styles.root}>
    {restoring && !pending && !webCode && <View style={styles.retry}>
      <Notice message={label("正在重新连接 Hub，已保存的发送记录会自动恢复。")} />
    </View>}
    {connection?.token && !pending && !profile && <View style={styles.retry}>
      <Notice message={label("已保存 Hub 连接，可重试或扫码连接另一台 Hub。")} />
      <View style={common.row}>
        <Action label={label("重试连接")} disabled={loading} onPress={() => void retry()} />
        {retrySwitch}
      </View>
    </View>}
    {Platform.OS !== "web" && !pending && hubMenu}
    <LogIn pending={pending} pendingWeb={webCode} mobileWeb={qrOnly} busy={loading} error={error}
      onURL={receiveURL} onPair={() => void pair()} onLogin={(credential) => void signIn(credential)}
      onCancel={() => { setPending(null); setWebCode(null); setError(""); }} />
  </View>;
}

const styles = StyleSheet.create({
  root: { flex: 1, minHeight: 0, backgroundColor: colors.bg },
  center: { flex: 1, justifyContent: "center", alignItems: "center" },
  retry: { padding: 12, gap: 8 },
});
