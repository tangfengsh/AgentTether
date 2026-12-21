import { useCallback, useEffect, useRef, useState } from "react";

import { APIError, type API, type Space, type SpaceList } from "./api";
import { allSpacesId, defaultSpaceId, validSpaceId, validSpaceViewId } from "./links";
import { browserSpace, readClientPreference, updateBrowserSpace, writeClientPreference } from "./platform";
import { hubReadTimeoutMs, timedRequest } from "./requestTimeout";

const legacyList: SpaceList = { items: [{ id: defaultSpaceId, name: "" }], selectedId: defaultSpaceId, editable: false };
const allSpaces: Space = { id: allSpacesId, name: "" };

export function useSpaces(api: API, login: string, active: boolean, onExpired: () => void) {
  const key = `agenttether.space.v2.${login}`;
  const choice = useRef<{ key: string; id: string } | undefined>(undefined);
  const writes = useRef(Promise.resolve());
  const expired = useRef(onExpired);
  expired.current = onExpired;
  const [selected, setSelected] = useState<{ key: string; id: string }>();
  const [listing, setListing] = useState<{ api: API; key: string; data: SpaceList; legacy?: boolean }>();
  const [error, setError] = useState<unknown>();
  const [revision, setRevision] = useState(0);
  const refresh = useCallback(() => setRevision((value) => value + 1), []);
  const currentList = listing?.api === api && listing.key === key ? listing : undefined;
  const selectedId = selected?.key === key ? selected.id : allSpacesId;
  const item = currentList && (selectedId === allSpacesId ? allSpaces : currentList.data.items.find((space) => space.id === selectedId));

  const remember = useCallback((id: string, reflectInURL: boolean) => {
    choice.current = { key, id };
    setSelected(choice.current);
    if (reflectInURL) updateBrowserSpace(id);
    void writeClientPreference(key, id).catch(() => {});
  }, [key]);

  const select = useCallback((id: string) => {
    remember(id, true);
    if (!currentList?.data.editable) return;
    // A rapid sequence of switches must leave the latest choice at the Hub.
    writes.current = writes.current.then(async () => {
      if (choice.current?.key === key && choice.current.id === id) {
        // The aggregate view is a client preference. Keep the legacy Hub view
        // valid and clear any previously selected named space there.
        await api.saveSpaceView(id === allSpacesId ? defaultSpaceId : id);
      }
    }).catch((reason) => {
      if (reason instanceof APIError && reason.status === 401) expired.current();
    });
  }, [api, currentList?.data.editable, key, remember]);

  useEffect(() => {
    if (!active) return;
    const request = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    let failures = 0;
    const load = async () => {
      try {
        const requested = choice.current?.key === key ? choice.current.id : undefined;
        const data = await timedRequest(request.signal, hubReadTimeoutMs, (signal) => api.spaces(requested === allSpacesId ? undefined : requested, signal));
        if (request.signal.aborted) return;
        const latest = choice.current?.key === key ? choice.current.id : undefined;
        if (!latest || (latest === requested && data.currentDeleted)) {
          const id = data.currentDeleted || data.selectedId === defaultSpaceId ? allSpacesId : data.selectedId;
          remember(id, !!latest || id !== allSpacesId);
        }
        failures = 0;
        setListing({ api, key, data });
        setError(undefined);
      } catch (reason) {
        if (request.signal.aborted) return;
        if (reason instanceof APIError && reason.status === 404) {
          remember(defaultSpaceId, false);
          setListing({ api, key, data: legacyList, legacy: true });
          setError(undefined);
        } else if (reason instanceof APIError && reason.status === 401) expired.current();
        else { failures++; setError(reason); }
      }
      if (!request.signal.aborted) timer = setTimeout(() => void load(), failures ? Math.min(30_000, 1000 * 2 ** Math.min(failures, 5)) : 30_000);
    };
    const restore = async () => {
      if (choice.current?.key !== key) {
        const [stored, legacy] = await Promise.all([
          readClientPreference(key).catch(() => null),
          readClientPreference(`agenttether.space.v1.${login}`).catch(() => null),
        ]);
        if (request.signal.aborted) return;
        const browser = browserSpace();
        const hint = browser ?? stored ?? (legacy !== defaultSpaceId && validSpaceId(legacy) ? legacy : null);
        if (validSpaceViewId(hint)) remember(hint, hint !== allSpacesId || !!browser);
      }
      void load();
    };
    void restore();
    return () => { request.abort(); clearTimeout(timer); };
  }, [active, api, key, login, remember, revision]);

  return {
    item, selectedId, list: currentList?.data, legacy: currentList?.legacy, error, select, revision,
    refresh,
  };
}
