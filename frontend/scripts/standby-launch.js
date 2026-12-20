// This script runs before painting the theme. Only the public standby
// document supplies the content-addressed entry and its local digest.
(() => {
  const { src, primary, integrity } = document.currentScript?.dataset ?? {};
  if (!src) return;
  const ready = new Promise((resolve) => {
    if (document.readyState !== "loading") resolve();
    else document.addEventListener("DOMContentLoaded", resolve, { once: true });
  });

  function configure(element, remote) {
    element.integrity = integrity;
    if (remote) {
      element.crossOrigin = "anonymous";
      element.referrerPolicy = "no-referrer";
    }
    return remote ? primary + src : src;
  }

  function preload(remote) {
    return new Promise((resolve, reject) => {
      const link = document.createElement("link");
      link.rel = "preload";
      link.as = "script";
      link.href = configure(link, remote);
      link.onload = () => resolve(remote);
      link.onerror = reject;
      document.head.appendChild(link);
    });
  }

  // A preload link keeps downloading even after another script wins. On
  // the relay that can block /me. Warm the immutable same-origin HTTP cache
  // with an abortable GET instead. The script tag still enforces SRI.
  async function warmLocal(signal) {
    const response = await fetch(src, { signal, integrity, mode: "same-origin", redirect: "error" });
    if (!response.ok) throw new Error("Standby script unavailable");
    await response.arrayBuffer();
    return false;
  }

  async function start(remote) {
    await ready;
    return new Promise((resolve, reject) => {
      const script = document.createElement("script");
      script.src = configure(script, remote);
      script.onload = resolve;
      script.onerror = reject;
      document.head.appendChild(script);
    });
  }

  async function launch() {
    const link = document.createElement("link");
    if (!link.relList.supports?.("preload") || !("integrity" in link) || !Promise.any ||
        !/^\/_expo\/static\/js\/web\/index-[0-9a-f]{32}\.js$/.test(src) ||
        !/^sha384-[A-Za-z0-9+/]{64}$/.test(integrity) ||
        !primary?.startsWith("https://") || new URL(primary).origin !== primary) {
      return start(false);
    }

    // Race downloads only. Starting two script elements could mount the app
    // twice, open two live connections and repeat a one-use login exchange.
    const controller = typeof AbortController === "function" && typeof fetch === "function"
      ? new AbortController() : null;
    const local = controller ? warmLocal(controller.signal) : preload(false);
    let timer;
    const delay = new Promise((resolve) => {
      timer = setTimeout(resolve, 3000);
      local.catch(resolve);
    });
    const alternate = delay.then(() => preload(true));
    const remote = await Promise.any([local, alternate]);
    clearTimeout(timer);
    try {
      await start(remote);
      // Keep the original download until the browser accepts the peer script.
      if (remote) controller?.abort();
    } catch {
      // Some browsers report a successful preload even if SRI or CSP
      // rejects the subsequent script. Keep the original route usable.
      await start(!remote);
    }
  }

  launch().catch(async () => {
    await ready;
    const retry = document.createElement("button");
    retry.textContent = "↻ AgentTether";
    retry.onclick = () => location.reload();
    document.getElementById("root")?.appendChild(retry);
  });
})();
