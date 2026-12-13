import React, { useMemo, useState, type ReactNode } from "react";
import { Platform, ScrollView, StyleSheet, Text, View } from "react-native";
import { refractor } from "refractor";

import { label } from "./i18n";
import { copyText } from "./platform";
import { Action, colors, common, Dialog } from "./ui";

const languageNames: Record<string, string> = {
  bash: "Bash", shell: "Shell", sh: "Shell", c: "C", cpp: "C++", csharp: "C#", cs: "C#",
  diff: "Diff", go: "Go", html: "HTML", java: "Java", javascript: "JavaScript", js: "JavaScript",
  json: "JSON", python: "Python", py: "Python", sql: "SQL", typescript: "TypeScript", ts: "TypeScript",
  xml: "XML", yaml: "YAML", yml: "YAML",
};

export function CopyBlock({ text, title }: { text: string; title: string }) {
  const [copied, setCopied] = useState<string>();
  const [fallback, setFallback] = useState(false);
  return <>
    <Action label={copied === text ? label("已复制") : title} kind="quiet" onPress={() => {
      void copyText(text).then(() => setCopied(text), () => setFallback(true));
    }} />
    {fallback && <Dialog title={title} close={() => setFallback(false)}>
      <Text style={common.muted}>{label("长按选择并复制原文。")}</Text>
      <Text selectable style={common.code}>{text}</Text>
    </Dialog>}
  </>;
}

type SyntaxNode = ReturnType<typeof refractor.highlight>["children"][number];

function syntaxNodes(nodes: SyntaxNode[]): ReactNode[] {
  return nodes.map((node, index) => {
    if (node.type === "text") return node.value;
    if (node.type !== "element") return null;
    const tokens = Array.isArray(node.properties.className) ? node.properties.className : [];
    const contents = syntaxNodes(node.children);
    if (Platform.OS === "web") return <span key={index} className={tokens.join(" ")}>{contents}</span>;
    let color: string | undefined;
    if (tokens.includes("deleted")) color = colors.danger;
    else if (tokens.includes("inserted") || tokens.includes("string")) color = colors.accent;
    else if (tokens.includes("keyword") || tokens.includes("function") || tokens.includes("class-name")) color = colors.blue;
    else if (tokens.includes("number") || tokens.includes("constant")) color = colors.amber;
    else if (tokens.includes("comment")) color = colors.subtle;
    return <Text key={index} style={{ color }}>{contents}</Text>;
  });
}

export function MessageCode({ text, language }: { text: string; language: string }) {
  const [wrap, setWrap] = useState(false);
  const grammar = language.toLowerCase();
  const title = (Object.hasOwn(languageNames, grammar) ? languageNames[grammar] : language) || label("代码");
  const content = useMemo(() => {
    if (text.length > 24_000 || !refractor.registered(grammar)) return text;
    try { return syntaxNodes(refractor.highlight(text, grammar).children); }
    catch { return text; }
  }, [text, grammar]);
  return <View style={styles.codeCard} testID="message-code">
    <View style={styles.codeToolbar}>
      <Text numberOfLines={1} style={styles.language}>{title}</Text>
      <Action label={label("自动换行")} selected={wrap} kind="quiet" onPress={() => setWrap((value) => !value)} />
      <CopyBlock text={text} title={label("复制代码")} />
    </View>
    {Platform.OS === "web" ? <pre className="message-code-content" data-wrap={wrap} tabIndex={wrap ? undefined : 0}><code>{content}</code></pre>
      : wrap ? <Text selectable style={[common.code, styles.nativeCode]}>{content}</Text>
      : <ScrollView horizontal nestedScrollEnabled><Text selectable style={[common.code, styles.nativeCode]}>{content}</Text></ScrollView>}
  </View>;
}

const styles = StyleSheet.create({
  codeCard: { minWidth: 0, overflow: "hidden", backgroundColor: colors.panel, borderColor: colors.line, borderWidth: 1, borderRadius: 10 },
  codeToolbar: { flexDirection: "row", alignItems: "center", paddingHorizontal: 8, backgroundColor: colors.raised, borderBottomWidth: 1, borderColor: colors.line },
  language: { flex: 1, minWidth: 0, paddingLeft: 5, fontWeight: "700", color: colors.accent, fontSize: 13 },
  nativeCode: { padding: 12, fontFamily: Platform.OS === "ios" ? "Menlo" : "monospace" },
});
