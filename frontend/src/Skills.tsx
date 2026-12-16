import React, { useEffect, useState } from "react";
import { Text, View } from "react-native";
import { type API, type Device, type SkillPage, errorMessage } from "./api";
import { common, Action, Field, Dialog, Notice, Chip } from "./ui";

export default function Skills({ api, devices }: { api: API; devices: Device[] }) {
  const [page, setPage] = useState<SkillPage>();
  const [revision, select] = useState(0);
  const [reload, refresh] = useState(0);
  const [error, setError] = useState("");
  const [busy, wait] = useState(false);
  const [panel, open] = useState("同步目录");
  const [editing, edit] = useState<{ id: string; previous: string }>();
  const [folder, setFolder] = useState("Shared");
  const [group, expand] = useState("");
  const [file, preview] = useState<{ path: string; text: string }>();
  const [confirm, ask] = useState(false);
  const [search, filter] = useState("");
  useEffect(() => {
    const abort = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    async function load() {
      try {
        const result = await api.skills(revision, abort.signal);
        if (!abort.signal.aborted) {
          setPage(result);
          setError("");
        }
      } catch (e) {
        if (!abort.signal.aborted) setError(errorMessage(e));
      }
      if (!abort.signal.aborted) timer = setTimeout(load, 5000);
    }
    void load();
    return () => {
      abort.abort();
      clearTimeout(timer);
    };
  }, [api, revision, reload]);
  const latest = page?.versions[0]?.Revision ?? 0;
  const selected = revision || latest;
  const version = page?.versions.find((v) => v.Revision === selected);
  const name = (id: string) => devices.find((d) => d.id === id)?.name ?? (id === "restore" ? "历史恢复" : "其他电脑");
  function view(r: number) {
    select(r);
    setPage(undefined);
    open("技能库");
    expand("");
    filter("");
  }
  async function run(Action: string, Device = "") {
    wait(true);
    ask(false);
    try {
      await api.manageSkills({ Action, Device, Folder: folder.trim(), Previous: editing?.previous ?? "", Revision: revision, Base: latest });
      edit(undefined);
      if (Action === "restore") view(0);
      refresh((x) => x + 1);
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      wait(false);
    }
  }
  async function read(path: string) {
    wait(true);
    try {
      preview({ path, text: await api.skillFile(selected, path) });
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      wait(false);
    }
  }
  const groups = new Map<string, string[]>();
  for (const path of Object.keys(page?.files ?? {}).sort()) {
    if (!path.toLowerCase().includes(search.trim().toLowerCase())) continue;
    const key = path.includes("/") ? path.split("/")[0]! : "根目录";
    if (!groups.has(key)) groups.set(key, []);
    groups.get(key)!.push(path);
  }
  return (
    <View style={common.block}>
      <View style={common.row}>
        <Chip>跨空间共享 · v{latest}</Chip>
        <Action compact label="刷新" onPress={() => refresh((x) => x + 1)} />
      </View>
      <View style={common.row}>
        {["同步目录", "技能库", "历史版本"].map((x) => (
          <Action key={x} compact label={x} selected={panel === x} onPress={() => open(x)} />
        ))}
      </View>
      {!!error && <Notice danger message={error} />}
      {!page && !error && <Text style={common.muted}>正在读取技能…</Text>}
      {page && panel === "同步目录" && (
        <>
          <Text style={common.muted}>开启后，增删和修改会同步到所有已启用的电脑。暂停会保留本机文件。</Text>
          {!devices.length && <Text style={common.muted}>请先在「设备」中接入电脑。</Text>}
          {devices
            .filter((d) => !d.revoked)
            .map((d) => {
              const r = page.reports[d.id];
              const live = r && page.now - r.Seen < 30000;
              const disabled = busy || !live || !!r?.Command.ID;
              const expanded = editing?.id === d.id;
              const changed = expanded && editing.previous !== r?.Directory;
              const windows = d.platform === "windows";
              const base = r?.BaseDir || (windows ? "%USERPROFILE%\\AgentTetherSkills" : "~/AgentTetherSkills");
              const valid = /^[^./\\:*?"<>|\s]+$/u.test(folder.trim()) && new TextEncoder().encode(folder.trim()).length <= 64;
              return (
                <View key={d.id} style={common.card}>
                  <View style={common.row}>
                    <Text style={common.label}>{d.name}</Text>
                    <Chip>
                      {!live
                        ? d.online
                          ? "等待 Worker 上报"
                          : d.peerOnline
                            ? "连接另一台 Hub"
                            : "离线"
                        : r.Command.ID
                          ? "等待执行"
                          : r.Error
                            ? "同步异常"
                            : r.Paused
                              ? "已暂停"
                              : !r.Directory
                                ? "未设置"
                                : r.Revision === latest
                                  ? "已同步"
                                  : "同步中"}
                    </Chip>
                  </View>
                  <Text selectable style={common.text}>{r?.Directory || (live ? "尚未设置同步目录" : "暂无目录信息")}</Text>
                  {r && <Text style={common.muted}>v{r.Revision} · {new Date(r.Seen).toLocaleString()}</Text>}
                  {!!r?.Error && <Notice danger message={r.Error} />}
                  {!!r?.Conflicts && (
                    <Text style={common.text}>有 {r.Conflicts} 份冲突副本，请在电脑的 skill-sync 目录核对。</Text>
                  )}
                  <View style={common.row}>
                    <Action compact label={expanded ? "取消" : r?.Directory ? "更改目录" : "设置目录"}
                      onPress={() => {
                        setFolder(r?.Directory ? "" : "Shared");
                        edit(expanded ? undefined : { id: d.id, previous: r?.Directory ?? "" });
                      }} />
                    {live && !!r.Directory && !expanded && <>
                      <Action compact disabled={disabled} label={r.Paused ? "开启同步" : "暂停同步"}
                        onPress={() => run(r.Paused ? "resume" : "pause", d.id)} />
                      <Action compact disabled={disabled || r.Paused} label="立即同步" onPress={() => run("sync", d.id)} />
                    </>}
                  </View>
                  {expanded && <>
                    {!live ? <Text style={common.muted}>电脑上线并上报状态后可设置新目录。</Text>
                      : changed ? <Notice message="当前目录已变化，请重新打开目录设置。" />
                      : r.Directory && !r.BaseDir ? <Notice message="请更新这台电脑的 Worker 后再远程更改目录。" />
                      : <>
                        <Field label="新文件夹名称" value={folder} placeholder="例如 Shared" autoCapitalize="none" autoCorrect={false} onChangeText={setFolder} />
                        <Text selectable style={common.muted}>{base}{windows ? "\\" : "/"}{valid ? folder.trim() : ""}</Text>
                        {!!folder && !valid && <Notice danger message="请填写简短的文件夹名，不含空格、点或路径分隔符。" />}
                        {!!r.Directory && <Text style={common.muted}>旧目录和文件会保留，之后只同步新目录。{r.Paused ? "同步将保持暂停。" : "新目录将从技能库下载文件。"}</Text>}
                        <Action disabled={disabled || !valid} label={r.Directory ? "创建并切换目录" : "创建目录并开启同步"}
                          onPress={() => run(r.Directory ? "relocate" : "setup", d.id)} />
                      </>}
                    <Text style={common.label}>使用已有目录或其他位置</Text>
                    <Text style={common.muted}>在这台电脑上把下方路径换成实际目录后执行。目录内的文件将加入共享库。</Text>
                    <Text selectable style={common.text}>{windows
                      ? '& "$env:APPDATA\\AgentTether\\bin\\agenttether-worker.exe" skills-sync -path "D:\\Skills"'
                      : d.platform === "darwin"
                        ? '"$HOME/Library/Application Support/AgentTether/bin/agenttether-worker" skills-sync -path "$HOME/Skills"'
                        : 'agenttether-worker skills-sync -path "$HOME/Skills"'}</Text>
                  </>}
                </View>
              );
            })}
        </>
      )}
      {page &&
        panel === "历史版本" &&
        page.versions.map((v) => (
          <View key={v.Revision} style={common.card}>
            <Text style={common.label}>
              v{v.Revision} · {name(v.Device)}
            </Text>
            <Text style={common.muted}>{new Date(v.Time).toLocaleString()}</Text>
            <Action compact label="查看版本" onPress={() => view(v.Revision)} />
          </View>
        ))}
      {page && panel === "技能库" && (
        <>
          {version && (
            <Text style={common.muted}>
              v{selected} · {name(version.Device)} · {new Date(version.Time).toLocaleString()}
            </Text>
          )}
          {!!revision && (
            <View style={common.row}>
              <Action label="返回最新版" onPress={() => view(0)} />
              {revision < latest &&
                (page.primary ? (
                  <Action label="恢复此版本" onPress={() => ask(true)} />
                ) : (
                  <Text style={common.muted}>请到主 Hub 恢复版本</Text>
                ))}
            </View>
          )}
          <Field label="搜索技能或文件" value={search} onChangeText={filter} />
          {!groups.size && (
            <Text style={common.muted}>{search ? "没有匹配的文件" : "暂无技能，请先配置同步目录"}</Text>
          )}
          {Array.from(groups, ([key, paths]) => (
            <View key={key} style={common.card}>
              <View style={common.row}>
                <Text style={common.label}>{key}</Text>
                <Chip>{paths.length} 个文件</Chip>
                {paths.includes(key + "/SKILL.md") && (
                  <Action compact disabled={busy} label="查看说明" onPress={() => read(key + "/SKILL.md")} />
                )}
                <Action
                  compact
                  label={key === group ? "收起" : "查看文件"}
                  onPress={() => expand(group === key ? "" : key)}
                />
              </View>
              {group === key &&
                paths.map((path) => (
                  <Action key={path} kind="quiet" disabled={busy} label={path} onPress={() => read(path)} />
                ))}
            </View>
          ))}
        </>
      )}
      {file && (
        <Dialog title={file.path} close={() => preview(undefined)}>
          <Text selectable style={common.code}>
            {file.text || "空文件"}
          </Text>
        </Dialog>
      )}
      {confirm && (
        <Dialog title={"恢复整个技能库到 v" + revision} close={() => ask(false)}>
          <Text style={common.text}>将创建一个新版本并同步到所有已开启的电脑。此版本之后新增的文件也会被移除。</Text>
          <Action label="确认恢复整个技能库" onPress={() => run("restore")} />
        </Dialog>
      )}
    </View>
  );
}
