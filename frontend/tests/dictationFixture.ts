import { expect, type CDPSession, type Page } from "@playwright/test";

export async function browserDictationFixture(phone: Page) {
  await phone.addInitScript(() => {
    let transcript = "";
    let error = "";
    let pending: (() => void) | undefined;
    type Result = { isFinal: boolean; 0: { transcript: string } };
    class SpeechFixture {
      onresult?: (event: { results: Result[] }) => void;
      onend?: () => void;
      onerror?: (event: { error: string }) => void;
      start() {
        if (error) this.onerror?.({ error });
        else this.onresult?.({ results: [{ isFinal: false, 0: { transcript: "未完成的识别" } }] });
      }
      stop() {
        pending = () => {
          this.onresult?.({ results: [{ isFinal: true, 0: { transcript } }] });
          const onend = this.onend;
          onend?.();
          onend?.();
        };
      }
      abort() { pending = undefined; }
    }
    Object.defineProperty(window, "SpeechRecognition", { value: undefined, configurable: true });
    Object.defineProperty(window, "webkitSpeechRecognition", { value: undefined, configurable: true });
    Reflect.set(window, "enableDictationFixture", () => {
      Object.defineProperty(window, "webkitSpeechRecognition", { value: SpeechFixture, configurable: true });
    });
    Reflect.set(window, "prepareDictationFixture", (text: string, failure: string) => {
      transcript = text;
      error = failure;
      pending = undefined;
    });
    Reflect.set(window, "flushDictationFixture", () => {
      if (!pending) throw new Error("Speech recognition was not stopped");
      pending();
      pending = undefined;
    });
  });

  const mic = phone.getByRole("button", { name: "按住说话", exact: true });
  let cdp: CDPSession | undefined;
  return {
    mic,
    enable: () => phone.evaluate(() => Reflect.get(window, "enableDictationFixture")()),
    finish: () => phone.evaluate(() => Reflect.get(window, "flushDictationFixture")()),
    hold: async (spoken: string, { lift = 0, left = 0, failure = "" } = {}) => {
      cdp ??= await phone.context().newCDPSession(phone);
      await phone.evaluate(([text, error]) => Reflect.get(window, "prepareDictationFixture")(text, error), [spoken, failure]);
      await expect(mic).toBeEnabled();
      const box = await mic.boundingBox();
      if (!box) throw new Error("The microphone button is not visible");
      const x = box.x + box.width / 2;
      const y = box.y + box.height / 2;
      await cdp.send("Input.dispatchTouchEvent", { type: "touchStart", touchPoints: [{ x, y }] });
      if (!failure) {
        await expect(phone.getByText("未完成的识别", { exact: true })).toBeVisible();
        await expect(phone.getByText("上滑改字")).toBeInViewport();
        await expect(phone.getByText("左上滑取消")).toBeInViewport();
        if (lift || left) await cdp.send("Input.dispatchTouchEvent", { type: "touchMove", touchPoints: [{ x: x - left, y: y - lift }] });
        await expect(phone.getByText(left ? "松手取消" : lift ? "松手改字" : "松手发送", { exact: true })).toBeVisible();
      }
      await cdp.send("Input.dispatchTouchEvent", { type: "touchEnd", touchPoints: [] });
    },
  };
}
