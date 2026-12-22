import React, { useEffect, useRef, useState } from "react";
import { StyleSheet, Text, View } from "react-native";

import { errorMessage, randomID, type API, type Device, type Space, type SpaceList } from "./api";
import { label, t, useLanguage } from "./i18n";
import { allSpacesId, defaultSpaceId } from "./links";
import { Action, common, Dialog, Empty, Field, Notice } from "./ui";

type EditForm = { kind: "create" } | { kind: "move"; device: Device } | { kind: "rename" | "delete" | "assign"; space: Space };
export type SpacePanel = { kind: "switch" } | { kind: "manage" } | Extract<EditForm, { kind: "create" | "move" }>;
type Form = SpacePanel | EditForm;

export function spaceName(space: Space): string {
  if (space.id === allSpacesId) return t("allSpaces");
  return space.id === defaultSpaceId && !space.name ? t("defaultSpace") : space.name;
}

export function spaceError(reason: unknown) {
  const message = errorMessage(reason);
  switch (message) {
    case "space_invalid": return t("spaceInvalid");
    case "space_or_worker_missing": return t("spaceMissing");
    case "space_changed": return t("spaceChanged");
    case "space_sync_required": return t("spaceSyncRequired");
    case "space_worker_moved": return t("workerMoved");
    default: return label(message);
  }
}

export function SpaceDialog({ api, list, selected, entry, close, choose, changed }: {
  api: API; list: SpaceList; selected: string; entry: SpacePanel; close: () => void;
  choose: (id: string) => void; changed: () => void;
}) {
  useLanguage();
  const [form, setForm] = useState<Form>(entry);
  const [devices, setDevices] = useState<Device[]>();
  const [fault, setFault] = useState<unknown>();
  const [revision, setRevision] = useState(0);
  useEffect(() => {
    if (form.kind === "switch") return;
    const abort = new AbortController();
    void api.devices(undefined, abort.signal).then((items) => {
      if (!abort.signal.aborted) { setDevices(items.filter((device) => !device.revoked)); setFault(undefined); }
    }).catch((error) => { if (!abort.signal.aborted) setFault(error); });
    return () => { abort.abort(); };
  }, [api, form.kind, revision]);

  const refresh = () => { setRevision((value) => value + 1); changed(); };
  const manage = () => setForm({ kind: "manage" });
  const controls = !list.editable && <Notice message={t("spaceSyncRequired")} />;
  if (form.kind === "switch") return <Dialog title={t("switchSpace")} close={close}>
    <Action role="radio" label={t("allSpaces")} selected={selected === allSpacesId}
      onPress={() => { choose(allSpacesId); close(); }} />
    {list.items.map((space) => <Action key={space.id} role="radio" label={spaceName(space)} selected={space.id === selected}
      onPress={() => { choose(space.id); close(); }} />)}
    <View style={common.row}>
      <Action label={t("newSpace")} disabled={!list.editable} onPress={() => setForm({ kind: "create" })} />
      <Action label={t("manageSpaces")} kind="quiet" onPress={manage} />
    </View>
    {controls}
  </Dialog>;
  if (form.kind === "manage") return <Dialog title={t("manageSpaces")} close={close}>
    {controls}
    <Action label={t("newSpace")} kind="primary" disabled={!list.editable} onPress={() => setForm({ kind: "create" })} />
    {fault !== undefined && <Notice danger message={spaceError(fault)} />}
    {list.items.map((space) => {
      const members = devices?.filter((device) => (device.spaceId ?? defaultSpaceId) === space.id) ?? [];
      return <View key={space.id} style={common.card}>
        <Text style={common.label}>{spaceName(space)}</Text>
        {!!members.length && <Text style={common.muted}>{members.map((device) => device.name).join(" · ")}</Text>}
        {devices && !members.length && <Text style={common.muted}>{t("noWorkers")}</Text>}
        <View style={common.row}>
          <Action label={t("assignWorkers")} disabled={!list.editable} onPress={() => setForm({ kind: "assign", space })} />
          <Action label={t("renameSpace")} kind="quiet" disabled={!list.editable} onPress={() => setForm({ kind: "rename", space })} />
          {space.id !== defaultSpaceId &&
            <Action label={t("deleteSpace")} kind="quiet" disabled={!list.editable} onPress={() => setForm({ kind: "delete", space })} />
          }
        </View>
        {!api.workspace && <NotificationChoice api={api} space={space.id} enabled={list.notifications?.[space.id] !== "off"}
          editable={list.editable} onSaved={refresh} />}
      </View>;
    })}
  </Dialog>;
  return <EditSpace key={"space" in form ? `${form.kind}:${form.space.id}` : form.kind}
    api={api} form={form} editable={list.editable} spaces={list.items} devices={devices} fault={fault}
    close={close} done={(id) => {
      refresh();
      if (form.kind === "create" && id) { choose(id); close(); }
      else if (form.kind === "move") close();
      else manage();
    }} />;
}

function NotificationChoice({ api, space, enabled, editable, onSaved }: {
  api: API; space: string; enabled: boolean; editable: boolean; onSaved: () => void;
}) {
  const [pending, setPending] = useState(false);
  const [failure, setFailure] = useState<unknown>();
  async function save(mode: "on" | "off") {
    if (pending) return;
    setPending(true);
    setFailure(undefined);
    try { await api.spaceNotifications(space, mode); onSaved(); }
    catch (error) { setFailure(error); }
    finally { setPending(false); }
  }
  return <View style={common.block}>
    <Text style={common.muted}>{t("spaceNotifications")}</Text>
    <View style={common.row}>
      <Action role="radio" label={t("notificationsOn")} selected={enabled} disabled={pending || !editable} onPress={() => void save("on")} />
      <Action role="radio" label={t("notificationsOff")} selected={!enabled} disabled={pending || !editable} onPress={() => void save("off")} />
    </View>
    {failure !== undefined && <Notice danger message={spaceError(failure)} />}
  </View>;
}

function EditSpace({ api, form, spaces, devices, editable, fault, close, done }: {
  api: API; form: EditForm;
  spaces: Space[]; devices?: Device[]; editable: boolean; fault: unknown;
  close: () => void; done: (id?: string) => void;
}) {
  const [name, setName] = useState(form.kind === "rename" ? spaceName(form.space) : "");
  const [ids, setIDs] = useState<string[]>([]);
  const [target, setTarget] = useState(defaultSpaceId);
  const [pending, setPending] = useState(false);
  const [failure, setFailure] = useState<unknown>();
  const sending = useRef(false);
  const creationID = useRef(randomID("space"));
  const forDevices = form.kind === "create" || form.kind === "assign";
  const forName = form.kind === "create" || form.kind === "rename";
  const targets = form.kind === "delete" ? spaces.filter((space) => space.id !== form.space.id)
    : form.kind === "move" ? spaces.filter((space) => space.id !== (form.device.spaceId ?? defaultSpaceId)) : [];
  const destination = targets.find((space) => space.id === target) ?? targets[0];
  const candidates = form.kind === "assign" ? devices?.filter((device) => (device.spaceId ?? defaultSpaceId) !== form.space.id) : devices;
  const allowed = editable && (forName ? !!name.trim() : forDevices ? !!ids.length : !!destination);
  const title = form.kind === "create" ? t("newSpace") : form.kind === "rename" ? t("renameSpace") :
    form.kind === "delete" ? t("deleteSpace") : form.kind === "assign" ? t("assignWorkers") : t("moveToSpace");

  async function save() {
    if (sending.current || !allowed) return;
    sending.current = true;
    setPending(true);
    setFailure(undefined);
    try {
      switch (form.kind) {
        case "create": done((await api.createSpace(creationID.current, name.trim(), ids)).id); return;
        case "rename": await api.renameSpace(form.space.id, name.trim()); break;
        case "delete":
          if (!destination) return;
          await api.deleteSpace(form.space.id, destination.id);
          break;
        case "move":
          if (!destination) return;
          await api.assignSpaceDevices(destination.id, [form.device.id]);
          break;
        case "assign": await api.assignSpaceDevices(form.space.id, ids); break;
      }
      done();
    } catch (error) { setFailure(error); }
    finally { setPending(false); sending.current = false; }
  }

  return <Dialog title={title} close={() => { if (!sending.current) close(); }}>
    {forName && <Field label={t("spaceName")} value={name} onChangeText={setName} maxLength={100} editable={!pending} />}
    {forDevices && <>
      <Text style={common.label}>{t("assignWorkers")}</Text>
      {!candidates && fault === undefined && <Empty text={label("正在加载…")} />}
      {candidates?.map((device) => {
        const previous = spaces.find((space) => space.id === (device.spaceId ?? defaultSpaceId));
        return <Action key={device.id} role="checkbox" label={previous ? `${device.name} · ${spaceName(previous)}` : device.name}
          disabled={pending} selected={ids.includes(device.id)} onPress={() => setIDs((items) => items.includes(device.id)
            ? items.filter((item) => item !== device.id) : [...items, device.id])} />;
      })}
      {fault !== undefined && <Notice danger message={spaceError(fault)} />}
    </>}
    {form.kind === "move" && <Text style={common.label}>{form.device.name}</Text>}
    {form.kind === "delete" && <Notice message={`${spaceName(form.space)}\n${t("deleteSpacePrompt")}`} />}
    {!!targets.length && <View style={spaceStyles.targets}>
      {targets.map((space) => <Action key={space.id} role="radio" label={spaceName(space)} selected={destination?.id === space.id}
        disabled={pending} onPress={() => setTarget(space.id)} />)}
    </View>}
    {failure !== undefined && <Notice danger message={spaceError(failure)} />}
    <Action kind={form.kind === "delete" ? "danger" : "primary"} disabled={!allowed || pending}
      label={pending ? label("正在保存…") : form.kind === "create" ? t("createSpace") : form.kind === "delete" ? t("deleteSpace")
        : forDevices ? t("moveComputers") : label("保存")} onPress={() => void save()} />
  </Dialog>;
}

const spaceStyles = StyleSheet.create({ targets: { gap: 6 } });
