function installVoiceTyping(token) {
    Object.defineProperty(window, "AgentTetherVoiceTyping", {value: true});
    const send = window.chrome.webview.postMessage.bind(window.chrome.webview);
    window.addEventListener("click", (event) => {
        if (!event.isTrusted || !document.hasFocus()) return;
        const button = event.target.closest?.('button[data-at-voice="windows"]:enabled');
        const input = button?.closest('[data-testid="reply-box"],[data-testid="dispatch-prompt"]')?.querySelector('textarea:enabled:not([readonly])');
        if (!input) return;
        input.focus({preventScroll: true});
        if (document.activeElement === input) send({ kind: "desktop-voice", token });
    }, true);
}
