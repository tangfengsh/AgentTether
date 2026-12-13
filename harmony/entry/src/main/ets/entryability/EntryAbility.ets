import { Configuration, ConfigurationConstant, UIAbility, Want } from '@kit.AbilityKit';
import { window } from '@kit.ArkUI';
import { notificationPath } from '../shared/Routes';

export default class EntryAbility extends UIAbility {
  onCreate(want: Want): void {
    this.onConfigurationUpdate(this.context.config);
    this.consumeNotification(want);
  }

  onConfigurationUpdate(config: Configuration): void {
    AppStorage.setOrCreate('agenttetherSystemDark', config.colorMode === ConfigurationConstant.ColorMode.COLOR_MODE_DARK);
  }

  onNewWant(want: Want): void {
    this.consumeNotification(want);
  }

  onWindowStageCreate(stage: window.WindowStage): void {
    stage.loadContent('pages/Index');
  }

  private consumeNotification(want: Want): void {
    const session = want.parameters?.['sessionId'];
    const approval = want.parameters?.['approvalId'];
    if (typeof session !== 'string') {
      return;
    }
    const path = notificationPath(session, typeof approval === 'string' ? approval : '');
    if (path) {
      AppStorage.setOrCreate('agenttetherPushRoute', path);
    }
  }
}
