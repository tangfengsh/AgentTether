import { http } from '@kit.NetworkKit';
import { bundleManager, common } from '@kit.AbilityKit';
import { updateManager } from '@kit.AppGalleryKit';
import { webview, WebNetErrorList } from '@kit.ArkWeb';
import { preferences } from '@kit.ArkData';
import { window } from '@kit.ArkUI';
import { url, util } from '@kit.ArkTS';
import { notificationManager } from '@kit.NotificationKit';
import { pushService } from '@kit.PushKit';
import { scanBarcode, scanCore } from '@kit.ScanKit';
import { AppRelease, appUpdateRequest, parseAppRelease, UpdateChannel, updateChannel,
  DEFAULT_GITHUB_REPOSITORY, githubRepository, latestGithubUpdate, GithubUpdate } from '../shared/AppUpdates';
import { ShellPalette, shellAppearance, shellPalette, validAppearance } from '../shared/Appearance';
import { Dictation, SpeechEvent } from '../shared/Dictation';
import { checkedBookmark, loginLabel, HubBookmark, hubRouteLabel, HubRouteLabel, readBookmarks, hubDestination, hubOrigin, parsePair, parsePairedHubSwitch, trustedNavigation, PairLink } from '../shared/Routes';

interface PushReply {
  token?: string;
  error?: string;
}

class HarmonyBridge {
  reportLogin(origin: string, status: string, name: string): void { this.loginStatus(origin, status, name); }
  loginStatus: (origin: string, status: string, name: string) => void = () => {};
  openHubDirectory(): void { this.openDirectory(); }
  openDirectory: () => void = () => {};
  reportOtaVersion(origin: string, current: string, latest: string, currentLabel: string, latestLabel: string): void {
    this.otaStatus(origin, current, latest, currentLabel, latestLabel);
  }
  otaStatus: (origin: string, current: string, latest: string, currentLabel: string, latestLabel: string) => void = () => {};
  private readonly enable: () => void;
  private readonly dictation: Dictation;
  private readonly update: (id: number, status: number, body: string) => void;
  private readonly settings: () => void;
  private readonly changeAppearance: (mode: string) => void;
  private readonly switchHub: (target: string, pairID: string) => Promise<boolean>;

  constructor(enable: () => void, dictation: Dictation, update: (id: number, status: number, body: string) => void,
    changeAppearance: (mode: string) => void, settings: () => void,
    switchHub: (target: string, pairID: string) => Promise<boolean>) {
    this.settings = settings;
    this.enable = enable;
    this.dictation = dictation;
    this.update = update;
    this.changeAppearance = changeAppearance;
    this.switchHub = switchHub;
  }

  openAppSettings(): void { this.settings(); }
  switchPairedHub(target: string, pairID: string): Promise<boolean> { return this.switchHub(target, pairID); }

  requestNotifications(): void {
    this.enable();
  }

  startDictation(id: string): void { this.dictation.start(id); }
  finishDictation(id: string): void { this.dictation.finish(id); }
  cancelDictation(id: string): void { this.dictation.cancel(id); }
  receiveAppUpdate(id: number, status: number, body: string): void { this.update(id, status, body); }
  setAppearance(mode: string): void { this.changeAppearance(mode); }
}

@Entry
@Component
struct Index {
  @State bookmarks: HubBookmark[] = [];
  @State hubLine: HubRouteLabel = { peer: '', title: '当前 Hub' };
  @State renaming: string = '';
  @State alias: string = '';
  @State ota: string = '';
  @State otaLabel: string = '';
  @State latestOtaLabel: string = '';
  @State latestOta: string = '';
  private loginScript: string = '';
  private otaScript: string = '';
  @State origin: string = '';
  @State draft: string = '';
  @State source: string = '';
  @State error: string = '';
  @State loading: boolean = false;
  @State scanning: boolean = false;
  @State showAppUpdates: boolean = false;
  @State checkingAppUpdate: boolean = false;
  @State openingInstaller: boolean = false;
  @State updateStatus: string = '';
  @State availableVersion: string = '';
  @State @Watch('appearanceChanged') appearance: string = '';
  @StorageProp('agenttetherSystemDark') @Watch('appearanceChanged') systemDark: boolean = false;
  @StorageLink('agenttetherPushRoute') @Watch('receivedRoute') pendingRoute: string = '';
  private loadTimeout?: number;
  private attached: boolean = false;
  private pageVisible: boolean = true;
  private registering: boolean = false;
  private switchingHub: boolean = false;
  private controller: webview.WebviewController = new webview.WebviewController();
  private speechScript: string = '';
  private installedVersion: string = '';
  private installedCode: number = 0;
  private channel: UpdateChannel = UpdateChannel.Local;
  @State repository: string = '';
  @State repositoryDraft: string = '';
  private githubUpdate?: GithubUpdate;
  private githubRequest?: http.HttpRequest;
  private galleryPrompt: string = '';
  private appRelease?: AppRelease;
  private updateSequence: number = 0;
  private updateRequest: number = 0;
  private updateCheckedAt: number = 0;
  private updateTimeout?: number;
  private nextCheck?: number;
  private checkBackoff: number = 15000;
  private promptedCode: number = 0;
  private dictation: Dictation = new Dictation(() => this.context(),
    () => this.pageVisible && this.trustedPage(),
    (event: SpeechEvent) => this.sendToPage('agenttether-harmony-speech', JSON.stringify(event)),
    () => this.getUIContext().getPromptAction().showToast({ message: '请在系统设置中允许 AgentTether 使用麦克风。' }));
  private bridge: HarmonyBridge = new HarmonyBridge(() => { this.enableNotifications(); }, this.dictation,
    (id: number, status: number, body: string) => {
      if (this.channel === UpdateChannel.Internal && this.trustedPage()) this.receiveAppUpdate(id, status, body);
    }, (mode: string) => { this.setAppearance(mode); }, () => {
      if (this.pageVisible && this.trustedPage()) this.openAppSettings();
    }, (target: string, pairID: string) => this.switchPairedHub(target, pairID));
  private store?: preferences.Preferences;

  aboutToAppear(): void {
    this.bridge.loginStatus = (origin: string, status: string, name: string) => {
      if (!this.trustedPage() || origin !== this.origin || typeof name !== 'string' ||
        !['owner', 'member', 'signedOut', 'offline'].includes(status)) return;
      this.recordLogin(status, name.slice(0, 64));
    };
    this.loginScript = util.TextDecoder.create('utf-8').decodeToString(
      this.context().resourceManager.getRawFileContentSync('harmony-login.js'));
    this.bridge.openDirectory = () => {
      if (this.pageVisible && this.trustedPage()) this.editHub();
    };
    this.bridge.otaStatus = (origin: string, current: string, latest: string, currentLabel: string, latestLabel: string) => {
      if (origin !== this.origin || !this.trustedPage() || typeof latest !== 'string' ||
        typeof current !== 'string' || !/^[a-f0-9]{32}$/.test(current)) return;
      this.ota = current;
      this.otaLabel = typeof currentLabel === 'string' && /^[1-9][0-9]{0,8}$/.test(currentLabel) ? currentLabel : '';
      this.latestOtaLabel = typeof latestLabel === 'string' && /^[1-9][0-9]{0,8}$/.test(latestLabel) ? latestLabel : '';
      this.latestOta = /^[a-f0-9]{32}$/.test(latest) ? latest : '';
    };
    try {
      this.otaScript = util.TextDecoder.create('utf-8').decodeToString(
        this.context().resourceManager.getRawFileContentSync('harmony-ota.js'));
    } catch (_) {}
    try {
      const app = bundleManager.getBundleInfoForSelfSync(bundleManager.BundleFlag.GET_BUNDLE_INFO_WITH_APPLICATION);
      this.installedVersion = app.versionName;
      this.installedCode = app.versionCode;
      this.channel = updateChannel(app.appInfo.debug, app.appInfo.appDistributionType);
    } catch (_) {}
    try {
      const script = this.context().resourceManager.getRawFileContentSync('harmony-speech.js');
      this.speechScript = util.TextDecoder.create('utf-8').decodeToString(script) + `(${this.dictation.supported});`;
    } catch (_) {}
    this.appearanceChanged();
    if (this.channel === UpdateChannel.Local) {
      this.repository = githubRepository(DEFAULT_GITHUB_REPOSITORY);
      try {
        this.store = preferences.getPreferencesSync(this.context(), { name: 'agenttether' });
        const saved = this.store.getSync('githubRepository', this.repository);
        if (typeof saved === 'string') this.repository = githubRepository(saved);
      } catch (_) { /* Keep the build default if preferences are unavailable. */ }
      this.repositoryDraft = this.repository;
    }
    this.restore();
  }

  onPageShow(): void {
    this.pageVisible = true;
    this.appearanceChanged();
    this.sendToPage('agenttether-ota-resume', 'null');
    this.checkAppUpdate(false);
  }

  onPageHide(): void {
    this.pageVisible = false;
    this.cancelNextCheck();
    this.stopAppUpdateCheck();
    this.dictation.cancelActive();
  }

  onBackPress(): boolean {
    if (this.showAppUpdates) {
      this.showAppUpdates = false;
      return true;
    }
    if (!this.source && this.origin) {
      this.draft = this.origin;
      this.navigate('/');
      return true;
    }
    if (!this.trustedPage()) return false;
    const controller = this.controller;
    controller.runJavaScript(`(() => {
      if (!document.querySelector('[role="dialog"]')) return false;
      document.dispatchEvent(new KeyboardEvent('keyup', {key:'Escape', bubbles:true}));
      return true;
    })()`).then((closed: string) => {
      if (closed === 'true' || controller !== this.controller || !this.trustedPage() || !this.pageVisible) return;
      const current = url.URL.parseURL(controller.getUrl());
      if (current.pathname !== '/' || current.searchParams.has('session')) {
        this.dictation.cancelActive();
        if (controller.accessBackward()) controller.backward();
        else this.navigate('/');
      } else {
        this.context().moveAbilityToBackground().catch(() => {});
      }
    }).catch(() => {});
    return true;
  }

  aboutToDisappear(): void {
    this.cancelNextCheck();
    this.stopAppUpdateCheck();
    this.stopLoading();
    this.detachBridge();
  }

  private detachBridge(): void {
    this.dictation.cancelActive();
    if (!this.attached) {
      return;
    }
    this.attached = false;
    try { this.controller.deleteJavaScriptRegister('AgentTetherHarmony'); } catch (_) {}
  }

  private context(): common.UIAbilityContext {
    return this.getUIContext().getHostContext() as common.UIAbilityContext;
  }

  private palette(): ShellPalette {
    return shellPalette(this.appearance, this.systemDark);
  }

  private setAppearance(mode: string): void {
    if (!this.trustedPage() || !validAppearance(mode) || mode === this.appearance) return;
    this.appearance = mode;
    this.persistAppearance(mode);
  }

  private async persistAppearance(mode: string): Promise<void> {
    try {
      await this.store?.put('appearance', mode);
      await this.store?.flush();
    } catch (_) { /* This window keeps the chosen appearance. */ }
  }

  private appearanceChanged(): void {
    this.sendToPage('agenttether-shell-appearance', shellAppearance(this.appearance, this.systemDark));
    window.getLastWindow(this.context()).then((surface: window.Window) => {
      const palette = this.palette();
      surface.setWindowBackgroundColor(palette.background);
      return surface.setWindowSystemBarProperties({
        statusBarColor: palette.panel, statusBarContentColor: palette.foreground,
        navigationBarColor: palette.background, navigationBarContentColor: palette.foreground
      });
    }).catch(() => {});
  }

  private openAppSettings(): void {
    this.showAppUpdates = true;
    this.sendToPage('agenttether-ota-check', 'null');
    this.checkAppUpdate(true);
  }

  private cancelNextCheck(): void {
    if (this.nextCheck !== undefined) {
      clearTimeout(this.nextCheck);
      this.nextCheck = undefined;
    }
  }

  private scheduleCheck(delay: number): void {
    this.cancelNextCheck();
    if (!this.pageVisible || (this.channel === UpdateChannel.Internal && !this.source)) return;
    this.nextCheck = setTimeout(() => this.checkAppUpdate(false), delay);
  }

  private checkAppUpdate(manual: boolean): void {
    if (this.channel === UpdateChannel.Local && !this.repository) {
      this.updateStatus = '自行编译版可填写可信的公开 GitHub 仓库，保存后自动检查更新。';
      return;
    }
    if (this.checkingAppUpdate || !this.pageVisible) return;
    if (this.openingInstaller) {
      this.scheduleCheck(600000);
      return;
    }
    const interval = this.channel === UpdateChannel.Local ? 6 * 3600000 : 600000;
    const remaining = this.updateCheckedAt + interval - Date.now();
    if (!manual && remaining > 0 && remaining <= interval) {
      this.scheduleCheck(remaining);
      return;
    }
    if (this.channel === UpdateChannel.Internal && (this.loading || !this.trustedPage())) {
      if (manual) this.updateStatus = '连接 Hub 后即可检查更新。';
      return;
    }
    if (!this.installedCode) {
      this.updateStatus = '无法读取当前 App 版本。';
      return;
    }
    this.cancelNextCheck();
    const id = ++this.updateSequence;
    this.updateRequest = id;
    this.checkingAppUpdate = true;
    if (this.channel === UpdateChannel.Local) {
      this.updateStatus = '正在检查 GitHub Releases…';
      this.updateTimeout = setTimeout(() => this.githubFailed(id, 0), 15000);
      this.checkGithub(id, manual, this.repository);
      return;
    }
    if (this.channel === UpdateChannel.Gallery) {
      this.updateStatus = '正在检查应用市场更新…';
      this.updateTimeout = setTimeout(() => this.galleryFailed(id), 15000);
      this.checkGallery(id, manual);
      return;
    }
    this.updateStatus = '正在向 Hub 检查…';
    this.updateTimeout = setTimeout(() => this.receiveAppUpdate(id, 0, ''), 10000);
    try {
      this.controller.runJavaScript(appUpdateRequest(id)).catch(() => this.receiveAppUpdate(id, 0, ''));
    } catch (_) {
      this.receiveAppUpdate(id, 0, '');
    }
  }

  private saveRepository(): void {
    const slug = githubRepository(this.repositoryDraft);
    if (!slug && this.repositoryDraft.trim()) {
      this.updateStatus = '请填写 GitHub 仓库名，格式为 owner/repo。';
      return;
    }
    try {
      if (!this.store) throw new Error('No preferences');
      this.store.putSync('githubRepository', slug);
      this.store.flush().catch(() => {
        this.getUIContext().getPromptAction().showToast({ message: '更新来源仅在本次运行生效。' });
      });
    } catch (_) {
      this.updateStatus = '无法保存更新来源，请重试。';
      return;
    }
    this.cancelNextCheck();
    this.stopAppUpdateCheck();
    this.repository = slug;
    this.repositoryDraft = slug;
    this.githubUpdate = undefined;
    this.availableVersion = '';
    this.updateCheckedAt = 0;
    this.promptedCode = 0;
    this.checkAppUpdate(true);
  }

  private githubFailed(id: number, status: number): void {
    if (id !== this.updateRequest) return;
    this.stopAppUpdateCheck();
    this.updateStatus = status === 404 ? '未找到公开仓库，请核对更新来源。' :
      status === 403 || status === 429 ? 'GitHub 暂时限制访问，请稍后重试。' : '暂时无法读取 GitHub Releases，稍后将自动重试。';
    this.scheduleCheck(30 * 60000);
  }

  private async checkGithub(id: number, manual: boolean, repository: string): Promise<void> {
    try {
      const request = http.createHttp();
      this.githubRequest = request;
      const response = await request.request(`https://api.github.com/repos/${repository}/releases?per_page=30`, {
        method: http.RequestMethod.GET,
        header: { 'Accept': 'application/vnd.github+json', 'User-Agent': 'AgentTether-Harmony' },
        expectDataType: http.HttpDataType.STRING, usingCache: false, maxLimit: 2097152,
        connectTimeout: 6000, readTimeout: 10000
      });
      if (id !== this.updateRequest) return;
      if (response.responseCode !== 200 || typeof response.result !== 'string') {
        this.githubFailed(id, response.responseCode);
        return;
      }
      const release = latestGithubUpdate(repository, response.result);
      this.stopAppUpdateCheck();
      this.updateCheckedAt = Date.now();
      this.scheduleCheck(6 * 3600000);
      this.githubUpdate = undefined;
      this.availableVersion = '';
      if (!release || release.versionCode <= this.installedCode) {
        this.updateStatus = release ? 'GitHub 暂无更高版本。' : '最近 30 条发布中没有匹配的鸿蒙安装包。';
        return;
      }
      this.githubUpdate = release;
      this.availableVersion = release.versionName;
      // A rolling beta also rebuilds the HAP for Hub-only and web-only changes.
      // Let users download that artifact without interrupting startup.
      const rebuild = release.beta && release.versionName === this.installedVersion;
      const label = release.beta ? '测试版' : '新版';
      const notice = release.unsigned ? '此 HAP 未签名，需在电脑上签名后安装。' : '下载后需使用匹配的签名和设备安装。';
      this.updateStatus = rebuild ? `App 版本未变，可按需下载同版本的测试包。${notice}` :
        `发现鸿蒙${label} v${release.versionName}。${notice}`;
      if (!manual && !rebuild && this.pageVisible && this.promptedCode !== release.versionCode) this.showAppUpdates = true;
      this.promptedCode = release.versionCode;
    } catch (_) {
      this.githubFailed(id, 0);
    }
  }

  private async downloadGithubUpdate(): Promise<void> {
    const release = this.githubUpdate;
    if (!release || this.openingInstaller || this.checkingAppUpdate || release.versionCode <= this.installedCode) return;
    this.openingInstaller = true;
    try {
      await this.context().openLink(release.download);
      if (this.githubUpdate === release) {
        this.updateStatus = release.unsigned ? '已打开未签名 HAP 下载链接。请在电脑上完成签名后安装。' :
          '已打开 GitHub 下载链接。调试包请用 DevEco Studio 或 hdc 安装。';
      }
    } catch (_) {
      if (this.githubUpdate === release) this.updateStatus = '无法打开下载链接，请在浏览器中访问该仓库的 Releases 页面。';
    } finally {
      this.openingInstaller = false;
    }
  }

  private galleryFailed(id: number): void {
    if (this.updateRequest !== id) return;
    this.stopAppUpdateCheck();
    this.updateStatus = '暂时无法检查更新，请稍后重试或在华为应用市场查看。';
    this.scheduleCheck(600000);
  }

  private async checkGallery(id: number, manual: boolean): Promise<void> {
    try {
      const result = await updateManager.checkAppUpdate(this.context());
      if (this.updateRequest !== id) return;
      this.stopAppUpdateCheck();
      this.updateCheckedAt = Date.now();
      this.scheduleCheck(600000);
      if (result.updateAvailable !== updateManager.UpdateAvailableCode.LATER_VERSION_EXIST ||
        (result.versionCode !== undefined && result.versionCode <= this.installedCode)) {
        this.availableVersion = '';
        this.updateStatus = '应用市场暂无可用更新。';
        return;
      }
      this.availableVersion = result.versionName || '新版';
      this.updateStatus = result.versionName ? `应用市场提供新版 v${result.versionName}。` : '应用市场有可用更新。';
      const key = result.versionCode !== undefined ? String(result.versionCode) : this.availableVersion;
      // A manual check already displays the version in the settings sheet.
      if (this.galleryPrompt === key || !this.pageVisible) return;
      this.galleryPrompt = key;
      if (!manual && !this.showAppUpdates) await this.showGalleryUpdate();
    } catch (_) {
      this.galleryFailed(id);
    }
  }

  private async showGalleryUpdate(): Promise<void> {
    if (!this.pageVisible || this.openingInstaller) return;
    this.openingInstaller = true;
    try {
      const result = await updateManager.showUpdateDialog(this.context());
      if (result === updateManager.ShowUpdateResultCode.SHOW_DIALOG_SUCCESS) return;
    } catch (_) {
      // Both a rejected call and SHOW_DIALOG_FAILURE allow a later retry.
    } finally {
      this.openingInstaller = false;
    }
    this.updateStatus = '无法打开升级窗口，请在华为应用市场查看。';
    this.galleryPrompt = '';
  }

  private stopAppUpdateCheck(): void {
    this.checkingAppUpdate = false;
    this.updateRequest = 0;
    this.githubRequest?.destroy();
    this.githubRequest = undefined;
    if (this.updateTimeout !== undefined) {
      clearTimeout(this.updateTimeout);
      this.updateTimeout = undefined;
    }
  }

  private receiveAppUpdate(id: number, status: number, body: string): void {
    if (!id || id !== this.updateRequest) {
      return;
    }
    this.stopAppUpdateCheck();
    const release = status === 200 ? parseAppRelease(body) : null;
    if (status === 204 || release) {
      this.updateCheckedAt = Date.now();
      this.checkBackoff = 15000;
      this.scheduleCheck(600000);
    } else {
      this.updateCheckedAt = 0;
      this.scheduleCheck(this.checkBackoff);
      this.checkBackoff = Math.min(300000, this.checkBackoff * 2);
    }
    this.appRelease = undefined;
    this.availableVersion = '';
    if (status === 401) {
      this.updateStatus = '登录 Hub 后即可检查更新。';
    } else if (status === 404) {
      this.updateStatus = '当前 Hub 没有提供更新接口，请检查 Hub 版本。';
    } else if (status === 204) {
      this.updateStatus = 'Hub 尚未发布鸿蒙 App 更新。';
    } else if (status === 0) {
      this.updateStatus = '连接 Hub 检查更新失败，请重试。';
    } else {
      if (!release) {
        this.updateStatus = '无法读取 Hub 的 App 更新，请重试。';
        return;
      }
      if (release.versionCode <= this.installedCode) {
        this.updateStatus = '当前 App 已是最新版本。';
        return;
      }
      this.appRelease = release;
      this.availableVersion = release.versionName;
      this.updateStatus = `Hub 提供新版 v${release.versionName}。点安装更新后，请在系统界面确认。`;
      if (this.pageVisible && this.trustedPage() && this.promptedCode !== release.versionCode) {
        this.promptedCode = release.versionCode;
        this.showAppUpdates = true;
      }
    }
  }

  private async installAppUpdate(): Promise<void> {
    if (this.channel === UpdateChannel.Local) {
      await this.downloadGithubUpdate();
      return;
    }
    if (this.channel === UpdateChannel.Gallery) {
      await this.showGalleryUpdate();
      return;
    }
    const release = this.appRelease;
    if (this.openingInstaller || this.checkingAppUpdate || !release || !this.trustedPage()) {
      return;
    }
    this.openingInstaller = true;
    const origin = this.origin;
    try {
      const manifest = origin + release.manifest;
      await this.context().openLink('store://enterprise/manifest?url=' + encodeURIComponent(manifest));
      if (this.origin === origin) this.updateStatus = '已打开鸿蒙安装界面，请在系统界面确认。';
    } catch (_) {
      if (this.origin === origin) this.updateStatus = '无法打开鸿蒙安装界面。请确认此设备可安装 Hub 发布的签名包。';
    } finally {
      this.openingInstaller = false;
    }
  }

  private async restore(): Promise<void> {
    try {
      if (!this.store) this.store = await preferences.getPreferences(this.context(), { name: 'agenttether' });
      const appearance = await this.store.get('appearance', '');
      if (typeof appearance === 'string' && validAppearance(appearance)) this.appearance = appearance;
      this.bookmarks = readBookmarks(String(this.store.getSync('hubBookmarks', '[]')));
      const value = await this.store.get('origin', '');
      if (typeof value === 'string') {
        this.origin = hubOrigin(value);
        this.draft = this.origin;
        if (this.origin) {
          this.navigate(this.pendingRoute || '/');
        }
      }
    } catch (_) {
      this.error = '无法读取已保存的 Hub 地址';
    }
  }

  private receivedRoute(): void {
    if (this.origin && this.pendingRoute) {
      this.navigate(this.pendingRoute);
    }
  }

  private stopLoading(): void {
    this.loading = false;
    if (this.loadTimeout !== undefined) {
      clearTimeout(this.loadTimeout);
      this.loadTimeout = undefined;
    }
  }

  private startLoading(): void {
    this.stopLoading();
    this.error = '';
    this.loading = true;
    this.loadTimeout = setTimeout(() => {
      this.failLoading('Hub 加载超时。请检查网络，或切换到手机可以访问的 HTTPS 地址。');
    }, 15000);
  }

  private recordLogin(status: string, name: string): void {
    if (!this.origin || !this.store) return;
    const old = this.bookmarks.find((item: HubBookmark) => item.origin === this.origin);
    const item: HubBookmark = old ?? { origin: this.origin, name: '', role: '' };
    const next = checkedBookmark(item, status, name);
    this.bookmarks = old ? this.bookmarks.map((h: HubBookmark) => h.origin === next.origin ? next : h) :
      [...this.bookmarks, next];
    this.store.putSync('hubBookmarks', JSON.stringify(this.bookmarks));
    this.store.flush().catch(() => { this.error = '无法保存登录状态'; });
    if (status !== 'offline') webview.WebCookieManager.saveCookieAsync().catch(() => {
      this.error = '无法持久保存登录，请检查设备存储';
    });
  }

  private failLoading(message: string): void {
    this.recordLogin('offline', '');
    this.stopLoading();
    this.error = message;
  }

  private reportNetworkError(code: number): void {
    if (code === WebNetErrorList.ERR_ABORTED || this.error) {
      return;
    }
    if (code === WebNetErrorList.ERR_NAME_NOT_RESOLVED) {
      this.failLoading('手机无法解析 Hub 地址。请切换到可访问的 HTTPS 地址，或扫描外网手机登录二维码。');
      return;
    }
    this.failLoading(`无法连接 Hub（网络错误 ${code}）。请检查网络或切换 Hub。`);
  }

  private navigate(path: string): void {
    const target = this.origin + path;
    if (!trustedNavigation(target, this.origin)) {
      return;
    }
    if (!this.attached) {
      this.startLoading();
    }
    this.source = target;
    if (this.attached) {
      try { this.controller.loadUrl(target); } catch (_) { this.failLoading('无法打开 Hub。'); }
    }
    if (this.pendingRoute === path) {
      this.pendingRoute = '';
    }
  }

  private retryHub(): void {
    this.startLoading();
    try { this.controller.loadUrl(this.source); } catch (_) { this.failLoading('无法打开 Hub。'); }
  }

  private async connect(origin: string, code: string = ''): Promise<void> {
    if (this.switchingHub) return;
    if (!hubDestination(origin, this.origin)) {
      this.error = '独立 Hub 需要不同的主机名';
      return;
    }
    this.switchingHub = true;
    try {
      await this.saveHubOrigin(origin);
      if (this.origin !== origin && this.source) this.leaveHub();
      this.origin = origin;
      this.draft = origin;
      this.error = '';
      this.navigate(code ? '/#pair=' + encodeURIComponent(code) : this.pendingRoute || '/');
    } catch (_) {
      this.error = '无法保存 Hub 地址';
    } finally {
      this.switchingHub = false;
    }
  }

  private async saveHubOrigin(origin: string): Promise<void> {
    if (!this.store) this.store = await preferences.getPreferences(this.context(), { name: 'agenttether' });
    if (this.attached) await webview.WebCookieManager.saveCookieAsync();
    for (const address of [this.origin, origin]) {
      if (address && !this.bookmarks.some((h: HubBookmark) => h.origin === address)) {
        this.bookmarks = [...this.bookmarks, { origin: address, name: '', role: '' } as HubBookmark];
      }
    }
    this.store.putSync('hubBookmarks', JSON.stringify(this.bookmarks));
    await this.store.put('origin', origin);
    await this.store.flush();
  }

  private async switchPairedHub(target: string, pairID: string): Promise<boolean> {
    if (this.switchingHub || !this.pageVisible || !this.trustedPage()) return false;
    const origin = this.origin;
    const controller = this.controller;
    this.switchingHub = true;
    const request = http.createHttp();
    try {
      // Verify the peer from the configured Hub before changing ArkWeb's allowlist.
      const status = await request.request(origin + '/v1/app/hub-pair/status', {
        method: http.RequestMethod.GET, expectDataType: http.HttpDataType.STRING, usingCache: false,
        connectTimeout: 4000, readTimeout: 4000, maxLimit: 16384
      });
      if (status.responseCode !== 200 || typeof status.result !== 'string') return false;
      const peer = parsePairedHubSwitch(target, origin, pairID, status.result);
      if (!peer || this.controller !== controller || !this.pageVisible || !this.trustedPage()) return false;
      await this.saveHubOrigin(peer.origin);
      this.detachBridge();
      this.resetHubUpdate();
      this.controller = new webview.WebviewController();
      this.origin = peer.origin;
      this.draft = peer.origin;
      this.navigate(peer.path);
      return true;
    } catch (_) {
      return false;
    } finally {
      request.destroy();
      this.switchingHub = false;
    }
  }

  private openAddress(): void {
    const link = hubDestination(this.draft, this.origin);
    if (!link) {
      this.error = '请使用 HTTPS 地址或邀请链接。独立 Hub 需要不同的主机名。';
      return;
    }
    if (link.code) this.confirmLink(link);
    else this.connect(link.origin);
  }

  private async scan(): Promise<void> {
    if (this.scanning) {
      return;
    }
    this.scanning = true;
    this.error = '';
    try {
      const result = await scanBarcode.startScanForResult(this.context(), {
        scanTypes: [scanCore.ScanType.QR_CODE], enableMultiMode: false, enableAlbum: false
      });
      const link = parsePair(result.originalValue);
      if (!link) {
        this.error = '请扫描 AgentTether 登录二维码';
        return;
      }
      this.confirmLink(link);
    } catch (_) {
      this.error = '扫码已取消或相机不可用';
    } finally {
      this.scanning = false;
    }
  }

  private confirmLink(link: PairLink): void {
    AlertDialog.show({
      title: '确认连接 Hub',
      message: link.origin,
      primaryButton: { value: '取消', action: () => {} },
      secondaryButton: { value: '继续', action: () => { this.connect(link.origin, link.code); } }
    });
  }

  private showPushReply(reply: PushReply): void {
    this.sendToPage('agenttether-harmony-push', JSON.stringify(reply));
  }

  private trustedPage(): boolean {
    try { return this.attached && trustedNavigation(this.controller.getUrl(), this.origin); } catch (_) { return false; }
  }

  private bridgePermission(): string {
    const hub = url.URL.parseURL(this.origin);
    const host = JSON.stringify(hub.hostname);
    // ArkWeb sees an omitted HTTPS port as empty. Explicit Hub ports still require an exact match.
    const port = JSON.stringify(hub.port);
    return `{"javascriptProxyPermission":{"urlPermissionList":[{"scheme":"https","host":${host},"port":${port},"path":""}]}}`;
  }

  private sendToPage(name: string, detail: string): void {
    if (!this.trustedPage()) {
      return;
    }
    try {
      this.controller.runJavaScript(
        'window.dispatchEvent(new CustomEvent(' + JSON.stringify(name) + ',{detail:' + detail + '}))'
      ).catch(() => {});
    } catch (_) {}
  }

  private async enableNotifications(): Promise<void> {
    if (this.registering || !this.trustedPage()) {
      return;
    }
    const expectedOrigin = this.origin;
    this.registering = true;
    try {
      if (!(await notificationManager.isNotificationEnabled())) {
        await notificationManager.requestEnableNotification(this.context());
      }
      const token = await pushService.getToken();
      if (this.origin === expectedOrigin) {
        this.showPushReply({ token });
      }
    } catch (_) {
      if (this.origin === expectedOrigin) {
        this.showPushReply({ error: '鸿蒙通知授权或 Push Kit 登记失败' });
      }
    } finally {
      this.registering = false;
    }
  }

  private resetHubUpdate(): void {
    this.ota = '';
    this.otaLabel = '';
    this.latestOtaLabel = '';
    this.latestOta = '';
    if (this.channel === UpdateChannel.Internal) {
      this.cancelNextCheck();
      this.stopAppUpdateCheck();
      this.updateCheckedAt = 0;
      this.promptedCode = 0;
      this.checkBackoff = 15000;
      this.appRelease = undefined;
      this.availableVersion = '';
      this.updateStatus = '';
    }
  }

  private async editHub(): Promise<void> {
    const controller = this.controller;
    this.hubLine = { peer: '', title: '当前 Hub' };
    if (this.trustedPage()) {
      try {
        // Migrate the web menu on this origin only. Never give a Hub access to other sites' bookmarks.
        const raw = await controller.runJavaScript("localStorage.getItem('agenttether.hubs.v2') || '[]'");
        if (controller !== this.controller || !this.trustedPage()) return;
        const entries = raw.startsWith('"') ? JSON.parse(raw) as string : raw;
        const items = readBookmarks(entries);
        const migration = 'importedHubs:' + this.origin;
        const imported = this.store?.getSync(migration, false) === true;
        for (const item of items) {
          if (!hubDestination(item.origin, this.origin)) continue;
          const found = this.bookmarks.find((h: HubBookmark) => h.origin === item.origin);
          item.login = undefined;
          if (item.origin !== this.origin) {
            if (imported || found) continue;
            item.role = '';
          }
          if (!found) this.bookmarks = [...this.bookmarks, item];
          else {
            if (!found.login) found.role = item.role;
            if (!imported && !found.name) found.name = item.name;
          }
        }
        this.store?.putSync(migration, true);
        const launcher = await controller.runJavaScript("localStorage.getItem('agenttether.hub-pair.v1') || 'null'");
        if (controller !== this.controller || !this.trustedPage()) return;
        this.hubLine = hubRouteLabel(this.origin, entries, launcher.startsWith('"') ? JSON.parse(launcher) as string : launcher);
      } catch (_) {}
    }
    if (controller !== this.controller) return;
    try {
      if (this.origin) await this.saveHubOrigin(this.origin);
    } catch (_) {
      this.error = '无法保存 Hub 列表';
      return;
    }
    this.leaveHub();
    this.draft = '';
    this.renaming = '';
  }

  private changeBookmark(item: HubBookmark, remove: boolean): void {
    const changed: HubBookmark = { origin: item.origin, role: item.role, login: item.login, name: this.alias.trim() };
    this.bookmarks = remove ? this.bookmarks.filter((h: HubBookmark) => h.origin !== item.origin) :
      this.bookmarks.map((h: HubBookmark) => h.origin === item.origin ? changed : h);
    this.renaming = '';
    this.store?.putSync('hubBookmarks', JSON.stringify(this.bookmarks));
    this.store?.flush().catch(() => { this.error = '无法保存 Hub 列表'; });
  }

  private leaveHub(): void {
    this.stopLoading();
    this.detachBridge();
    this.showAppUpdates = false;
    this.resetHubUpdate();
    this.source = '';
    this.error = '';
    this.controller = new webview.WebviewController();
  }

  private otaMessage(): string {
    if (!this.ota) return '正在检测当前 Hub 的界面版本…';
    if (!this.latestOta) return '暂时无法检查界面版本，联网后将自动重试';
    if (this.latestOta === this.ota && (!this.latestOtaLabel || this.otaLabel === this.latestOtaLabel)) {
      return '已是当前 Hub 最新版 · 自动更新';
    }
    return this.latestOtaLabel && this.latestOtaLabel !== this.otaLabel ?
      '空闲时自动更新到 OTA ' + this.latestOtaLabel : '空闲时自动更新界面';
  }

  @Builder
  appUpdatePanel() {
    Column({ space: 14 }) {
      Row() {
        Text('App 版本与更新').fontSize(20).fontWeight(FontWeight.Bold).fontColor(this.palette().foreground).layoutWeight(1)
        Button('关闭', { type: ButtonType.Normal }).height(44).borderRadius(9)
          .backgroundColor(this.palette().raised).fontColor(this.palette().foreground)
          .onClick(() => { this.showAppUpdates = false; })
      }.width('100%')
      Column({ space: 12 }) {
        Row() {
          Text('App 版本').fontSize(15).fontColor(this.palette().foreground).layoutWeight(1)
          Text(this.installedVersion || '未知').fontSize(17).fontWeight(FontWeight.Bold).fontColor(this.palette().foreground)
        }.width('100%')
        if (this.source) {
          Row() {
            Text('界面 OTA').fontSize(15).fontColor(this.palette().foreground).layoutWeight(1)
            Text(this.otaLabel || (this.ota ? '旧版' : '检测中')).fontSize(17).fontWeight(FontWeight.Bold)
              .fontColor(this.palette().foreground)
          }.width('100%')
          Text(this.otaMessage()).fontSize(13).fontColor(this.palette().muted).width('100%')
        }
      }.width('100%').padding(14).borderRadius(12).backgroundColor(this.palette().raised)
      Column({ space: 4 }) {
        Text('App 更新来源').fontSize(12).fontColor(this.palette().muted)
        Text(this.channel === UpdateChannel.Gallery ? '华为应用市场' :
          this.channel === UpdateChannel.Internal ? this.origin : (this.repository ? 'GitHub · ' + this.repository : '未配置 GitHub')).fontSize(14).fontColor(this.palette().foreground).maxLines(2)
      }.width('100%').alignItems(HorizontalAlign.Start)
      if (this.channel === UpdateChannel.Local) {
        Row({ space: 8 }) {
          TextInput({ text: this.repositoryDraft, placeholder: 'owner/repo' }).layoutWeight(1).height(44)
            .maxLength(170).fontColor(this.palette().foreground).backgroundColor(this.palette().raised)
            .onChange((value: string) => { this.repositoryDraft = value; })
          Button(this.repositoryDraft.trim() ? '保存并检查' : '停用', { type: ButtonType.Normal })
            .height(44).borderRadius(9).backgroundColor(this.palette().selected).fontColor(this.palette().accent)
            .enabled(this.repositoryDraft !== this.repository && !this.openingInstaller)
            .onClick(() => this.saveRepository())
        }.width('100%')
      }
      Text(this.updateStatus || '正在检查更新…')
        .fontSize(14).fontColor(this.palette().foreground).width('100%').padding(12)
        .borderRadius(10).backgroundColor(this.palette().selected)
      if (this.source || this.channel !== UpdateChannel.Local || this.repository) {
        Row({ space: 10 }) {
          Button(this.checkingAppUpdate ? '检查中…' : '检查更新', { type: ButtonType.Normal })
            .height(44).borderRadius(10).layoutWeight(1)
            .backgroundColor(this.availableVersion ? this.palette().selected : this.palette().accent)
            .fontColor(this.availableVersion ? this.palette().accent : this.palette().accentInk)
            .enabled(!this.checkingAppUpdate && !this.openingInstaller)
            .onClick(() => this.openAppSettings())
          if (this.availableVersion) {
            Button(this.channel === UpdateChannel.Gallery ? '去应用市场更新' :
              this.channel === UpdateChannel.Local ? '下载 HAP' : '安装更新', { type: ButtonType.Normal }).height(44).borderRadius(10).layoutWeight(1)
              .backgroundColor(this.palette().accent).fontColor(this.palette().accentInk)
              .enabled(!this.checkingAppUpdate && !this.openingInstaller)
              .onClick(() => { this.installAppUpdate(); })
          }
        }.width('100%')
      }
      if (this.source) {
        Button('切换 Hub 地址', { type: ButtonType.Normal }).width('100%').height(44).borderRadius(10)
          .fontColor(this.palette().foreground).backgroundColor(this.palette().raised)
          .onClick(() => this.editHub())
      }
    }.width('100%').alignItems(HorizontalAlign.Start).padding({ left: 20, right: 20, top: 8, bottom: 24 })
  }

  build() {
    Column() {
      if (this.source) {
        if (this.loading && !this.ota) {
          Text('正在连接 Hub…').fontColor(this.palette().foreground).padding({ left: 12, right: 12, bottom: 6 })
        }
        if (this.error) {
          Column({ space: 8 }) {
            Text(this.error).fontColor(this.palette().danger)
            Row({ space: 10 }) {
              Button('重试').backgroundColor(this.palette().accent).fontColor(this.palette().accentInk).onClick(() => this.retryHub())
              Button('Hub 列表').backgroundColor(this.palette().raised).fontColor(this.palette().foreground).onClick(() => this.editHub())
            }
          }.width('100%').alignItems(HorizontalAlign.Start).padding({ left: 12, right: 12, bottom: 8 })
        }
        ForEach([this.origin], () => {
          this.hubPage();
        }, (origin: string) => origin)
      } else {
        Scroll() {
          Column({ space: 14 }) {
            Text(this.bookmarks.length ? '切换到其他 Hub' : 'AgentTether').fontSize(26).fontWeight(FontWeight.Bold).fontColor(this.palette().foreground)
            if (this.bookmarks.length) {
              Text(this.hubLine.peer ? '每个 Hub 有各自的电脑和会话。要切换主备线路，请返回设置。' : '每个 Hub 有各自的电脑和会话。')
                .fontSize(14).fontColor(this.palette().muted)
            }
            if (this.installedVersion) Text(`App ${this.installedVersion}`).fontSize(13).fontColor(this.palette().muted)
            ForEach(this.bookmarks.filter((item: HubBookmark) => item.origin !== this.hubLine.peer), (item: HubBookmark) => {
              Column({ space: 8 }) {
                Text(item.name || item.origin.slice(8)).fontSize(17).fontWeight(FontWeight.Bold).fontColor(this.palette().foreground)
                Text(item.origin).fontSize(13).fontColor(this.palette().muted)
                Text((item.origin === this.origin ? this.hubLine.title + ' · ' : '其他 Hub · ') +
                  loginLabel(item))
                  .fontSize(13).fontColor(this.palette().muted)
                if (this.renaming === item.origin) {
                  TextInput({ text: this.alias, placeholder: '显示名称' }).maxLength(64)
                    .onChange((name: string) => { this.alias = name; })
                  Button('保存').onClick(() => this.changeBookmark(item, false))
                } else {
                  Row({ space: 8 }) {
                    Button(item.origin === this.origin ? '返回' : '进入此 Hub').backgroundColor(this.palette().accent)
                      .fontColor(this.palette().accentInk).onClick(() => {
                        this.draft = item.origin;
                        this.openAddress();
                      })
                    Button('重命名').backgroundColor(this.palette().raised).fontColor(this.palette().foreground)
                      .onClick(() => { this.renaming = item.origin; this.alias = item.name; })
                    if (item.origin !== this.origin) {
                      Button('移除').backgroundColor(this.palette().raised).fontColor(this.palette().danger)
                        .onClick(() => this.changeBookmark(item, true))
                    }
                  }
                }
              }.width('100%').padding(14).alignItems(HorizontalAlign.Start).backgroundColor(this.palette().panel).borderRadius(16)
            }, (item: HubBookmark) => JSON.stringify(item))
            Text('添加个人或共享 Hub').fontColor(this.palette().muted)
            TextInput({ text: this.draft, placeholder: 'HTTPS 地址或邀请链接' })
              .type(InputType.Normal).backgroundColor(this.palette().panel).fontColor(this.palette().foreground)
              .placeholderColor(this.palette().muted).onChange((value: string) => { this.draft = value; })
            Button('打开 Hub').backgroundColor(this.palette().accent).fontColor(this.palette().accentInk).onClick(() => this.openAddress())
            Button('扫码登录').backgroundColor(this.palette().raised).fontColor(this.palette().foreground).enabled(!this.scanning).onClick(() => { this.scan(); })
            Button('应用设置').backgroundColor(this.palette().raised).fontColor(this.palette().foreground)
              .onClick(() => this.openAppSettings())
            if (this.error) {
              Text(this.error).fontColor(this.palette().danger)
            }
          }.padding(20).width('100%')
        }.width('100%').layoutWeight(1)
      }
    }.width('100%').height('100%').backgroundColor(this.palette().background)
      .bindSheet($$this.showAppUpdates, this.appUpdatePanel(), {
        height: SheetSize.FIT_CONTENT, dragBar: false, showClose: false, backgroundColor: this.palette().panel
      })
  }

  @Builder
  hubPage() {
    Web({ src: this.source, controller: this.controller })
      .backgroundColor(this.palette().background)
      .darkMode(WebDarkMode.Auto)
      .forceDarkAccess(false)
      .javaScriptAccess(true)
      .domStorageAccess(true)
      .cacheMode(CacheMode.Online)
      .fileAccess(false)
      .mixedMode(MixedMode.None)
      .multiWindowAccess(false)
      .javaScriptProxy({ object: this.bridge, name: 'AgentTetherHarmony',
        methodList: ['requestNotifications', 'startDictation', 'finishDictation', 'cancelDictation', 'receiveAppUpdate', 'setAppearance', 'openAppSettings', 'switchPairedHub', 'openHubDirectory', 'reportOtaVersion', 'reportLogin'],
        controller: this.controller, permission: this.bridgePermission() })
      .javaScriptOnDocumentStart([{ script: 'window.AgentTetherShellAppearance = ' +
        shellAppearance(this.appearance, this.systemDark) + ';\n' +
        'window.AgentTetherHarmonyVersion = ' + JSON.stringify(this.installedVersion) +
        ';\n' + this.speechScript + '\n' + this.otaScript + '\n' + this.loginScript, scriptRules: [this.origin] }])
      .onControllerAttached(() => { this.attached = true; })
      .onLoadIntercept((event) => {
        if (!event) return true;
        const target = event.data.getRequestUrl();
        if (trustedNavigation(target, this.origin)) return false;
        // Legacy web menus use location.assign. Keep the old WebView locked
        // to its origin and require explicit confirmation in native UI.
        if (event.data.isMainFrame() && event.data.isRequestGesture() && this.trustedPage()) {
          const link = hubDestination(target, this.origin);
          if (link) this.confirmLink(link);
        }
        return true;
      })
      .onPageBegin((event) => {
        if (trustedNavigation(event.url, this.origin)) {
          this.dictation.cancelActive();
          if (this.channel === UpdateChannel.Internal) this.stopAppUpdateCheck();
          this.startLoading();
        }
      })
      .onPageEnd((event) => {
        if (trustedNavigation(event.url, this.origin)) {
          this.stopLoading();
          this.appearanceChanged();
          if (this.channel === UpdateChannel.Internal) this.checkAppUpdate(false);
        }
      })
      .onErrorReceive((event) => {
        if (event.request.isMainFrame() && trustedNavigation(event.request.getRequestUrl(), this.origin)) {
          this.reportNetworkError(event.error.getErrorCode());
        }
      })
      .onHttpErrorReceive((event) => {
        if (event.request.isMainFrame() && trustedNavigation(event.request.getRequestUrl(), this.origin)) {
          this.failLoading(`Hub 返回 HTTP ${event.response.getResponseCode()}。`);
        }
      })
      .onSslErrorEventReceive((event) => {
        event.handler.handleCancel();
        this.failLoading('Hub 的 HTTPS 证书未通过验证。请切换到手机信任的 HTTPS 地址。');
      })
      .layoutWeight(1)
      .width('100%')
  }
}
