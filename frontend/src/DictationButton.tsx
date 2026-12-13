export type DictationButtonProps = {
  disabled: boolean;
  sendTarget: string;
  onDictated: (text: string, send: boolean) => void;
  onError: (message: string) => void;
};

export default function DictationButton(_props: DictationButtonProps) {
  return null;
}
