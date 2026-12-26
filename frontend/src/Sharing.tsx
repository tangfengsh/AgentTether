import React, { useEffect, useState } from "react";
import { Platform, Pressable, ScrollView, StyleSheet, Text, View } from "react-native";
import QRCode from "react-native-qrcode-svg";
import {
  APIError,
  errorMessage,
  randomID,
  type API,
  type Profile,
  type LinkCode,
  type Member,
  type SharedHome,
  type ShareInfo,
  type TimelineEvent,
} from "./api";
import { pairURL, webPairURL } from "./links";
import { label } from "./i18n";
import {
  copyText,
  notificationRegistration,
  supportedProvider,
  readNotificationPreference,
  saveNotificationPreference,
} from "./platform";
import { Action, colors, common, Dialog, Field, Notice } from "./ui";

const blank: Member = {
  ID: "",
  Name: "",
  Author: "",
  Email: "",
  Revision: "",
  Deadline: 0,
  Until: 0,
  Disabled: false,
  Grant: {
    All: false,
    AllProjects: true,
    Devices: [],
    Projects: [],
    Skills: [],
    AllSkills: false,
    Git: "local",
    Rights: ["codex", "claude-code", "create", "reply", "approve"],
  },
};
const rights: [string, string][] = [
  ["create", "创建任务"],
  ["useBot", "使用 Bot"],
  ["orchestrate", "编排任务"],
  ["codex", "Codex"],
  ["claude-code", "Claude Code"],
  ["reply", "追加指令与停止"],
  ["approve", "审批自己的任务"],
  ["others", "查看其他成员任务"],
  ["replyOthers", "操作其他成员任务"],
  ["approveOthers", "审批其他成员任务"],
  ["viewLocal", "查看电脑本机任务"],
  ["operateLocal", "操作电脑本机任务"],
  ["approveLocal", "审批电脑本机任务"],
  ["pull", "获取远端代码"],
  ["commit", "提交到任务分支"],
  ["push", "推送任务分支"],
  ["pr", "创建 GitHub PR"],
  ["reuseAgent", "复用本机 Agent"],
  ["hubSkills", "使用已分配的 Hub Skills"],
  ["privateSkills", "加载个人 Skills"],
];
function toggle(list: string[], v: string) {
  return list.includes(v) ? list.filter((x) => x !== v) : [...list, v];
}

function PermissionOption({ title, checked, restrict, onPress }: {
  title: string;
  checked: boolean;
  restrict?: boolean;
  onPress: () => void;
}) {
  const color = restrict ? colors.danger : colors.accent;
  const name = restrict ? label("禁用 {permission}", { permission: label(title) }) : label(title);
  return (
    <Pressable
      accessibilityRole="checkbox"
      accessibilityLabel={name}
      accessibilityState={{ checked }}
      aria-checked={checked}
      onPress={onPress}
      style={({ pressed }) => [
        permissions.option,
        checked && { borderColor: color, backgroundColor: restrict ? colors.redWash : colors.greenWash },
        pressed && { opacity: 0.78 },
      ]}
    >
      <View style={[permissions.box, checked && { backgroundColor: color, borderColor: color }]}>
        {checked && <Text accessible={false} style={permissions.tick}>✓</Text>}
      </View>
      <Text textBreakStrategy="balanced" style={[common.label, permissions.name]}>{name}</Text>
    </Pressable>
  );
}

const permissions = StyleSheet.create({
  grid: { flexDirection: "row", flexWrap: "wrap", gap: 8 },
  option: {
    flexBasis: 148, flexGrow: 1, flexShrink: 1, minHeight: 44, flexDirection: "row", alignItems: "center",
    gap: 6, paddingHorizontal: 8, paddingVertical: 8, borderRadius: 10, borderWidth: 1, borderColor: colors.line,
  },
  box: {
    width: 18, height: 18, borderWidth: 1, borderColor: colors.subtle, borderRadius: 5,
    alignItems: "center", justifyContent: "center",
  },
  tick: { color: colors.ink, fontWeight: "700", fontSize: 14, lineHeight: 16 },
  name: { flex: 1, lineHeight: 20, ...(Platform.OS === "web" && { textWrap: "balance" }) },
});

export function Sharing({ api, close }: { api: API; close: () => void }) {
  const [data, setData] = useState<ShareInfo>();
  const [m, set] = useState<Member>();
  const [invite, setInvite] = useState<LinkCode & { recipient: string }>();
  const [busy, wait] = useState(false);
  const [error, fail] = useState("");
  const [remove, confirm] = useState("");
  const [copied, copy] = useState(false);
  const [skills, editSkills] = useState("");
  const [advanced, details] = useState("");
  const [days, editDays] = useState("");
  useEffect(() => {
    void api
      .sharing()
      .then(setData)
      .catch((e) => fail(errorMessage(e)));
  }, [api]);
  function edit(user: Member) {
    details("");
    set(user);
    confirm("");
    editSkills(user.Grant.Skills.join(", "));
    editDays("");
    fail("");
  }
  async function run(action: string, user: Member) {
    if (busy) return;
    wait(true);
    fail("");
    try {
      const result = await api.manageMember(action, user);
      set(undefined);
      confirm("");
      copy(false);
      if (result.code) setInvite({ ...result, recipient: user.Name });
      setData(await api.sharing());
    } catch (e) {
      fail(errorMessage(e));
    } finally {
      wait(false);
    }
  }
  const g = m?.Grant;
  function grant(change: Partial<Member["Grant"]>) {
    if (m) set({ ...m, Grant: { ...m.Grant, ...change } });
  }
  const devices = data?.devices.filter((d) => !d.revoked) ?? [];
  const done = () => {
    if (m) set(undefined);
    else if (invite) setInvite(undefined);
    else close();
    fail("");
  };
  return (
    <Dialog title={invite ? "邀请已生成" : m ? (m.ID ? "编辑授权" : "邀请成员") : "共享与用户管理"} close={done}>
      {!!error && <Notice danger message={error} />}
      {invite ? (
        <View style={common.block}>
          <Text style={common.label}>{label("配对用户")} · {invite.recipient}</Text>
          <Notice message="邀请仅可使用一次，10 分钟内有效。请通过私密渠道发送。" />
          <View style={{ alignSelf: "center", padding: 12, backgroundColor: "white" }}>
            <QRCode value={webPairURL(invite)} size={180} />
          </View>
          <Text selectable style={common.code}>
            {webPairURL(invite)}
          </Text>
          <View style={common.row}>
            {(
              [
                ["复制网页链接", webPairURL(invite)],
                ["复制 App 链接", pairURL(invite)],
              ] as const
            ).map(([title, url]) => (
              <Action
                key={title}
                label={title}
                onPress={() =>
                  void copyText(url)
                    .then(() => copy(true))
                    .catch((e) => fail(errorMessage(e)))
                }
              />
            ))}
          </View>
          {copied && <Notice message="已复制" />}
          <Action label="完成" onPress={done} />
        </View>
      ) : m && g ? (
        <View style={common.block}>
          <Field label="成员名称" value={m.Name} onChangeText={(Name) => set({ ...m, Name })} />
          <Field label="确认 Git 提交姓名" value={m.Author} onChangeText={(Author) => set({ ...m, Author })} />
          <Field
            label="确认 Git 提交邮箱"
            autoCapitalize="none"
            value={m.Email}
            onChangeText={(Email) => set({ ...m, Email })}
          />
          <Field
            label={m.Until ? "授权天数（留空保留原期限，0 为长期）" : "授权天数（默认长期）"}
            keyboardType="numeric"
            value={days}
            onChangeText={editDays}
          />
          <Text style={common.label}>共享范围</Text>
          <View style={common.row}>
            <Action label="整个 Hub（含新增设备）" selected={g.All} onPress={() => grant({ All: true })} />
            <Action label="指定 Worker" selected={!g.All} onPress={() => grant({ All: false })} />
          </View>
          {!g.All &&
            devices.map((d) => (
              <Action
                key={d.id}
                label={d.name}
                selected={g.Devices.includes(d.id)}
                onPress={() => grant({ Devices: toggle(g.Devices, d.id) })}
              />
            ))}
          <Action label="所有已登记项目" selected={g.AllProjects} onPress={() => grant({ AllProjects: !g.AllProjects })} />
          {!g.AllProjects &&
            devices
              .filter((d) => g.All || g.Devices.includes(d.id))
              .map((d) => (
                <View style={common.row} key={d.id}>
                  {d.projects
                    .filter((p) => !p.observeOnly && !p.id.startsWith("_"))
                    .map((p) => {
                      const key = d.id + "/" + p.id;
                      return (
                        <Action
                          key={key}
                          label={d.name + " / " + p.name}
                          selected={g.Projects.includes(key)}
                          onPress={() => grant({ Projects: toggle(g.Projects, key) })}
                        />
                      );
                    })}
                </View>
              ))}
          <Text style={common.label}>成员权限</Text>
          <View style={permissions.grid}>
            {rights.map(([k, title]) => (
              <PermissionOption
                key={k}
                title={title}
                checked={g.Rights.includes(k)}
                onPress={() => {
                  let next = toggle(g.Rights, k);
                  if (k === "viewLocal" && !next.includes(k))
                    next = next.filter(right => right !== "operateLocal" && right !== "approveLocal");
                  if ((k === "operateLocal" || k === "approveLocal") && next.includes(k) && !next.includes("viewLocal"))
                    next.push("viewLocal");
                  grant({ Rights: next });
                }}
              />
            ))}
          </View>
          <Notice message="本机任务包含授权电脑上的历史和新增会话。操作或审批会同时开启查看。只选指定项目时，不显示未关联项目的会话。" />
          {g.Rights.includes("operateLocal") && <Notice message="该成员可以在电脑原有会话中追加指令和停止任务，操作会直接影响本机工作目录。" />}
          <Text style={common.label}>Git 认证</Text>
          <View style={common.row}>
            {(
              [
                ["local", "本机授权"],
                ["choice", "成员可选"],
                ["personal", "仅个人"],
              ] as const
            ).map(([k, title]) => (
              <Action key={k} label={title} selected={g.Git === k} onPress={() => grant({ Git: k })} />
            ))}
          </View>
          <Notice message="仅邀请可信成员。成员任务使用独立代码副本，仍以 Worker 的系统账号运行。本机推送使用设备账号。更改授权将停止该成员的未完成任务。" />
          {(g.Rights.includes("useBot") || g.Rights.includes("orchestrate")) &&
            <Text style={common.muted}>{label("「使用 Bot」允许手选或匹配 Bot。同时授权「编排任务」后，电脑上的 Agent 才能把子任务交给其他 Bot。")}</Text>}
          {g.Rights.includes("reuseAgent") && (
            <Notice message={label("普通任务和 Bot 可使用本机已登录的 Codex，并消耗该账号额度。登录文件留在电脑上。也可复用 Codex API 密钥或 Claude Code 的服务配置。")} />
          )}
          <Action label="所有本机 Skills" selected={g.AllSkills} onPress={() => grant({ AllSkills: !g.AllSkills })} />
          {!g.AllSkills && (
            <Field label="允许的本机 Skill 名称（逗号分隔，留空禁用）" value={skills} onChangeText={editSkills} />
          )}
          <Text style={common.label}>按 Worker 限制权限</Text>
          {devices
            .filter((d) => g.All || g.Devices.includes(d.id))
            .map((d) => {
              const blocked = g.Blocked?.[d.id] ?? [];
              const options = rights.filter(([key]) => g.Rights.includes(key));
              for (const key of g.Rights) {
                if (!options.some(([id]) => id === key)) options.push([key, key]);
              }
              options.push(["localGit", "本机远端 Git"], ["localSkills", "本机 Skills"]);
              return (
                <View key={d.id} style={common.block}>
                  <Action
                    label={d.name + " · " + (blocked.length ? "禁用 " + blocked.length + " 项" : "继承成员权限")}
                    selected={advanced === d.id}
                    onPress={() => details(advanced === d.id ? "" : d.id)}
                  />
                  {advanced === d.id && (
                    <View style={permissions.grid}>
                      {options.map(([k, title]) => (
                        <PermissionOption
                          key={k}
                          restrict
                          title={title}
                          checked={blocked.includes(k)}
                          onPress={() => grant({ Blocked: { ...g.Blocked, [d.id]: toggle(blocked, k) } })}
                        />
                      ))}
                    </View>
                  )}
                </View>
              );
            })}
          <Action
            kind="primary"
            label={m.ID ? "保存授权" : "生成邀请"}
            disabled={busy || (!g.All && !g.Devices.length) || !/^\d{0,4}$/.test(days)}
            onPress={() =>
              void run(m.ID ? "edit" : "invite", {
                ...m,
                Until: days === "" ? m.Until : Number(days) ? Date.now() + Number(days) * 86400000 : 0,
                Grant: {
                  ...g,
                  Skills: skills
                    .split(/[,，]/)
                    .map((v) => v.trim())
                    .filter(Boolean),
                },
              })
            }
          />
        </View>
      ) : data ? (
        <View style={common.block}>
          <View style={common.row}>
            <Action
              kind="primary"
              label="共享 Hub"
              onPress={() => edit({ ...blank, Grant: { ...blank.Grant, All: true } })}
            />
            <Action label="共享 Worker" onPress={() => edit(blank)} />
          </View>
          {data.members.map((u) => (
            <View style={common.card} key={u.ID}>
              <Text style={common.label}>
                {u.Name} ·{" "}
                {u.Disabled
                  ? "已停用"
                  : u.Until && u.Until < Date.now()
                    ? "已到期"
                    : u.Grant.All
                      ? "整个 Hub"
                      : u.Grant.Devices.length + " 台 Worker"}
              </Text>
              <Text style={common.muted}>
                {u.Author} · {u.Email}
                {u.Deadline > Date.now() ? " · 邀请待使用" : ""}
              </Text>
              <View style={common.row}>
                <Action compact label="编辑授权" onPress={() => edit(u)} />
                <Action compact label="再次邀请" disabled={busy || u.Disabled || (u.Until > 0 && u.Until <= Date.now())} onPress={() => void run("reinvite", u)} />
                <Action
                  compact
                  label={u.Disabled ? "恢复" : "停用"}
                  disabled={busy}
                  onPress={() => void run("edit", { ...u, Disabled: !u.Disabled })}
                />
                <Action
                  compact
                  kind="danger"
                  label={remove === u.ID ? "确认移除" : "移除"}
                  disabled={busy}
                  onPress={() => (remove === u.ID ? void run("remove", u) : confirm(u.ID))}
                />
              </View>
            </View>
          ))}
          <Text style={common.section}>最近操作</Text>
          {data.audit.map((a, i) => (
            <Text key={i} selectable style={common.muted}>
              {new Date(a.Stamp).toLocaleString()} ·{" "}
              {data.members.find((u) => u.ID === a.Actor)?.Name ?? (a.Actor.startsWith("u-") ? "已移除成员" : "所有者")} ·{" "}
              {a.Action} · {data.members.find((u) => u.ID === a.Target)?.Name ?? a.Target}
            </Text>
          ))}
        </View>
      ) : null}
    </Dialog>
  );
}

function dispatchRights(m: Member | undefined, device: string) {
  const blocked = m?.Grant.Blocked?.[device] ?? [];
  const localDisabled = blocked.includes("localGit");
  const git = localDisabled && m?.Grant.Git === "choice" ? "personal" : m?.Grant.Git;
  const rights = (m?.Grant.Rights ?? []).filter(
    (k) => !blocked.includes(k) && !(localDisabled && git === "local" && ["push", "pull", "pr"].includes(k)),
  );
  return { rights, git, blocked, localDisabled };
}

export function useMemberDispatch(m: Member | undefined, device: string, busy: boolean) {
  const [options, optionsSet] = useState<string[]>([]);
  const { rights, git, blocked, localDisabled } = dispatchRights(m, device);
  function chooseOption(k: string) {
    let selected = toggle(options, k);
    if (selected.includes(k)) {
      if (k === "pr" && !selected.includes("push")) selected.push("push");
      if (selected.includes("push") && !selected.includes("commit")) selected.push("commit");
    } else {
      if (k === "commit") selected = selected.filter((x) => x !== "push" && x !== "pr");
      if (k === "push") selected = selected.filter((x) => x !== "pr");
    }
    optionsSet(selected);
  }
  const payload = {
    Commit: options.includes("commit"),
    Push: options.includes("push"),
    Pull: options.includes("pull"),
    PR: options.includes("pr"),
    PersonalGit: git === "personal" || (git === "choice" && options.includes("personal")),
  };
  const controls = m && <>
    <View style={common.row}>
      {rights
        .filter((k) => ["pull", "commit", "push", "pr"].includes(k))
        .map((k) => (
          <Action
            key={k}
            label={rightsNames(k)}
            selected={options.includes(k)}
            disabled={busy ||
              (k === "pr" && !rights.includes("push")) ||
              (["push", "pr"].includes(k) && !rights.includes("commit"))
            }
            onPress={() => chooseOption(k)}
          />
        ))}
      {git === "choice" && (
        <Action
          label="使用个人 Git 授权" disabled={busy}
          selected={options.includes("personal")}
          onPress={() => optionsSet(toggle(options, "personal"))}
        />
      )}
    </View>
    <Text style={common.muted}>
      {git === "personal" ? "仅个人 Git" : localDisabled ? "禁用本机远端 Git" : "本机 Git 可用"} · 本机
      Skills ·{" "}
      {blocked.includes("localSkills")
        ? "无"
        : m.Grant.AllSkills
          ? "全部"
          : m.Grant.Skills.join(", ") || "无"}
    </Text>
  </>;
  return { rights, git, localDisabled, reset: () => optionsSet([]), controls, payload };
}

export function MemberDashboard({
  profile,
  api,
  logout,
  expire,
  initial,
  mode,
}: {
  mode?: "settings";
  profile: Profile;
  api: API;
  logout: () => Promise<void>;
  expire: () => void;
  initial?: string;
}) {
  const [subscribed, setSubscribed] = useState(false);
  const provider = supportedProvider(profile);
  useEffect(() => {
    void readNotificationPreference(profile.replyScope)
      .then(setSubscribed)
      .catch(() => {});
  }, [profile.replyScope]);
  useEffect(() => {
    if (initial) select(initial);
  }, [initial]);
  async function notifications() {
    if (!provider || busy) return;
    wait(true);
    try {
      if (subscribed) await api.removePush(provider);
      else await api.register(await notificationRegistration(profile));
      await saveNotificationPreference(!subscribed, profile.replyScope);
      setSubscribed(!subscribed);
    } catch (e) {
      fail(errorMessage(e));
    } finally {
      wait(false);
    }
  }
  const [home, load] = useState<SharedHome>();
  const [id, select] = useState(initial ?? "");
  const [events, show] = useState<(TimelineEvent & { canApprove?: boolean })[]>([]);
  const [error, fail] = useState("");
  const [busy, wait] = useState(false);
  const [device, choose] = useState("");
  const [project, pick] = useState("");
  const [agent, setAgent] = useState("");
  const [prompt, compose] = useState("");
  const [remote, setRemote] = useState("");
  const [token, setToken] = useState("");
  const [skill, setSkill] = useState("");
  const [body, write] = useState("");
  const [refresh, bump] = useState(0);
  useEffect(() => {
    let active = true,
      timer: ReturnType<typeof setTimeout>;
    async function read() {
      try {
        const v = await api.memberHome();
        if (!active) return;
        load(v);
        if (id) {
          const next = await api.memberEvents(id);
          if (active) show(next);
        }
      } catch (e) {
        if (active) {
          show([]);
          load(undefined);
          if (id && e instanceof APIError && e.status === 403) select("");
          if (e instanceof APIError && e.status === 401) expire();
          else fail(errorMessage(e));
        }
      } finally {
        if (active) timer = setTimeout(read, 4000);
      }
    }
    show([]);
    void read();
    return () => {
      active = false;
      clearTimeout(timer);
    };
  }, [api, id, refresh, expire]);
  const m = home?.member;
  const d = home?.devices.find((d) => d.id === device);
  const t = home?.tasks.find((t) => t.id === id);
  const { rights, git, localDisabled, reset, controls, payload } = useMemberDispatch(m, t?.deviceId ?? device, busy);
  async function send(action: object) {
    if (busy) return;
    wait(true);
    fail("");
    try {
      const result = await api.memberAction(action);
      if (result?.id) select(result.id);
      compose("");
      bump((n) => n + 1);
    } catch (e) {
      fail(errorMessage(e));
    } finally {
      wait(false);
    }
  }
  function control(kind: string, extra: object = {}) {
    return send({ Action: "control", ID: id, Control: { id: randomID("ctl"), kind, ...extra } });
  }
  const permitted = (k: string) => rights.includes(k + (t?.Creator === m?.ID ? "" : "Others"));
  return (
    <ScrollView
      keyboardShouldPersistTaps="handled"
      contentContainerStyle={{ padding: 16, gap: 14, maxWidth: 820, width: "100%", alignSelf: "center" }}
    >
      {!!error && <Notice danger message={error} />}
      {m && home && (
        <>
          <View style={common.row}>
            <Text style={common.section}>
              {m.Name} · {home.devices.length} 台授权设备
            </Text>
            {!mode && provider && (
              <Action
                compact
                label={subscribed ? "关闭任务通知" : "开启任务通知"}
                disabled={busy}
                onPress={() => void notifications()}
              />
            )}
            {!mode && <Action compact label="退出登录" onPress={() => void logout().catch((e) => fail(errorMessage(e)))} />}
          </View>
          <Text selectable style={common.muted}>
            Git · {m.Author} &lt;{m.Email}&gt; ·{" "}
            {git === "personal" ? "个人认证" : localDisabled ? "仅本地操作" : "默认本机认证"}
          </Text>
          {mode && <Text style={common.muted}>Hub 所有者可查看这里的全部会话。归档只影响你的列表。</Text>}
          {mode === "settings" && <View style={common.card}>
            <Text style={common.label}>{label("派活权限")}</Text>
            {home.devices.map(item => {
              const { rights } = dispatchRights(m, item.id);
              const status = (key: string) => label(rights.includes("create") && rights.includes(key) ? "已授权" : "未授权");
              return <View key={item.id} style={{ gap: 3 }}>
                <Text style={common.text}>{item.name}</Text>
                <Text style={common.muted}>{label("复用本机 Agent")} · {status("reuseAgent")}</Text>
                <Text style={common.muted}>{label("使用 Bot")} · {status("useBot")}</Text>
                <Text style={common.muted}>{label("编排任务")} · {status("orchestrate")}</Text>
              </View>;
            })}
            <Text style={common.muted}>{label("Hub 所有者可在「共享与用户」中授权，在「管理 Bot」中添加和修改 Bot。")}</Text>
          </View>}
          {id ? (
            <View style={common.card}>
              <Action
                label="返回任务列表"
                onPress={() => {
                  select("");
                  compose("");
                }}
              />
              <Text selectable style={common.label}>
                {t?.prompt} · {t?.status}
              </Text>
              {events.map((e) => (
                <View key={e.seq} style={common.block}>
                  <Text selectable style={common.text}>
                    {e.text || e.tool || e.kind}
                  </Text>
                  {e.kind === "approval" &&
                    e.approvalId &&
                    permitted("approve") &&
                    !events.some((a) => a.kind === "approval_closed" && a.approvalId === e.approvalId) && (
                      <View style={common.row}>
                        {e.questions?.length ? (
                          <>
                            <Text style={common.text}>{e.questions.map((q) => q.question).join("\n")}</Text>
                            <Field label="每行一个回答" multiline value={prompt} onChangeText={compose} />
                            <Action
                              label="提交回答"
                              disabled={busy}
                              onPress={() =>
                                void control("answer", { approvalId: e.approvalId, answers: prompt.split("\n") })
                              }
                            />
                          </>
                        ) : (
                          <Action
                            label="同意"
                            disabled={!e.canApprove || busy}
                            onPress={() => void control("approve", { approvalId: e.approvalId, decision: "accept" })}
                          />
                        )}
                        <Action
                          label="拒绝"
                          disabled={busy}
                          onPress={() => void control("approve", { approvalId: e.approvalId, decision: "decline" })}
                        />
                      </View>
                    )}
                </View>
              ))}
              {permitted("reply") && (
                <>
                  <Field label="追加指令" value={prompt} onChangeText={compose} />
                  <View style={common.row}>
                    <Action
                      label="发送"
                      disabled={busy || !prompt.trim()}
                      onPress={() => void control("steer", { text: prompt })}
                    />
                    <Action label="停止任务" disabled={busy} onPress={() => void control("stop")} />
                  </View>
                </>
              )}
            </View>
          ) : (
            <>
              {mode !== "settings" && <View style={common.card}>
                <Text style={common.label}>授权设备</Text>
                <View style={common.row}>
                  {home.devices.map((x) => (
                    <Action
                      key={x.id}
                      label={x.name + (x.online ? " · 在线" : " · 离线")}
                      selected={device === x.id}
                      onPress={() => {
                        choose(x.id);
                        pick("");
                        setAgent("");
                        reset();
                      }}
                    />
                  ))}
                </View>
                {d && (
                  <View style={common.row}>
                    {d.projects.map((p) => (
                      <Action key={p.id} label={p.name} selected={project === p.id} onPress={() => pick(p.id)} />
                    ))}
                  </View>
                )}
                {rights.includes("create") && d && project && (
                  <>
                    <View style={common.row}>
                      {["codex", "claude-code"]
                        .filter((k) => rights.includes(k))
                        .map((k) => (
                          <Action key={k} label={k} selected={agent === k} onPress={() => setAgent(k)} />
                        ))}
                    </View>
                    {controls}
                    <Field label="任务内容" multiline value={prompt} onChangeText={compose} />
                    <Action
                      kind="primary"
                      label="开始执行"
                      disabled={!agent || !prompt.trim() || busy}
                      onPress={() =>
                        void send({
                          Action: "create",
                          Device: device,
                          Project: project,
                          Prompt: prompt,
                          Agent: agent,
                          ...payload,
                        })
                      }
                    />
                  </>
                )}
              </View>}
              {m.Grant.Git !== "local" && (
                <View style={common.card}>
                  <Text style={common.label}>个人 Git 授权</Text>
                  <Notice message="仅向可信 Hub 和 Worker 提供限定仓库权限的临时令牌。保存在主 Hub 内存中，8 小时或重启后失效。" />
                  <Field
                    label="仓库 HTTPS 地址（完整 origin）"
                    value={remote}
                    autoCapitalize="none"
                    onChangeText={setRemote}
                  />
                  <Field label="个人令牌" secureTextEntry value={token} autoCapitalize="none" onChangeText={setToken} />
                  <Action
                    label="授权"
                    disabled={!token || busy}
                    onPress={() => {
                      void send({ Action: "credentials", Token: token, Repository: remote });
                      setToken("");
                    }}
                  />
                  <Action label="撤销令牌" disabled={busy} onPress={() => void send({ Action: "credentials" })} />
                </View>
              )}
              {rights.includes("privateSkills") && (
                <View style={common.card}>
                  <Text style={common.label}>我的 Skills · 仅用于我的共享任务</Text>
                  {Object.keys(home.skills ?? {}).map((n) => (
                    <Action
                      label={n}
                      key={n}
                      onPress={() => {
                        setSkill(n);
                        write(home.skills[n] ?? "");
                      }}
                    />
                  ))}
                  <Field label="Skill 名称" value={skill} onChangeText={setSkill} />
                  <Field label="SKILL.md（清空后保存可删除）" multiline value={body} onChangeText={write} />
                  <Action
                    label="保存个人 Skill"
                    disabled={busy || !skill}
                    onPress={() => {
                      const skills = { ...home.skills };
                      if (body) skills[skill] = body;
                      else delete skills[skill];
                      void send({ Action: "skills", Skills: skills });
                    }}
                  />
                </View>
              )}
              {!mode && <Text style={common.label}>最近任务</Text>}
              {!mode && home.tasks.map((x) => (
                <Action
                  key={x.id}
                  label={x.status + " · " + x.prompt}
                  onPress={() => {
                    select(x.id);
                    compose("");
                  }}
                />
              ))}
            </>
          )}
        </>
      )}
    </ScrollView>
  );
}
function rightsNames(key: string) {
  return rights.find(([k]) => k === key)?.[1] ?? key;
}

export function MemberActivity({ api, selected, choose, close }: {
  api: API;
  selected?: string;
  choose: (id?: string, name?: string) => void;
  close: () => void;
}) {
  const [stats, setStats] = useState<Awaited<ReturnType<API["memberStats"]>>>();
  const [error, setError] = useState("");
  useEffect(() => {
    let active = true;
    api.memberStats().then((items) => { if (active) setStats(items); })
      .catch((reason) => { if (active) setError(errorMessage(reason)); });
    return () => { active = false; };
  }, [api]);
  return <Dialog title={label("成员任务")} close={close}>
    <View style={common.row}>
      <Action label="全部会话" selected={!selected} onPress={() => choose()} />
      <Action label="所有者和本机会话" selected={selected === "owner"} onPress={() => choose("owner", "所有者和本机")} />
    </View>
    <Text style={common.muted}>统计整个 Hub 的成员任务。选择成员后，按当前空间查看会话。</Text>
    {!!error && <Notice danger message={error} />}
    {!stats && !error && <Text style={common.muted}>正在读取成员任务…</Text>}
    {stats?.length === 0 && <Text style={common.muted}>还没有共享成员</Text>}
    {stats?.map((stat) => <View key={stat.ID} style={common.card}>
      <View style={common.row}>
        <Action label={stat.Name} selected={selected === stat.ID} onPress={() => choose(stat.ID, stat.Name)} />
        <Text style={common.muted}>共 {stat.Total} 条 · 进行中 {stat.Active} · 待审批 {stat.Pending}</Text>
      </View>
      <Text style={common.muted}>已完成 {stat.Completed} · 失败 {stat.Failed}</Text>
    </View>)}
  </Dialog>;
}
