import React, { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { ActivityIndicator, KeyboardAvoidingView, Platform, StatusBar, StyleSheet, View } from "react-native";
import { label } from "./i18n";
import { SafeAreaProvider, SafeAreaView, initialWindowMetrics } from "react-native-safe-area-context";

import { APIError, apiFor, errorMessage, type API, type Connection, type Profile } from "./api";
import Dashboard from "./Dashboard";
import { browserHubReady, loadPairedNativeHub, peerOrigin, trustedHubPair, waitForBrowserHub } from "./hubPair";
import { restoreLanguage, useLanguage } from "./i18n";
import { useKeyboardPadding } from "./keyboard";
import { desktopPairCode, parsePairURL, type PairLink, type SessionRoute } from "./links";
import LogIn from "./LogIn";
import { useHubLive } from "./live";
import {
  activeState, cacheHubPairLauncher, canSwitchBrowserHub, client, harmonyShell, initialRoute, listenActivity, listenBrowserHandoff, listenNotifications, listenPairLinks, listenRoutes, listenWebPair,
  navigateHubPair, openRoute, preferCurrentBrowserHub, prepareRoute, readConnection, rememberDesktopHubPair, replaceRoute, saveConnection, saveNotificationPreference, suppressHomeSwipe, switchBrowserHub, updateBrowserSpace, windowsDesktop,
} from "./platform";
import { Action, colors, common, Notice } from "./ui";

async function loadProfile(api: API, request: AbortController) {
  const timer = setTimeout(() => request.abort(), 6000);
  try { return await api.me(request.signal); }
  finally { clearTimeout(timer); }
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

// Android 15+ forces edge-to-edge, so `adjustResize` no longer shrinks the window; pad by the measured keyboard height instead.
function KeyboardShell({ children }: { children: React.ReactNode }) {
  const keyboard = useKeyboardPadding();
  if (Platform.OS === "ios") return <KeyboardAvoidingView style={styles.root} behavior="padding">{children}</KeyboardAvoidingView>;
  if (Platform.OS !== "android") return <View style={styles.root}>{children}</View>;
  return <View style={styles.root} onLayout={keyboard.onLayout} testID="keyboard-shell">
    <View style={[styles.root, keyboard.paddingBottom > 0 && { paddingBottom: keyboard.paddingBottom }]}>{children}</View>
  </View>;
}

function Entry() {
  const [connection, setConnection] = useState<Connection | null>(null);
  const [profile, setProfile] = useState<Profile | null>(null);
  const [route, setRoute] = useState<SessionRoute | null>(initialRoute);
  const [pending, setPending] = useState<PairLink | null>(null);
  const [webCode, setWebCode] = useState<string | null>(null);
  const [browserHandoff, setBrowserHandoff] = useState<string | null>(null);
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
  const api = useMemo(() => connection ? apiFor(connection) : null, [connection]);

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
    profileFailures.current = 1;
    setRestoring(true);
  }, [expire]);
  const hubLive = useHubLive(profile?.persistentLive ? api : null, active, expire);
  const liveStatus = useRef(hubLive?.status);
  liveStatus.current = hubLive?.status;
  const unhealthy = useRef<API | null>(null);
  const onReadHealth = useCallback((healthy: boolean) => { unhealthy.current = healthy ? null : api; }, [api]);

  const acceptRoute = useCallback((next: SessionRoute) => {
    openRoute(next);
    setRoute(next);
  }, []);

  const receiveURL = useCallback((url: string) => {
    if (windowsDesktop && Platform.OS === "web") {
      const code = desktopPairCode(url, window.location.origin);
      if (code) setWebCode(code);
      setError(code ? "" : label("请粘贴当前 Hub 生成的桌面配对链接。"));
      return;
    }
    try { setPending(parsePairURL(url)); setError(""); }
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
  useEffect(() => listenNotifications(acceptRoute), [acceptRoute]);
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
    if (Platform.OS !== "web" || harmonyShell() || !active || !pair?.browserReady || !connection || webCode || browserHandoff || pending || profile?.client === "web") return;
    const other = peerOrigin(pair, connection.origin);
    if (!other) return;
    const request = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    let failures = 0;
    let primarySuccesses = 0;
    const reachable = (origin: string) => browserHubReady(origin, pair, request.signal, 5000);
    const probe = async () => {
      // A working status endpoint does not guarantee profile or dashboard reads.
      const degraded = () => !initialRoute() && connection.origin === pair.home &&
        (profile ? liveStatus.current === "live" && api && unhealthy.current === api : profileFailures.current >= 2);
      if (degraded() && await browserHubReady(other, pair, request.signal, 5000, true) &&
        !request.signal.aborted && degraded()) {
        navigateHubPair(other, null, undefined, true);
        return;
      }
      const ready = liveStatus.current === "live" || await reachable(connection.origin);
      if (request.signal.aborted) return;
      failures = ready || liveStatus.current === "live" ? 0 : failures + 1;
      if (failures >= 2 && await reachable(other) && !request.signal.aborted && liveStatus.current !== "live") {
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
            const grant = await api?.browserHandoff();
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
  }, [api, connection, profile, webCode, browserHandoff, pending, active]);

  useEffect(() => {
    const pair = trustedHubPair(connection?.hubPair);
    if (!api || !profile || !connection?.token || !pair || !active || loading || pending) return;
    const request = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    const loop = async () => {
      try {
        const degraded = connection.origin === pair.home && unhealthy.current === api && !route &&
          await browserHubReady(pair.office, pair, request.signal, 5000, true) && unhealthy.current === api;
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
  }, [api, connection, active, loading, pending, profile, expire, route]);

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
        profileFailures.current++;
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
    if (Platform.OS !== "web" || !api || !profile || !active) return;
    let current = true;
    const interval = setInterval(() => {
      void api.me().catch((error: unknown) => {
        if (current && error instanceof APIError && error.status === 401) expire();
      });
    }, 24 * 60 * 60 * 1000);
    return () => { current = false; clearInterval(interval); };
  }, [api, profile, active, expire]);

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
        await saveConnection(next);
        setConnection(next);
        setProfile(null);
        setPending(null);
        setProfile(await apiFor(next).me());
      }
      setRestoring(false);
    } catch (error) { setError(errorMessage(error)); }
    finally { setLoading(false); }
  }

  async function logout() {
    if (!api) return;
    await api.logout();
    await saveNotificationPreference(false);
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

  const switchPairedHub = useCallback(async (selectedRoute: SessionRoute | null) => {
    const pair = trustedHubPair(profile?.hubPair);
    if (!pair || !api || !connection || profile?.client === "web") return;
    const other = connection.token ? (connection.origin === pair.home ? pair.office : pair.home) : peerOrigin(pair, connection.origin);
    if (!other) return;
    if (!connection.token) {
      if (!canSwitchBrowserHub()) throw new Error(label("请更新鸿蒙 App 后再切换 Hub。"));
      if (!await waitForBrowserHub(other, pair)) {
        throw new Error(label("{target} 暂时无法连接，仍使用{current}", {
          target: label(pair.node === "home" ? "备用 Hub" : "主 Hub"), current: label(pair.node === "home" ? "主 Hub" : "备用 Hub"),
        }));
      }
      const grant = await api.browserHandoff();
      if (grant.origin !== other) throw new Error(label("备用地址与已配置的 Hub 不符"));
      if (!await switchBrowserHub(other, selectedRoute, grant.code, pair.id)) {
        throw new Error(label("暂时无法切换 Hub，仍使用当前 Hub。"));
      }
      return;
    }
    const selected = await loadPairedNativeHub({ ...connection, origin: other, hubPair: pair }, undefined, true);
    if (selected.connection.origin === connection.origin) return;
    setConnection(selected.connection);
    setProfile(selected.profile);
    if (selectedRoute) setRoute(selectedRoute);
    await saveConnection(selected.connection);
  }, [api, connection, profile]);

  if (startup || browserHandoff) return <View style={styles.center}><ActivityIndicator color={colors.accent} /></View>;
  if (api && profile && !webCode && !pending) {
    return <Dashboard api={api} profile={profile} route={route} active={active} hubLive={hubLive} onReadHealth={onReadHealth}
      onRoute={setRoute} onExpired={expire} onLogout={logout} onSwitchHub={profile.hubPair && profile.client !== "web" ? switchPairedHub : undefined} />;
  }
  // A failed profile request says nothing about whether the cookie is valid.
  // Keep explicit pairing links usable, but never mount a login form while retrying.
  if (Platform.OS === "web" && restoring && !pending && !webCode) {
    return <View style={[styles.center, styles.retry]}>
      <ActivityIndicator color={colors.accent} />
      <Notice message={label("正在重新连接 Hub，已保存的发送记录会自动恢复。")} />
      <Action label={label("重试连接")} disabled={retrying} onPress={() => retryNow.current?.()} />
    </View>;
  }
  const qrOnly = Platform.OS === "web" && (mobileWeb !== false || harmonyShell() || !!connection?.hubPair);
  return <View style={styles.root}>
    {restoring && !pending && !webCode && <View style={styles.retry}>
      <Notice message={label("正在重新连接 Hub，已保存的发送记录会自动恢复。")} />
    </View>}
    {connection?.token && !pending && !profile && <View style={styles.retry}>
      <Notice message={label("已保存 Hub 连接，可重试或扫码连接另一台 Hub。")} />
      <View style={common.row}><Action label={label("重试连接")} disabled={loading} onPress={() => void retry()} /></View>
    </View>}
    <LogIn pending={pending} pendingWeb={!!webCode} mobileWeb={qrOnly} busy={loading} error={error}
      onURL={receiveURL} onPair={() => void pair()} onLogin={(credential) => void signIn(credential)}
      onCancel={() => { setPending(null); setWebCode(null); setError(""); }} />
  </View>;
}

const styles = StyleSheet.create({
  root: { flex: 1, minHeight: 0, backgroundColor: colors.bg },
  center: { flex: 1, justifyContent: "center", alignItems: "center" },
  retry: { padding: 12, gap: 8 },
});
