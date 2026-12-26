// Injected before document load by the shell and by the Hub for older shells.
(() => {
  if (window.top !== window || window.__agentTetherOta === 2 ||
      (!window.AgentTetherHarmonyVersion && !window.AgentTetherHarmony)) return;
  window.__agentTetherOta = 2;
  const bundle = text => text.match(/\/_expo\/static\/js\/web\/index-([a-f0-9]{32})\.js\b/)?.[1] || '';
  const serial = value => /^[1-9]\d{0,8}$/.test(value) ? value : '';
  const interval = 300000;
  const reloadKey = 'agenttether.ota.reload';
  let pending = false, checked = 0, idleAfter = 0, retry;

  // A finished edit must not block updates for the entire lifetime of the page.
  for (const event of ['pointerdown', 'keydown', 'input', 'change', 'compositionend', 'drop', 'paste']) {
    document.addEventListener(event, () => { idleAfter = Date.now() + 3000; }, true);
  }
  function idle() {
    if (document.hidden || Date.now() < idleAfter || location.pathname !== '/' || location.hash) return false;
    // Session links are safe to reload in place. Never replay a login, invitation or handoff.
    if (location.search && [...new URLSearchParams(location.search).keys()]
      .some(name => !['session', 'approval', 'space'].includes(name))) return false;
    if (document.querySelector('[role=dialog],[aria-busy=true],[data-testid="reply-draft-files"],' +
      '.dictation-button[aria-pressed=true],textarea:focus,input:focus,[contenteditable=true]')) return false;
    if (Array.from(document.querySelectorAll('textarea,input')).some(el =>
      el.files?.length || (!['hidden', 'checkbox', 'radio', 'button', 'submit', 'range'].includes(el.type) && el.value))) return false;
    return !Array.from(document.querySelectorAll('audio,video')).some(el => !el.paused && !el.ended);
  }

  // Check again before navigating. The phone may have gone offline during a long edit.
  function waitForIdle() {
    checked = 0;
    if (document.hidden) return; // The next foreground event will revalidate.
    retry = setTimeout(() => idle() ? check(true) : waitForIdle(), 3000);
  }

  function refresh(target) {
    if (!idle()) return waitForIdle();
    try {
      // A slow or offline standby may return the old launcher again. Bound retries,
      // including when the document was reloaded by a previous shell.
      const [last, time] = (sessionStorage.getItem(reloadKey) || '').split(':');
      if (last === target && Date.now() - Number(time) < interval) return;
      sessionStorage.setItem(reloadKey, target + ':' + Date.now());
      location.reload();
    } catch (_) { /* Keep the working page when storage or navigation is unavailable. */ }
  }

  async function check(force) {
    if (pending || document.hidden || (!force && checked && Date.now() - checked < interval)) return;
    const current = bundle(Array.from(document.scripts, s => s.dataset.src || s.src).join(' '));
    if (!current) return;
    clearTimeout(retry);
    retry = undefined;
    const currentLabel = serial(document.querySelector('meta[name="agenttether-ota"]')?.content);
    pending = true;
    const abort = new AbortController();
    const timer = setTimeout(() => abort.abort(), 8000);
    let latest = '', latestLabel = '';
    try {
      const response = await fetch('/', { cache: 'no-store', redirect: 'error', signal: abort.signal });
      if (response.ok) {
        const html = await response.text();
        latest = bundle(html);
        latestLabel = serial(html.match(/<meta name="agenttether-ota" content="(\d+)">/)?.[1]);
      }
      if (latest) checked = Date.now();
    } catch (_) {
      // Stay on the working page offline.
    } finally {
      clearTimeout(timer);
      pending = false;
    }
    const changed = latest && (current !== latest || (latestLabel && latestLabel !== currentLabel));
    try {
      const bridge = window.AgentTetherHarmony;
      if (bridge?.reportOtaVersion) bridge.reportOtaVersion(location.origin, current, latest, currentLabel, latestLabel);
      else bridge?.reportOta?.(location.origin, current, changed ? '' : latest);
    } catch (_) { /* An older native bridge must not prevent the update. */ }
    if (changed) refresh(latest + '.' + latestLabel);
    else if (latest) {
      try { sessionStorage.removeItem(reloadKey); } catch (_) {}
    }
  }
  const resume = () => check(false);
  window.addEventListener('load', () => check(false));
  window.addEventListener('online', () => check(true));
  document.addEventListener('visibilitychange', resume);
  window.addEventListener('agenttether-ota-resume', resume);
  window.addEventListener('agenttether-ota-check', () => check(true));
  window.setInterval(() => check(false), interval);
})();
