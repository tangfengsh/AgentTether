import React, { useCallback, useEffect, useRef, type ComponentRef } from "react";
import { Platform, View, type NativeScrollEvent, type NativeSyntheticEvent, type ScrollView } from "react-native";
import { label } from "./i18n";
import { Action, Notice } from "./ui";

type ScrollListener = (top: number, bottom: number, viewportTop?: number) => void;
export type Subscribe = (listener: ScrollListener) => () => void;

export function useListPagination(key: string) {
  const listeners = useRef(new Set<ScrollListener>());
  const position = useRef({ key, top: 0 });
  const scrollView = useRef<ComponentRef<typeof ScrollView>>(null);
  const subscribe = useCallback<Subscribe>((listener) => {
    listeners.current.add(listener);
    return () => { listeners.current.delete(listener); };
  }, []);
  const onScroll = ({ nativeEvent }: NativeSyntheticEvent<NativeScrollEvent>) => {
    const top = nativeEvent.contentOffset.y;
    const previous = position.current;
    position.current = { key, top };
    if (top <= (previous.key === key ? previous.top : 0)) return;
    const viewport = Platform.OS === "web" ? scrollView.current?.getScrollableNode() as unknown as HTMLElement | undefined : undefined;
    const viewportTop = viewport?.getBoundingClientRect().top;
    for (const listener of listeners.current) listener(top, top + nativeEvent.layoutMeasurement.height, viewportTop);
  };
  return { scrollView, subscribe, onScroll };
}

export function LoadMore({ title, subscribe, groupEnd, load, loading = false, error = "", active = true }: {
  title: string; subscribe: Subscribe; groupEnd?: () => number | undefined; load: () => void;
  loading?: boolean; error?: string; active?: boolean;
}) {
  const offset = useRef<number | undefined>(undefined);
  const footer = useRef<ComponentRef<typeof View>>(null);
  const loadRef = useRef(load);
  loadRef.current = load;
  useEffect(() => {
    if (!active || loading || error) return;
    return subscribe((top, bottom, viewportTop) => {
      // On web, a footer can move without resizing when rows are inserted above it.
      const bounds = viewportTop === undefined ? undefined : (footer.current as unknown as HTMLElement | null)?.getBoundingClientRect();
      const target = bounds && viewportTop !== undefined ? top + bounds.top - viewportTop : groupEnd ? groupEnd() : offset.current;
      if (target !== undefined && target >= top && target <= bottom + 72) loadRef.current();
    });
  }, [active, loading, error, groupEnd, subscribe]);
  return <View ref={footer} onLayout={({ nativeEvent }) => { offset.current = nativeEvent.layout.y; }}>
    {!!error && <Notice message={error} danger />}
    <Action label={loading ? label("正在加载…") : error ? label("重试") : title}
      disabled={loading || !active} kind="quiet" onPress={load} />
  </View>;
}
