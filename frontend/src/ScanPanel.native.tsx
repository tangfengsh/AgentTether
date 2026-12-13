import React from "react";
import { CameraView, useCameraPermissions } from "expo-camera";
import { StyleSheet, Text, View } from "react-native";
import { label } from "./i18n";

import { Action, colors } from "./ui";

export default function ScanPanel({ receive }: { receive: (url: string) => void }) {
  const [permission, request] = useCameraPermissions();
  if (!permission?.granted) {
    return (
      <View style={styles.permission}>
        <Text style={{ color: colors.subtle }}>{label("允许相机权限后扫描网页上的连接二维码。")}</Text>
        <Action label={label("允许相机")} onPress={() => void request()} />
      </View>
    );
  }
  return <CameraView
    accessibilityLabel={label("二维码取景框")}
    barcodeScannerSettings={{ barcodeTypes: ["qr"] }}
    onBarcodeScanned={({ data }) => receive(data)}
    style={styles.camera}
  />;
}

const styles = StyleSheet.create({
  permission: { gap: 12, alignItems: "flex-start" },
  camera: { height: 220, borderRadius: 12, overflow: "hidden", width: "100%" },
});
