// Check only the active origin, using its own HttpOnly cookie. Never export credentials.
(() => {
  if (window.top !== window) return;
  let sequence = 0;
  // A former standby can still have its old owner-only offline launcher.
  // Retire only that entry after this Hub confirms it is now standalone.
  async function retireLauncher() {
    const key = 'agenttether-hub-pair-launcher-v1';
    if (!window.caches || !(await caches.has(key))) return;
    const cache = await caches.open(key);
    await cache.delete('/');
  }
  async function verify() {
    const id = ++sequence;
    const controller = new AbortController();
    const timer = setTimeout(() => controller.abort(), 8000);
    let status = 'offline', name = '';
    try {
      const res = await fetch('/v1/app/me', { credentials: 'same-origin', cache: 'no-store',
        redirect: 'error', signal: controller.signal });
      if (res.status === 401) status = 'signedOut';
      if (res.ok) {
        const profile = await res.json();
        if (profile.client === 'mobile-web' || profile.client === 'web') {
          if (!profile.member) status = 'owner';
          else if (typeof profile.member.Name === 'string' && profile.member.Name.trim()) {
            name = profile.member.Name.trim().slice(0, 64);
            status = 'member';
            if (id === sequence && profile.memberWorkspace && profile.hubPair === null) {
              void retireLauncher().catch(() => {});
            }
          }
        }
      }
    } catch (_) {
      // An unreachable Hub cannot tell us whether a session has expired.
    } finally {
      clearTimeout(timer);
    }
    if (id === sequence) window.AgentTetherHarmony?.reportLogin?.(location.origin, status, name);
  }
  window.addEventListener('load', verify);
  window.addEventListener('agenttether-hubs-changed', verify);
  document.addEventListener('visibilitychange', () => { if (!document.hidden) verify(); });
})();
