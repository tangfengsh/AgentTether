import { toByteArray } from "base64-js";
import React, { useEffect, useRef, useState } from "react";
import { Image, Pressable, ScrollView, Text, View, useWindowDimensions } from "react-native";
import { errorMessage, randomID, type API, type WorkspaceRequest, type WorkspaceResult } from "./api";
import { pressPoint } from "./pressPoint";
import { label, language } from "./i18n";
import { sizeLabel } from "./attachmentTypes";
import { downloadWorkspaceFile } from "./workspaceFiles";
import { Action, colors, common, Dialog, Empty, Field, Notice } from "./ui";
import { timedRequest } from "./requestTimeout";

type Props = { api: API; id: string; close: () => void };
export type Tool = "files" | "quota" | "terminal" | "preview";
const reasons: Record<string, string> = {
  review_diff_offline: "电脑离线",
  review_diff_peer: "请切换到电脑当前连接的 Hub",
  review_diff_busy: "电脑上的工具正在使用中",
  review_diff_timeout: "工具请求超时，请刷新确认",
  review_diff_update: "请更新电脑上的 Worker 后再使用此工具",
  workspace_denied: "该会话没有项目访问权限",
  workspace_missing: "目录或文件已不可用",
  workspace_size: "文件超过预览上限（1 MB）",
  workspace_binary: "暂不支持这种文件格式",
  workspace_busy: "电脑上的工具正在使用中",
  workspace_sequence: "操作已改变，请刷新后确认",
  terminal_disabled: "终端默认关闭。请在电脑上为该项目开启终端权限。",
  terminal_closed: "终端已关闭",
  terminal_start: "无法启动终端",
  preview_closed: "网页预览已关闭",
  preview_render: "网页加载失败，请检查电脑上的 Chromium 和开发服务。",
};
function failure(e: unknown) {
  const message = errorMessage(e);
  return label(Object.hasOwn(reasons, message) ? reasons[message]! : message);
}

export function ProjectFiles({ api, id, insert, close }: Props & { insert?: (text: string) => string | undefined }) {
  const [path, folder] = useState("");
  const [term, search] = useState("");
  const [file, preview] = useState("");
  const [result, display] = useState<WorkspaceResult>();
  const [error, fail] = useState("");
  const [busy, wait] = useState(false);
  const [offset, page] = useState(0);
  const [revision, refresh] = useState(0);
  useEffect(() => {
    const request = new AbortController();
    display(undefined);
    fail("");
    wait(true);
    const timer = setTimeout(
      () => {
        timedRequest(request.signal, 30000, (signal) =>
          api.workspaceTool(
            id,
            file ? { kind: "file", path: file } : { kind: "files", path, search: term.trim(), offset },
            signal
          )
        )
          .then((value) => {
            if (!request.signal.aborted) display(value);
          })
          .catch((e) => {
            if (!request.signal.aborted) fail(failure(e));
          })
          .finally(() => {
            if (!request.signal.aborted) wait(false);
          });
      },
      term && !file ? 320 : 0
    );
    return () => {
      request.abort();
      clearTimeout(timer);
    };
  }, [api, id, path, term, file, offset, revision]);
  function go(next: string) {
    folder(next);
    page(0);
    preview("");
    search("");
  }
  function mention(name: string) {
    const problem = insert?.("@" + (name.includes(" ") ? JSON.stringify(name) : name) + " ");
    if (problem) fail(problem);
    else close();
  }
  async function download() {
    if (!result || !file) return;
    try {
      const bytes = result.content ? new Uint8Array(toByteArray(result.content)) : new TextEncoder().encode(result.text ?? "");
      await downloadWorkspaceFile(file.split("/").at(-1)!, bytes, result.media ?? "text/plain");
    } catch (e) {
      fail(failure(e));
    }
  }
  return (
    <Dialog bottom title={label("项目文件")} close={close} maxWidth={960}>
      <View style={common.row}>
        {(file || path) && (
          <Action
            dense
            label={label("返回上级")}
            onPress={() => (file ? preview("") : go(path.split("/").slice(0, -1).join("/")))}
          />
        )}
        <Text style={[common.code, { flex: 1 }]} selectable>
          /{file || path}
        </Text>
        <Action dense kind="quiet" label={label("刷新")} onPress={() => refresh((n) => n + 1)} />
      </View>
      {!file && (
        <Field
          label={label("搜索文件名")}
          autoCapitalize="none"
          autoCorrect={false}
          maxLength={100}
          value={term}
          onChangeText={(v) => {
            search(v);
            page(0);
          }}
        />
      )}
      {busy && <Text style={common.muted}>{label("正在加载…")}</Text>}
      {!!error && <Notice message={error} danger />}
      {!!result &&
        (file ? (
          <>
            <View style={common.row}>
              {insert && <Action label={label("引用到对话")} onPress={() => mention(file)} />}
              <Action kind="quiet" label={label("下载文件")} onPress={() => void download()} />
            </View>
            {result.content && result.media ? (
              <Image
                source={{ uri: "data:" + result.media + ";base64," + result.content }}
                resizeMode="contain"
                style={{ height: 360 }}
              />
            ) : (
              <Text style={common.code} selectable>
                {result.text || label("空文件")}
              </Text>
            )}
          </>
        ) : (
          <>
            {!result.entries?.length && <Empty text={label("没有可显示的文件")} />}
            {result.entries?.map((row) => (
              <View key={row.name} style={[common.row, { borderBottomWidth: 1, borderBottomColor: colors.line }]}>
                <Pressable
                  accessibilityRole="button"
                  accessibilityLabel={row.name}
                  style={{ flex: 1, paddingVertical: 12 }}
                  onPress={() => (row.directory ? go(row.name) : preview(row.name))}
                >
                  <Text style={common.label}>
                    {row.directory ? "▸ " : ""}
                    {term ? row.name : row.name.split("/").at(-1)}
                  </Text>
                  {!row.directory && <Text style={common.muted}>{sizeLabel(row.size ?? 0)}</Text>}
                </Pressable>
                {insert && (
                  <Action
                    dense
                    kind="quiet"
                    label={label("引用") + " " + row.name}
                    glyph="@"
                    onPress={() => mention(row.name)}
                  />
                )}
              </View>
            ))}
            {result.more && !result.offset && <Notice message={label("目录较大，请进入子目录继续查找。")} />}
            <View style={common.row}>
              {!!offset && <Action label={label("上一页")} onPress={() => page(Math.max(0, offset - 100))} />}
              {!!result.offset && <Action label={label("下一页")} onPress={() => page(result.offset!)} />}
            </View>
          </>
        ))}
    </Dialog>
  );
}

export function Quota({ api, id, close }: Props) {
  const [result, display] = useState<WorkspaceResult>();
  const [error, fail] = useState("");
  const [revision, refresh] = useState(0);
  useEffect(() => {
    const request = new AbortController();
    fail("");
    void api
      .workspaceTool(id, { kind: "quota" }, request.signal)
      .then(display)
      .catch((e) => {
        if (!request.signal.aborted) fail(failure(e));
      });
    return () => request.abort();
  }, [api, id, revision]);
  return (
    <Dialog title={label("额度快照")} close={close} bottom>
      {!!error && <Notice message={error} danger />}
      {!result && !error && <Text style={common.muted}>{label("正在加载…")}</Text>}
      {result && !result.windows?.length && <Notice message={label("此会话没有上报可用的额度数据。")} />}
      {!!result?.updated && (
        <Text style={common.muted}>
          {label("会话上次上报")} · {new Date(result.updated).toLocaleString(language())}
        </Text>
      )}
      {result?.windows?.map((window, index) => (
        <View style={common.card} key={index}>
          <Text style={common.label}>
            {window.minutes % 60 ? window.minutes + " min" : window.minutes / 60 + " h"} · {label("已使用")} {window.used}%
          </Text>
          <View style={{ height: 8, borderRadius: 4, backgroundColor: colors.raised }}>
            <View
              style={{
                height: 8,
                borderRadius: 4,
                width: (window.used + "%") as `${number}%`,
                backgroundColor: window.used >= 90 ? colors.amber : colors.accent,
              }}
            />
          </View>
          {!!window.reset && (
            <Text style={common.muted}>
              {label(window.reset > Date.now() ? "预计恢复" : "快照已过期")} ·{" "}
              {new Date(window.reset).toLocaleString(language())}
            </Text>
          )}
        </View>
      ))}
      <Action label={label("刷新")} onPress={() => refresh((n) => n + 1)} />
    </Dialog>
  );
}

// A terminal or browser handle never migrates across logins. Never retry an
// input on timeout. Polling reads the last acknowledged sequence before reuse.
function useRemote({ api, id }: Props, tool: "preview" | "terminal") {
  const [handle] = useState(() => randomID("view"));
  const [result, show] = useState<WorkspaceResult>();
  const [busy, wait] = useState(false);
  const [error, fail] = useState("");
  const [mobile, setMobile] = useState(true);
  const [uncertain, check] = useState(false);
  type Channel = { closed: boolean; started: boolean; active?: Promise<boolean>; writing: boolean; sequence: number };
  const channel = useRef<Channel>({ closed: true, started: false, writing: false, sequence: 0 });
  useEffect(() => {
    const stream: Channel = { closed: false, started: false, writing: false, sequence: 0 };
    channel.current = stream;
    return () => {
      stream.closed = true;
      if (!stream.started) return;
      // An open or write may already be on the Worker. Let that bounded
      // operation settle, then close the very same handle on the same Hub.
      void Promise.resolve(stream.active)
        .then(() =>
          timedRequest(new AbortController().signal, 12000, (signal) =>
            api.workspaceTool(id, { kind: tool === "preview" ? "preview-close" : "terminal-close", handle }, signal)
          )
        )
        .catch(() => {});
    };
  }, [api, id, handle, tool]);
  async function send(input: WorkspaceRequest) {
    const stream = channel.current;
    const poll = input.kind.endsWith("-poll");
    const open = input.kind.endsWith("-open");
    const background = poll && tool === "terminal";
    if (stream.closed || stream.writing || (background && stream.active)) return false;
    if (!background) {
      stream.writing = true;
      wait(true);
    }
    const previous = stream.active;
    async function perform() {
      if (previous) await previous;
      if (stream.closed) return false;
      if (open) stream.started = true;
      const action = !poll && !open;
      try {
        const response = await timedRequest(new AbortController().signal, 28000, (signal) =>
          api.workspaceTool(id, { mobile, handle, ...input, sequence: action ? stream.sequence + 1 : undefined }, signal)
        );
        if (stream.closed) return false;
        stream.sequence = response.sequence ?? 0;
        show(response);
        if (input.mobile !== undefined) setMobile(input.mobile);
        check(false);
        fail("");
        return true;
      } catch (e) {
        if (!stream.closed) {
          fail(failure(e));
          if (action) check(true);
        }
        return false;
      }
    }
    const operation = perform();
    stream.active = operation;
    try {
      return await operation;
    } finally {
      if (stream.active === operation) stream.active = undefined;
      if (!background) {
        stream.writing = false;
        if (!stream.closed) wait(false);
      }
    }
  }
  return { send, mobile, result, error, busy, uncertain };
}

function consoleText(text: string) {
  return text
    .replace(/\x1b\][^\x07]*\x07/g, "")
    .replace(/\x1b\[[\d;?]*[ -/]*[@-~]/g, "")
    .replace(/\r\n/g, "\n")
    .replace(/\r/g, "");
}
export function Terminal(props: Props & { height: number; active: boolean }) {
  const { send, result, busy, error, uncertain } = useRemote(props, "terminal");
  const [input, set] = useState("");
  const area = useRef<React.ComponentRef<typeof ScrollView>>(null);
  const disabled = busy || uncertain || !!result?.exited;
  const poll = () => void send({ kind: "terminal-poll" });
  useEffect(() => {
    if (!props.active || !result || result.exited || error || busy) return;
    const next = setTimeout(poll, 1250);
    return () => clearTimeout(next);
  }, [result, busy, error, props.active]);
  return (
    <Dialog title={label("独立终端")} close={props.close} bottom maxWidth={980}>
      {!!error && <Notice message={error} danger />}
      {!result ? (
        <>
          <Notice danger message={label("将以电脑当前用户身份启动新 Shell，可访问项目外的资源。仅在信任此设备时开启。")} />
          <Text style={common.muted}>{label("关闭面板会请求结束终端。十分钟未输入会自动结束。")}</Text>
          <Action label={label("启动独立终端")} disabled={busy} onPress={() => void send({ kind: "terminal-open" })} />
        </>
      ) : (
        <>
          <ScrollView
            ref={area}
            nestedScrollEnabled
            style={{ height: Math.min(320, 0.4 * props.height), backgroundColor: "#11231e", borderRadius: 10 }}
            onContentSizeChange={() => area.current?.scrollToEnd({ animated: false })}
          >
            <Text selectable style={[common.code, { color: "#e8fff4", padding: 10 }]}>
              {consoleText(result.text ?? "")}
            </Text>
          </ScrollView>
          {result.exited ? (
            <Notice message={label("终端已关闭")} />
          ) : (
            <>
              <View style={common.row}>
                {[
                  ["Esc", "\x1b"],
                  ["Tab", "\t"],
                  ["Ctrl+C", "\x03"],
                  ["↑", "\x1b[A"],
                  ["↓", "\x1b[B"],
                  ["↵", "\r"],
                ].map(([key, value]) => (
                  <Action
                    key={key}
                    dense
                    label={key!}
                    disabled={disabled}
                    onPress={() => void send({ kind: "terminal-input", input: value })}
                  />
                ))}
                <Action dense label={label("刷新")} onPress={poll} />
              </View>
              <Field
                label={label("终端输入")}
                secureTextEntry={false}
                autoCorrect={false}
                autoCapitalize="none"
                value={input}
                editable={!disabled}
                maxLength={520}
                onChangeText={set}
              />
              <View style={common.row}>
                <Action
                  label={label("仅输入")}
                  disabled={!input || disabled}
                  onPress={() =>
                    void send({ kind: "terminal-input", input }).then((ok) => {
                      if (ok) set("");
                    })
                  }
                />
                <Action
                  label={label("输入并回车")}
                  disabled={!input || disabled}
                  onPress={() =>
                    void send({ kind: "terminal-input", input: input + "\r" }).then((ok) => {
                      if (ok) set("");
                    })
                  }
                />
              </View>
            </>
          )}
        </>
      )}
    </Dialog>
  );
}

export function BrowserPreview(props: Props & { annotate?: (uri: string) => void }) {
  const { api, id, close } = props;
  const { send, result, busy, error, mobile, uncertain } = useRemote(props, "preview");
  const [sources, list] = useState<string[]>();
  const [problem, fail] = useState("");
  const [text, type] = useState("");
  const [size, measure] = useState(0);
  const screen = useWindowDimensions();
  const width = mobile ? 390 : 1280,
    height = mobile ? 844 : 800;
  const scale = Math.min(size / width, (screen.height * 0.55) / height);
  const uri = result?.content ? "data:image/jpeg;base64," + result.content : "";
  useEffect(() => {
    const controller = new AbortController();
    void api
      .workspaceTool(id, { kind: "sources" }, controller.signal)
      .then((res) => list(res.sources ?? []))
      .catch((e) => {
        if (!controller.signal.aborted) fail(failure(e));
      });
    return () => controller.abort();
  }, [api, id]);
  return (
    <Dialog title={label("网页预览")} close={close} maxWidth={1120} bottom>
      {!!(problem || error) && <Notice danger message={problem || error} />}
      {!result && (
        <>
          <Notice message={label("仅打开电脑通过 report-share 授权的本地页面。独立浏览器仅发起该目录内的 GET 请求。")} />
          {sources?.map((url) => (
            <Action key={url} label={url} disabled={busy} onPress={() => void send({ kind: "preview-open", url })} />
          ))}
          {sources && !sources.length && <Empty text={label("这台电脑尚未共享开发服务。")} />}
        </>
      )}
      {busy && <Text style={common.muted}>{label("正在加载…")}</Text>}
      {result?.exited && <Notice message={label("网页预览已关闭")} />}
      {!!uri && (
        <>
          <View style={common.row}>
            <Action
              dense
              disabled={busy}
              selected={mobile}
              label={label("手机版")}
              onPress={() => void send({ kind: "preview-poll", mobile: true })}
            />
            <Action
              dense
              disabled={busy}
              selected={!mobile}
              label={label("电脑版")}
              onPress={() => void send({ kind: "preview-poll", mobile: false })}
            />
            <Action dense label={label("刷新画面")} disabled={busy} onPress={() => void send({ kind: "preview-poll" })} />
            <Action
              dense
              label={label("重新打开首页")}
              disabled={busy || uncertain}
              onPress={() => void send({ kind: "preview-reload" })}
            />
          </View>
          <View style={{ alignItems: "center" }} onLayout={(e) => measure(e.nativeEvent.layout.width)}>
            {scale > 0 && (
              <Pressable
                accessibilityRole="button"
                accessibilityLabel={label("操作预览页面")}
                disabled={busy || uncertain}
                onPress={(e) => {
                  const point = pressPoint(e, scale, width, height);
                  if (point) void send({ kind: "preview-click", x: Math.floor(point.x), y: Math.floor(point.y) });
                }}
              >
                <Image pointerEvents="none" source={{ uri }} style={{ width: width * scale, height: height * scale }} />
              </Pressable>
            )}
          </View>
          <View style={common.row}>
            {[-480, 480].map((y) => (
              <Action
                dense
                key={y}
                label={label(y < 0 ? "向上滚动" : "向下滚动")}
                disabled={busy || uncertain}
                onPress={() => void send({ kind: "preview-scroll", y })}
              />
            ))}
            {props.annotate && <Action dense label={label("截图反馈")} onPress={() => props.annotate?.(uri)} />}
          </View>
          <Field label={label("向已聚焦的输入框填入文字")} value={text} onChangeText={type} maxLength={500} />
          <Action
            label={label("填入文字")}
            disabled={!text || busy || uncertain}
            onPress={() =>
              void send({ kind: "preview-input", input: text }).then((ok) => {
                if (ok) type("");
              })
            }
          />
        </>
      )}
    </Dialog>
  );
}
