import React, { useState } from "react";
import { View } from "react-native";

import { languages, setLanguage, t, useLanguage } from "./i18n";
import { Action, common } from "./ui";

export function LanguageSelector() {
  useLanguage();
  const [expanded, setExpanded] = useState(false);
  return <View style={common.block}>
    <View style={common.row}><Action label={t("language")} onPress={() => setExpanded((value) => !value)} /></View>
    {expanded && <LanguageOptions />}
  </View>;
}

export function LanguageOptions() {
  const current = useLanguage();
  return <View accessibilityRole="radiogroup" accessibilityLabel={t("language")} style={common.row}>
    <Action role="radio" label={t("systemLanguage")} selected={current === "system"} onPress={() => setLanguage("system")} />
    {languages.map((option) => <Action key={option.id} role="radio" label={option.name} selected={current === option.id}
      onPress={() => setLanguage(option.id)} />)}
  </View>;
}
