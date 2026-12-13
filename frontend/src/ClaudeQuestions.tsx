import React, { useState } from "react";
import { Pressable, StyleSheet, Text, View } from "react-native";
import { label } from "./i18n";

import type { Question } from "./api";
import { Action, Field, colors, common } from "./ui";

type Answer = { choices: string[]; text: string };

export function ClaudeQuestions({ questions, submit, disabled = false }: {
  questions: Question[]; submit?: (answers: string[]) => void; disabled?: boolean;
}) {
  const [drafts, setDrafts] = useState<Answer[]>(() => questions.map(() => ({ choices: [], text: "" })));
  const answers = drafts.map((draft) => draft.text.trim() || draft.choices.join(", "));

  function edit(index: number, update: (draft: Answer) => Answer) {
    setDrafts((current) => current.map((draft, i) => i === index ? update(draft) : draft));
  }

  return <View style={styles.questions}>
    {questions.map((item, index) => <View key={item.question} style={styles.question}>
      {!!item.header && <Text style={styles.header}>{item.header}</Text>}
      <Text accessibilityRole="header" selectable style={common.label}>{item.question}</Text>
      {submit && item.multiSelect && <Text style={common.muted}>{label("可多选")}</Text>}
      {item.options.map((option) => {
        const selected = drafts[index]?.choices.includes(option.label) ?? false;
        const info = <>
          <Text selectable={!submit} style={common.label}>{option.label}</Text>
          {!!option.description && <Text selectable={!submit} style={common.muted}>{option.description}</Text>}
        </>;
        if (!submit) return <View key={option.label} style={styles.choice}>{info}</View>;
        return <Pressable key={option.label} accessibilityRole={item.multiSelect ? "checkbox" : "radio"}
          accessibilityLabel={[option.label, option.description].filter(Boolean).join("，")}
          accessibilityState={{ checked: selected, disabled }} disabled={disabled}
          onPress={() => edit(index, (draft) => ({
            text: "",
            choices: item.multiSelect
              ? selected ? draft.choices.filter((choice) => choice !== option.label) : [...draft.choices, option.label]
              : [option.label],
          }))}
          style={[styles.choice, selected && styles.selected, disabled && styles.disabled]}>{info}</Pressable>;
      })}
      {!!submit && <Field label={questions.length === 1 ? label("自定义回答") : label("{p0} · 自定义回答", { p0: item.header || item.question })}
        value={drafts[index]?.text} editable={!disabled} maxLength={450}
        onChangeText={(text) => edit(index, (draft) => ({ text, choices: text ? [] : draft.choices }))} />}
    </View>)}
    {!!submit && <View style={styles.actions}>
      <Action kind="primary" label={label("提交回答")} disabled={disabled || !answers.every(Boolean)} onPress={() => submit(answers)} />
    </View>}
  </View>;
}

const styles = StyleSheet.create({
  questions: { gap: 14 },
  question: { gap: 6 },
  header: { color: colors.accent, fontWeight: "700", fontSize: 12 },
  choice: { minHeight: 44, backgroundColor: colors.bg, borderColor: colors.line, borderWidth: 1,
    borderRadius: 8, paddingHorizontal: 10, paddingVertical: 7, gap: 2, justifyContent: "center" },
  selected: { backgroundColor: colors.greenWash, borderColor: colors.accent },
  disabled: { opacity: 0.62 },
  actions: { alignItems: "flex-end" },
});
