(() => {
  const key = "agenttether.appearance.v1";
  const root = document.documentElement;
  const media = window.matchMedia("(prefers-color-scheme: dark)");
  const desktop = window.chrome?.webview;
  const modes = ["system", "light", "dark"];
  const valid = (value) => modes.includes(value);
  let preference = "system";
  let system;
  let saved;
  try { saved = localStorage.getItem(key); } catch { /* Site storage is optional. */ }
  if (valid(saved)) preference = saved;

  function render() {
    const scheme = preference === "system" ? system ?? (media.matches ? "dark" : "light") : preference;
    root.dataset.appearance = preference;
    root.dataset.theme = scheme;
    document.querySelector('meta[name="theme-color"]')?.setAttribute("content", scheme === "dark" ? "#131a17" : "#f4f6f2");
    window.dispatchEvent(new Event("agenttether-appearance-change"));
  }

  function remember() {
    try { localStorage.setItem(key, preference); } catch { /* The current view still updates. */ }
    // The report viewer is sandboxed. Read only this presentation preference
    // on the server, without running scripts inside shared reports.
    try {
      document.cookie = "agenttether-appearance=" + preference + "; Path=/; Max-Age=31536000; Secure; SameSite=Lax";
    } catch { /* In-memory appearance still works. */ }
  }

  function notifyShell() {
    window.AgentTetherHarmony?.setAppearance?.(preference);
    desktop?.postMessage({ kind: "desktop-appearance-change", preference });
  }

  function receiveShell(state) {
    if (state?.system === "light" || state?.system === "dark") system = state.system;
    if (valid(state?.preference)) {
      preference = state.preference;
      remember();
    } else if (state?.preference === "" && preference !== "system") {
      notifyShell();
    }
    render();
  }

  window.AgentTetherAppearance = {
    get: () => root.dataset.appearance + ":" + root.dataset.theme,
    set(next) {
      if (!valid(next) || next === preference) return;
      preference = next;
      remember();
      render();
      notifyShell();
    },
  };
  // A fresh load in the same desktop origin can use the saved browser value
  // before the live native state arrives.
  const initial = window.AgentTetherShellAppearance;
  receiveShell(desktop && valid(saved) ? { system: initial?.system } : initial);
  remember();
  if (media.addEventListener) media.addEventListener("change", render);
  else media.addListener(render);
  window.addEventListener("storage", (event) => {
    if (event.key !== key || !valid(event.newValue)) return;
    preference = event.newValue;
    render();
    notifyShell();
  });
  window.addEventListener("agenttether-shell-appearance", (event) => receiveShell(event.detail));
  desktop?.addEventListener("message", (event) => {
    if (event.data?.kind === "desktop-appearance") receiveShell(event.data);
  });
  desktop?.postMessage({ kind: "desktop-appearance-state" });
})();
