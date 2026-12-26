import React from "react";
import { StyleSheet, View } from "react-native";
import Svg, { Path } from "react-native-svg";
import { colors } from "./ui";

const paths = {
  close: "M6 6l12 12M18 6 6 18",
  search: "M17.5 10.5a7 7 0 1 0-14 0 7 7 0 0 0 14 0ZM16 16l5 5",
  refresh: "M20.5 5v5h-5M3.5 19v-5h5M20.5 10a8.6 8.6 0 0 0-14.9-3.4L4 8.5M3.5 14a8.6 8.6 0 0 0 14.9 3.4L20 15.5",
  reset: "M8 4 3 9l5 5M4 9h10a6 6 0 0 1 0 12h-3",
  check: "M5 12.5 9.5 17 19 7.5",
  session: "M5 4h14a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2h-8l-6 3v-3a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2ZM8 9h8m-8 4h5",
  cube: "m12 2 9 5v10l-9 5-9-5V7l9-5ZM3 7l9 5 9-5m-9 5v10",
  astra: "M10 3c1 6.5 2.5 8 9 9-6.5 1-8 2.5-9 9-1-6.5-2.5-8-9-9 6.5-1 8-2.5 9-9ZM19 2v6m-3-3h6",
  terra: "M21.5 12a9.5 9.5 0 1 1-19 0 9.5 9.5 0 0 1 19 0ZM2.5 12h19M12 2.5c-5.5 4-5.5 15 0 19 5.5-4 5.5-15 0-19Z",
  sol: "M17 12a5 5 0 1 1-10 0 5 5 0 1 1 10 0ZM12 1v2.5M12 20.5V23M1 12h2.5m17 0H23M4.2 4.2 6 6m12 12 1.8 1.8m0-15.6L18 6M6 18l-1.8 1.8",
  luna: "M20.7 14.7A9.2 9.2 0 0 1 9.3 3.3a9.2 9.2 0 1 0 11.4 11.4ZM17 3v6m-3-3h6",
};

export function PickerIcon({ name, size = 18, color = colors.subtle }: {
  name: keyof typeof paths; size?: number; color?: string;
}) {
  return <Svg width={size} height={size} viewBox="0 0 24 24" aria-hidden>
    <Path d={paths[name]} fill="none" stroke={color} strokeWidth={name === "check" ? 3 : 1.8}
      strokeLinecap="round" strokeLinejoin="round" />
  </Svg>;
}

const palette = {
  astra: [colors.accent, colors.greenWash],
  sol: [colors.amber, colors.amberWash],
  terra: [colors.blue, colors.blueWash],
  luna: [colors.blue, colors.blueWash],
  cube: [colors.subtle, colors.raised],
  session: [colors.subtle, colors.raised],
} as const;

export function ModelIcon({ name, selected }: { name?: string; selected: boolean }) {
  // The catalog is supplied by the Worker. Unknown families use the generic model symbol.
  const family = name?.toLowerCase().match(/\b(astra|sol|terra|luna)\b/)?.[1] as keyof typeof palette | undefined;
  const icon = name === undefined ? "session" : family ?? "cube";
  const [color, backgroundColor] = palette[icon];
  return <View style={[styles.tile, { backgroundColor: selected ? colors.panel : backgroundColor }]}>
    <PickerIcon name={icon} color={color} />
  </View>;
}

const styles = StyleSheet.create({
  tile: { width: 30, height: 30, alignItems: "center", justifyContent: "center", borderRadius: 9 },
});
