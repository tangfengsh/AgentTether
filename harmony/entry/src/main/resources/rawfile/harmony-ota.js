// The Hub names its immutable Expo entry by content hash. Standby HTML
// moves the same URL to data-src for the integrity-checked launcher.
(() => {
  if (window.top !== window) return;
  const version = text => text.match(/\/_expo\/static\/js\/web\/index-([a-f0-9]{32})\.js\b/)?.[1] || '';
  let pending = false;
  let checked = 0;
  async function check(force) {
    if (pending || (!force && Date.now() - checked < 300000)) return;
    const current = version(Array.from(document.scripts, s => s.dataset.src || s.src).join(' '));
    if (!current) return;
    pending = true;
    const abort = new AbortController();
    const timer = setTimeout(() => abort.abort(), 8000);
    let latest = '';
    try {
      const response = await fetch('/', { cache: 'no-store', redirect: 'error', signal: abort.signal });
      if (response.ok) latest = version(await response.text());
      if (latest) checked = Date.now();
    } catch (_) {
      // Stay on the working page when offline.
    } finally {
      clearTimeout(timer);
      pending = false;
      window.AgentTetherHarmony?.reportOta?.(location.origin, current, latest);
    }
  }
  window.addEventListener('load', () => check(false));
  document.addEventListener('visibilitychange', () => { if (!document.hidden) check(false); });
  window.addEventListener('agenttether-ota-check', () => check(true));
})();
