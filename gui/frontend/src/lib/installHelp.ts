// How to install fss, per system (docs/install.md). No runtime imports, so `npm test` loads it.

export interface InstallCommand { label: string; command: string }

const BREW: InstallCommand = { label: 'Homebrew', command: 'brew install anastylosis/tap/fss' };

/** os is Go's GOOS, from Status.os. */
export function installCommands(os: string): InstallCommand[] {
  switch (os) {
    case 'darwin': return [BREW];
    case 'linux': return [{ label: 'Arch (AUR)', command: 'yay -S fss' }, BREW];
    default: return [];
  }
}

export function downloadHint(os: string): string {
  switch (os) {
    case 'windows': return 'Unpack fss.exe from the Windows zip into the same folder as this app.';
    case 'darwin': return 'Unpack the darwin file, then point the app to it with Choose fss…';
    case 'linux': return 'A .deb or .rpm package, or an archive to unpack next to this app.';
    default: return 'Unpack it, then point the app to it with Choose fss…';
  }
}
