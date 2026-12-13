import React, { useMemo, useState } from "react";
import { Animated, ScrollView, StyleSheet, Text, useWindowDimensions, View } from "react-native";

import { label } from "./i18n";
import { CopyBlock } from "./MessageBlocks";
import { tableCellHeading, type MessageTableProps } from "./messageMarkup";
import { Action, colors, common } from "./ui";

export function MessageTable({ table, renderCell }: MessageTableProps) {
  const [showRows, setShowRows] = useState(false);
  const { width, height } = useWindowDimensions();
  const [availableWidth, setAvailableWidth] = useState(0);
  const [scrollX] = useState(() => new Animated.Value(0));
  const { headers, rows, align, source } = table;
  const viewport = availableWidth || Math.max(1, width - 28);
  const firstWidth = headers.length > 2 ? 100 : viewport / headers.length;
  const columnWidth = headers.length > 2 ? Math.max(165, (viewport - firstWidth) / (headers.length - 1)) : firstWidth;
  const tableWidth = firstWidth + (headers.length - 1) * columnWidth;
  const scrollable = tableWidth > viewport + 1;
  const onScroll = useMemo(() => Animated.event([{ nativeEvent: { contentOffset: { x: scrollX } } }], { useNativeDriver: true }), [scrollX]);
  const renderRow = (row: string[], header = false) => <View style={styles.nativeGridRow}>
    {headers.map((_, column) => <Animated.View key={column} style={[styles.nativeGridCell, {
      width: column === 0 ? firstWidth : columnWidth,
      backgroundColor: header || column === 0 ? colors.raised : colors.panel,
    }, column === 0 && scrollable && { zIndex: 1, transform: [{ translateX: scrollX }] }]}>
      <Text selectable style={[common.text, { textAlign: align[column] ?? "left" }, (header || column === 0) && styles.nativeRowHeading]}>
        {renderCell(row[column] ?? "")}
      </Text>
    </Animated.View>)}
  </View>;

  return <View style={styles.nativeTable} testID="message-table" onLayout={(event) => setAvailableWidth(event.nativeEvent.layout.width)}>
    <View style={styles.nativeTableActions}>
      {!showRows && scrollable && <Text style={[common.muted, styles.nativeHint]}>{label("左右滑动查看各列")}</Text>}
      {rows.length > 0 && <Action label={label(showRows ? "返回表格" : "按行查看")} kind="quiet" onPress={() => {
        scrollX.setValue(0);
        setShowRows((value) => !value);
      }} />}
      <CopyBlock text={source} title={label("复制表格")} />
    </View>
    {showRows ? rows.map((row, index) => <View key={index} style={styles.nativeRow}>
      {headers.map((header, column) => <View key={column} style={styles.nativeCell}>
        {!!header && <Text style={common.muted}>{tableCellHeading(header)}</Text>}
        <Text selectable style={[common.text, column === 0 && styles.nativeRowHeading]}>{renderCell(row[column] ?? "")}</Text>
      </View>)}
    </View>) : <Animated.ScrollView horizontal nestedScrollEnabled style={styles.nativeGrid} onScroll={onScroll} scrollEventThrottle={16}>
      <ScrollView nestedScrollEnabled stickyHeaderIndices={[0]} style={{ width: tableWidth, maxHeight: Math.min(420, Math.round(height * 0.55)) }}>
        {renderRow(headers, true)}
        {rows.map((row, index) => <React.Fragment key={index}>{renderRow(row)}</React.Fragment>)}
      </ScrollView>
    </Animated.ScrollView>}
  </View>;
}

const styles = StyleSheet.create({
  nativeTable: { gap: 8 },
  nativeTableActions: { flexDirection: "row", alignItems: "center", justifyContent: "flex-end" },
  nativeHint: { marginRight: "auto", flexShrink: 1 },
  nativeGrid: { borderWidth: 1, borderColor: colors.line, borderRadius: 8, backgroundColor: colors.panel },
  nativeGridRow: { flexDirection: "row", borderBottomWidth: 1, borderColor: colors.line },
  nativeGridCell: { paddingVertical: 8, paddingHorizontal: 10, borderRightWidth: 1, borderColor: colors.line },
  nativeRow: { padding: 12, gap: 8, backgroundColor: colors.panel, borderWidth: 1, borderColor: colors.line, borderRadius: 8 },
  nativeCell: { gap: 2 },
  nativeRowHeading: { fontWeight: "700" },
});
