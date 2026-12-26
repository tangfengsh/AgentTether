function installHubSwitcher() {
    const bridge = window.chrome.webview;
    const send = bridge.postMessage.bind(bridge);
    let button, previous, pending;
    function sync(open = false) {
        if (location.protocol !== "https:") return;
        let items = [];
        try {
            const saved = JSON.parse(localStorage.getItem("agenttether.hubs.v2") || "[]");
            if (Array.isArray(saved)) items = saved.flatMap(h => {
                if (typeof h?.origin !== "string") return [];
                let url;
                try { url = new URL(h.origin); } catch { return []; }
                if (url.protocol !== "https:" || url.origin !== h.origin) return [];
                return [{origin: h.origin, name: typeof h.name === "string" ? h.name : "",
                    role: typeof h.role === "string" ? h.role : ""}];
            });
        } catch { /* The startup Hub remains reachable without local storage. */ }
        const current = items.find(h => h.origin === location.origin);
        const name = current?.name || location.host;
        if (button) {
            const title = name + "  ⌄";
            if (button.textContent !== title) button.textContent = title;
            button.title = ["当前 Hub · " + name, current?.role, location.origin, "切换到其他 Hub (Ctrl+Shift+H)"].filter(Boolean).join("\n");
        }
        const snapshot = JSON.stringify(items);
        if (open || previous !== snapshot) {
            send({kind: open ? "desktop-hub-open" : "desktop-hub-visit", hubs: items});
            previous = snapshot;
        }
    }
    function attach() {
        // The heading fallback also works when switching to a pre-142 Hub.
        if (button?.isConnected) return;
        const brand = document.querySelector('[data-testid="hub-brand"]') ||
            [...document.querySelectorAll('[role="heading"]')].find(el => el.textContent === "AgentTether");
        if (!brand) return;
        button = document.createElement("button");
        button.type = "button";
        button.setAttribute("aria-label", "切换到其他 Hub");
        button.setAttribute("aria-haspopup", "menu");
        button.style.cssText = "cursor:pointer;color:inherit;font:inherit;font-size:14px;border:0;border-radius:6px;background:rgba(30,145,106,.12);padding:1px 7px;margin-left:7px;vertical-align:middle;overflow-wrap:anywhere;";
        button.onclick = event => { if (event.isTrusted) sync(true); };
        brand.append(button);
        sync();
    }
    window.addEventListener("keydown", event => {
        if (event.isTrusted && event.ctrlKey && event.shiftKey && event.code === "KeyH") {
            event.preventDefault();
            if (!event.repeat) sync(true);
        }
    }, true);
    bridge.addEventListener("message", event => {
        if (event.data?.kind === "desktop-hub-save-error") {
            previous = undefined;
            window.alert("无法保存 Hub 列表，请检查桌面版配置目录的写入权限。");
        }
    });
    document.addEventListener("DOMContentLoaded", () => {
        if (document.title === "AgentTether") sync();
        attach();
        window.addEventListener("agenttether-hubs-changed", () => sync());
        window.addEventListener("storage", () => sync());
        // Older Hub pages don't emit the change event. Read after their
        // settings UI changes, including a rename made before switching.
        new MutationObserver(() => {
            if (pending) return;
            pending = requestAnimationFrame(() => {
                pending = 0;
                if (!button?.isConnected) attach();
                if (button?.isConnected && !button.closest('[data-testid="hub-brand"]')) sync();
            });
        }).observe(document.body, {childList:true, subtree:true});
    }, {once:true});
}
