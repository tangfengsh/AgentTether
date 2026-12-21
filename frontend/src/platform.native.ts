import Constants from "expo-constants";
import * as Notifications from "expo-notifications";
import * as SecureStore from "expo-secure-store";
import { AppState, Clipboard, Linking, Platform } from "react-native";

import type { Connection, HubPair, NativeClient, Profile, Provider, Registration } from "./api";
import { trustedHubPair } from "./hubPair";
import { hubOrigin, isSecret, sessionRoute, type SessionRoute } from "./links";

const storageKey = "agenttether.connection.v1";
const enabledKey = "agenttether.notifications.v1";
export const client = Platform.OS as NativeClient;

export async function readClientPreference(key: string) {
  return SecureStore.getItemAsync(key);
}

export async function writeClientPreference(key: string, value: string) {
  await SecureStore.setItemAsync(key, value, { keychainAccessible: SecureStore.WHEN_UNLOCKED_THIS_DEVICE_ONLY });
}

export function browserSpace(): string | undefined { return undefined; }
export function updateBrowserSpace(_space?: string) {}

export async function readConnection(): Promise<Connection | null> {
  const stored = await SecureStore.getItemAsync(storageKey);
  if (!stored) return null;
  try {
    const value = JSON.parse(stored);
    if (typeof value?.origin !== "string" || typeof value?.token !== "string" || !isSecret(value.token)) return null;
    return { origin: hubOrigin(value.origin), token: value.token, hubPair: trustedHubPair(value.hubPair),
      storageOrigin: typeof value.storageOrigin === "string" ? hubOrigin(value.storageOrigin) : undefined };
  } catch { return null; }
}

export async function saveConnection(connection: Connection | null) {
  if (!connection) {
    await SecureStore.deleteItemAsync(storageKey);
    return;
  }
  await SecureStore.setItemAsync(storageKey, JSON.stringify(connection), {
    keychainAccessible: SecureStore.WHEN_UNLOCKED_THIS_DEVICE_ONLY,
  });
}

export const windowsDesktop = false;
export function harmonySettings(): (() => void) | undefined { return undefined; }
export function harmonyShell() { return false; }
export function rememberDesktopHubPair(_kind: "pair" | "ready", _pair: HubPair) {}
export function listenWebPair(_receive: (code: string) => void) { return () => {}; }
export function listenBrowserHandoff(_receive: (code: string) => void) { return () => {}; }
export async function cacheHubPairLauncher(_pair: HubPair) {}
export function preferCurrentBrowserHub() { return false; }
export function navigateHubPair(_origin: string, _route: SessionRoute | null, _code?: string, _stay?: boolean) {}
export function canSwitchBrowserHub() { return false; }
export async function switchBrowserHub(_origin: string, _route: SessionRoute | null, _code: string, _pairID: string) { return false; }
export function initialRoute(): SessionRoute | null { return null; }
export function prepareRoute() {}
export async function copyText(text: string) { Clipboard.setString(text); }
export function suppressHomeSwipe() { return () => {}; }
export function openRoute(_route: SessionRoute) {}
export function closeRoute(): boolean { return true; }
export function replaceRoute(_route: SessionRoute | null) {}
export function listenRoutes(_receive: (route: SessionRoute | null) => void) { return () => {}; }

export function listenPairLinks(receive: (url: string) => void) {
  let running = true;
  void Linking.getInitialURL().then((url) => { if (running && url) receive(url); }).catch(() => {});
  const sub = Linking.addEventListener("url", ({ url }) => receive(url));
  return () => { running = false; sub.remove(); };
}

Notifications.setNotificationHandler({
  handleNotification: async () => ({
    shouldShowBanner: true,
    shouldShowList: true,
    shouldPlaySound: false,
    shouldSetBadge: false,
  }),
});

export function listenNotifications(receive: (route: SessionRoute) => void) {
  let active = true;
  const handled = new Set<string>();
  const handle = (response: Notifications.NotificationResponse | null) => {
    if (!active || !response || response.actionIdentifier !== Notifications.DEFAULT_ACTION_IDENTIFIER) return;
    const { identifier, content } = response.notification.request;
    const route = sessionRoute(content.data);
    if (!route || handled.has(identifier)) return;
    handled.add(identifier);
    receive(route);
    void Notifications.clearLastNotificationResponseAsync().catch(() => {});
  };
  const sub = Notifications.addNotificationResponseReceivedListener(handle);
  void Notifications.getLastNotificationResponseAsync().then(handle).catch(() => {});
  return () => { active = false; sub.remove(); };
}

export function activeState() { return AppState.currentState !== "background"; }
export function listenActivity(receive: (active: boolean) => void) {
  const sub = AppState.addEventListener("change", (state) => receive(state === "active"));
  return () => sub.remove();
}

export function notificationUnavailable(_profile: Profile) {
  return "Hub 尚未启用此 App 的通知渠道。";
}

export function supportedProvider(profile: Profile): Provider | null {
  return profile.pushProviders.includes("expo") ? "expo" : null;
}

export async function notificationRegistration(_profile: Profile): Promise<Registration> {
  const projectId = Constants.easConfig?.projectId ?? Constants.expoConfig?.extra?.eas?.projectId;
  if (typeof projectId !== "string" || !projectId) throw new Error("此 App 构建尚未配置 Expo 推送项目");
  if (Platform.OS === "android") {
    await Notifications.setNotificationChannelAsync("agenttether", {
      name: "AgentTether 会话通知",
      importance: Notifications.AndroidImportance.HIGH,
    });
  }
  let permissions = await Notifications.getPermissionsAsync();
  if (permissions.status !== "granted") permissions = await Notifications.requestPermissionsAsync();
  if (permissions.status !== "granted") throw new Error("通知权限未开启，请在系统设置中允许");
  return { provider: "expo", address: (await Notifications.getExpoPushTokenAsync({ projectId })).data };
}

export async function readNotificationPreference(scope?: string) {
  if (!scope || !isSecret(scope)) return (await SecureStore.getItemAsync(enabledKey)) === "1";
  return (await SecureStore.getItemAsync(enabledKey + "." + scope)) === "1";
}
export async function migrateNotificationPreference(scope: string) {
  if (!isSecret(scope) || (await SecureStore.getItemAsync(enabledKey)) !== "1") return;
  await saveNotificationPreference(true, scope);
  await SecureStore.deleteItemAsync(enabledKey);
}

export async function saveNotificationPreference(enabled: boolean, scope?: string) {
  const key = scope && isSecret(scope) ? enabledKey + "." + scope : enabledKey;
  if (enabled) await SecureStore.setItemAsync(key, "1");
  else await SecureStore.deleteItemAsync(key);
}
