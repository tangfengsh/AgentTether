(function installHarmonySpeech(available) {
  if (window !== window.top) return;

  // The Hub already handles press, release, editing, and cancellation with Web Speech.
  // Keep that interface while sending only recognized text across the native bridge.
  const channel = 'agenttether-harmony-speech';
  let sequence = 0;

  class HarmonySpeechRecognition {
    constructor() {
      this.id = '';
      this.results = [];
      this.receive = this.receive.bind(this);
    }

    start() {
      const bridge = window.AgentTetherHarmony;
      if (!bridge || this.id) throw new Error('Speech recognition is unavailable');
      this.id = `${Date.now()}-${++sequence}`;
      this.results = [];
      window.addEventListener(channel, this.receive);
      try {
        bridge.startDictation(this.id);
      } catch (error) {
        this.detach();
        throw error;
      }
    }

    stop() {
      if (this.id) window.AgentTetherHarmony.finishDictation(this.id);
    }

    abort() {
      if (!this.id) return;
      const id = this.id;
      this.detach();
      window.AgentTetherHarmony.cancelDictation(id);
    }

    detach() {
      window.removeEventListener(channel, this.receive);
      this.id = '';
    }

    receive({ detail }) {
      if (!this.id || detail?.id !== this.id) return;
      if (detail.type === 'result') {
        const phrase = { 0: { transcript: detail.text }, isFinal: detail.final === true };
        if (phrase.isFinal && detail.text) this.results.push(phrase);
        this.onresult?.({ results: phrase.isFinal ? this.results.slice() : [...this.results, phrase] });
        return;
      }
      this.detach();
      if (detail.type === 'end') this.onend?.();
      if (detail.type === 'error') this.onerror?.({ error: detail.error });
    }
  }

  const recognition = available ? HarmonySpeechRecognition : undefined;
  for (const name of ['SpeechRecognition', 'webkitSpeechRecognition']) {
    Object.defineProperty(window, name, { configurable: true, writable: true, value: recognition });
  }
})
