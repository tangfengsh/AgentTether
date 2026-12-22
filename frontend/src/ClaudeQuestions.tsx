import React, { useState } from "react";
import { Pressable, StyleSheet, Text, View } from "react-native";
import { label } from "./i18n";

import type { Question } from "./api";
import { Action, Field, colors, common } from "./ui";

export type Answer = { choices: string[]; text: string };

export function ClaudeQuestions({ questions, submit, submitLabel, disabled = false, handoff = false, shared }: {
  submitLabel?: string;
  shared?: { drafts: Answer[]; change: (drafts: Answer[]) => void };
  questions: Question[]; submit?: (answers: string[]) => void; disabled?: boolean; handoff?: boolean;
}) {
  const [local, setDrafts] = useState<Answer[]>(() => questions.map(() => ({ choices: [], text: "" })));
  const drafts = shared?.drafts ?? local;
  const [review, setReview] = useState(false);
  const answers = drafts.map((draft) => draft.text.trim() || draft.choices.join(", "));

  function edit(index: number, update: (draft: Answer) => Answer) {
    const apply = (current: Answer[]) => current.map((draft, i) => i === index ? update(draft) : draft);
    if (shared) shared.change(apply(drafts));
    else setDrafts(apply);
  }

  if (handoff && submit && review && !disabled) return <View style={styles.questions}>
    {questions.map((item, index) => <View key={item.question} style={styles.question}>
      <Text style={common.muted}>{item.question}</Text>
      <Text style={common.label}>{answers[index]}</Text>
    </View>)}
    <Text accessibilityRole="alert" style={styles.warning}>{label("接管会结束本机 Claude Code 进程，保留对话，并将回答作为新消息发到原会话。")}</Text>
    <View style={[common.row, { justifyContent: "flex-end" }]}>
      <Action kind="quiet" label={label("取消")} onPress={() => setReview(false)} />
      <Action kind="danger" label={label("确认接管并发送")} onPress={() => { setReview(false); submit(answers); }} />
    </View>
  </View>;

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
        if (!submit) return <View key={option.label} style={styles.option}>
          <Text style={common.muted}>•</Text>
          <View style={styles.optionBody}>{info}</View>
        </View>;
        return <Pressable key={option.label} accessibilityRole={item.multiSelect ? "checkbox" : "radio"}
          accessibilityLabel={[option.label, option.description].filter(Boolean).join("，")}
          aria-checked={selected} aria-disabled={disabled} accessibilityState={{ checked: selected, disabled }} disabled={disabled}
          onPress={() => edit(index, (draft) => ({
            text: "",
            choices: item.multiSelect
              ? selected ? draft.choices.filter((choice) => choice !== option.label) : [...draft.choices, option.label]
              : [option.label],
          }))}
          style={[styles.option, styles.choice, selected && styles.selected, disabled && styles.disabled]}>
          <View style={[styles.mark, !item.multiSelect && styles.radio, selected && styles.checked]} />
          <View style={styles.optionBody}>{info}</View>
        </Pressable>;
      })}
      {!!submit && <Field label={questions.length === 1 ? label("自定义回答") : label("{p0} · 自定义回答", { p0: item.header || item.question })}
        value={drafts[index]?.text} editable={!disabled} maxLength={450}
        onChangeText={(text) => edit(index, (draft) => ({ text, choices: text ? [] : draft.choices }))} />}
    </View>)}
    {!!submit && <View style={styles.actions}>
      <Action kind="primary" label={submitLabel ?? label(handoff ? "核对回答" : "提交回答")} disabled={disabled || !answers.every(Boolean)}
        onPress={() => handoff ? setReview(true) : submit(answers)} />
    </View>}
  </View>;
}

const styles = StyleSheet.create({
  questions: { gap: 14 },
  question: { gap: 6 },
  warning: { color: colors.amber, fontSize: 14, lineHeight: 21, backgroundColor: colors.amberWash, padding: 10, borderRadius: 8 },
  header: { color: colors.accent, fontWeight: "700", fontSize: 12 },
  option: { flexDirection: "row", alignItems: "flex-start", gap: 8 },
  optionBody: { flex: 1, gap: 2 },
  choice: { minHeight: 44, backgroundColor: colors.bg, borderColor: colors.line, borderWidth: 1,
    borderRadius: 8, paddingHorizontal: 10, paddingVertical: 7, alignItems: "center" },
  mark: { width: 15, height: 15, borderRadius: 3, borderColor: colors.subtle, borderWidth: 1 },
  radio: { borderRadius: 8 },
  checked: { borderColor: colors.accent, borderWidth: 5 },
  selected: { backgroundColor: colors.greenWash, borderColor: colors.accent },
  disabled: { opacity: 0.62 },
  actions: { alignItems: "flex-end" },
});
