import type { ExpoConfig } from "expo/config";

const googleServicesFile = process.env.AGENTTETHER_GOOGLE_SERVICES_FILE;
const projectId = process.env.EXPO_PUBLIC_AGENTTETHER_PROJECT_ID;

const build = Number(process.env.AGENTTETHER_MOBILE_BUILD || 1);
if (!Number.isSafeInteger(build) || build < 1 || build > 2100000000) {
  throw new Error("Invalid mobile build number");
}

const config: ExpoConfig = {
  name: "AgentTether",
  slug: "agenttether",
  version: "0.1.0",
  scheme: "agenttether",
  orientation: "default",
  userInterfaceStyle: "light",
  plugins: [
    ["expo-camera", { cameraPermission: "扫描 AgentTether 登录二维码", recordAudioAndroid: false, barcodeScannerEnabled: true }],
    ["expo-notifications", { defaultChannel: "agenttether" }],
    "expo-secure-store",
    "expo-sharing",
  ],
  ios: { buildNumber: String(build), bundleIdentifier: "com.agenttether.mobile", supportsTablet: true },
  android: {
    versionCode: build,
    package: "com.agenttether.mobile",
    softwareKeyboardLayoutMode: "resize",
    blockedPermissions: ["android.permission.RECORD_AUDIO"],
    ...(googleServicesFile ? { googleServicesFile } : {}),
  },
  web: { bundler: "metro", output: "single", name: "AgentTether", lang: "zh-CN" },
  extra: projectId ? { eas: { projectId } } : {},
};

export default config;
