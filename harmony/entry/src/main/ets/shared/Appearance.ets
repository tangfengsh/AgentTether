export interface ShellPalette {
  background: string;
  panel: string;
  raised: string;
  foreground: string;
  muted: string;
  accent: string;
  accentInk: string;
  selected: string;
  danger: string;
}

const light: ShellPalette = {
  background: '#f4f6f2', panel: '#ffffff', raised: '#edf1eb', foreground: '#17241f', muted: '#53685e',
  accent: '#126851', accentInk: '#ffffff', selected: '#e3f3e9', danger: '#ae3b35'
};
const dark: ShellPalette = {
  background: '#131a17', panel: '#1b2520', raised: '#25332c', foreground: '#eaf2ee', muted: '#acbfb5',
  accent: '#91ddbe', accentInk: '#10291e', selected: '#263d32', danger: '#ffb4ac'
};

export function validAppearance(value: string): boolean {
  return value === 'system' || value === 'light' || value === 'dark';
}

export function shellPalette(preference: string, systemDark: boolean): ShellPalette {
  return preference === 'dark' || (preference !== 'light' && systemDark) ? dark : light;
}

interface ShellAppearance {
  preference: string;
  system: string;
}

export function shellAppearance(preference: string, systemDark: boolean): string {
  const value: ShellAppearance = { preference: preference, system: systemDark ? 'dark' : 'light' };
  return JSON.stringify(value);
}
