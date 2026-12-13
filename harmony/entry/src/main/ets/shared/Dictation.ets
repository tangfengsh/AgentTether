import { abilityAccessCtrl, common } from '@kit.AbilityKit';
import { speechRecognizer } from '@kit.CoreSpeechKit';

export interface SpeechEvent {
  id: string;
  type: 'result' | 'end' | 'error';
  text?: string;
  final?: boolean;
  error?: string;
}

interface Capture {
  id: string;
  started: boolean;
  engine?: speechRecognizer.SpeechRecognitionEngine;
}

export class Dictation {
  readonly supported: boolean = canIUse('SystemCapability.AI.SpeechRecognizer');
  private active?: Capture;
  private readonly context: () => common.UIAbilityContext;
  private readonly allowed: () => boolean;
  private readonly send: (event: SpeechEvent) => void;
  private readonly permissionDenied: () => void;

  constructor(context: () => common.UIAbilityContext, allowed: () => boolean,
    send: (event: SpeechEvent) => void, permissionDenied: () => void) {
    this.context = context;
    this.allowed = allowed;
    this.send = send;
    this.permissionDenied = permissionDenied;
  }

  async start(id: string): Promise<void> {
    if (!this.supported || !this.allowed() || !/^[a-zA-Z0-9_-]{1,64}$/.test(id)) {
      return;
    }
    if (this.active) {
      this.send({ id, type: 'error', error: 'aborted' });
      return;
    }
    const capture: Capture = { id, started: false };
    this.active = capture;
    try {
      const permission = await abilityAccessCtrl.createAtManager().requestPermissionsFromUser(
        this.context(), ['ohos.permission.MICROPHONE']);
      if (this.active !== capture) {
        return;
      }
      if (!this.allowed()) {
        this.cancelActive();
        return;
      }
      if (permission.authResults[0] !== abilityAccessCtrl.GrantStatus.PERMISSION_GRANTED) {
        this.permissionDenied();
        this.complete(capture, 'aborted');
        return;
      }
      const engine = await speechRecognizer.createEngine({
        language: 'zh-CN', online: 1, extraParams: { locate: 'CN', recognizerMode: 'long' }
      });
      if (this.active !== capture) {
        engine.shutdown();
        return;
      }
      capture.engine = engine;
      if (!this.allowed()) {
        this.cancelActive();
        return;
      }
      engine.setListener({
        onStart: (sessionId: string) => {
          if (sessionId === id && this.active === capture) {
            capture.started = true;
          }
        },
        onEvent: () => {},
        onResult: (sessionId: string, result: speechRecognizer.SpeechRecognitionResult) => {
          if (sessionId === id && this.active === capture) {
            this.send({ id, type: 'result', text: result.result, final: result.isFinal });
          }
        },
        onComplete: (sessionId: string) => {
          if (sessionId === id) {
            this.complete(capture);
          }
        },
        onError: (sessionId: string, code: number) => {
          if (sessionId === id && this.active === capture) {
            if (code === 1002200012) {
              this.permissionDenied();
            }
            this.complete(capture, 'aborted');
          }
        }
      });
      engine.startListening({
        sessionId: id,
        audioInfo: { audioType: 'pcm', sampleRate: 16000, soundChannel: 1, sampleBit: 16 },
        extraParams: { recognitionMode: 0, maxAudioDuration: 60000 }
      });
    } catch (_) {
      this.complete(capture, 'aborted');
    }
  }

  finish(id: string): void {
    const capture = this.active;
    if (!capture || capture.id !== id) {
      return;
    }
    if (!capture.started) {
      this.clear(capture, true);
      this.send({ id, type: 'end' });
      return;
    }
    try { capture.engine?.finish(id); } catch (_) { this.complete(capture, 'aborted'); }
  }

  cancel(id: string): void {
    if (this.active?.id === id) {
      this.cancelActive();
    }
  }

  cancelActive(): void {
    if (this.active) {
      this.clear(this.active, true);
    }
  }

  private complete(capture: Capture, error?: string): void {
    if (this.active !== capture) {
      return;
    }
    this.clear(capture, false);
    this.send({ id: capture.id, type: error ? 'error' : 'end', error });
  }

  private clear(capture: Capture, cancel: boolean): void {
    this.active = undefined;
    if (cancel) {
      try { capture.engine?.cancel(capture.id); } catch (_) {}
    }
    try { capture.engine?.shutdown(); } catch (_) {}
  }
}
