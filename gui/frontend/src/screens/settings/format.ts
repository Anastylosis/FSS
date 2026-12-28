import type { LibrarySettings, Status } from '../../lib/api/settings';

export function sourceLabel(source: string): string {
  switch (source) {
    case 'setting': return 'The copy you chose';
    case 'bundled': return 'The copy that came with this app';
    case 'path': return 'Found on this computer';
    default: return 'Unknown';
  }
}

export function methodLabel(method: string): string {
  switch (method) {
    case 'homebrew': return 'Homebrew';
    case 'deb': return 'a .deb package';
    case 'rpm': return 'an .rpm package';
    case 'aur': return 'the Arch User Repository';
    case 'docker': return 'Docker';
    default: return 'another tool';
  }
}

export function delayText(d: LibrarySettings['delay']): string {
  if (d.state === 'unreadable') return 'Could not read';
  if (d.state === 'absent') return '500 ms (fss default)';
  return d.value === 0 ? 'No delay' : `${d.value} ms`;
}

export function outputText(o: LibrarySettings['output']): string {
  if (o.state === 'unreadable') return 'Could not read';
  if (o.state === 'absent') return 'JSON files (fss default)';
  const names = (o.values ?? []).map((v) => v.toUpperCase());
  if (names.length === 0) return 'Nothing chosen';
  return names.join(' and ') + ' files';
}

export function databaseText(d: LibrarySettings['database']): string {
  switch (d.state) {
    case 'unreadable': return 'Could not read';
    case 'absent': return 'Not set. Studios are kept as files.';
    case 'off': return 'Off. Studios are kept as files.';
    case 'default': return 'On, in the standard location';
    default: return `On, at ${d.path}`;
  }
}

const isAbs = (p: string) => p.startsWith('/') || /^[A-Za-z]:[\\/]/.test(p) || p.startsWith('\\\\');

export function outDirText(t: LibrarySettings['outDir']): string {
  if (t.state === 'unreadable') return 'Could not read';
  if (t.state === 'absent' || !t.value) return 'Not chosen yet';
  if (t.value === '.' || !isAbs(t.value)) return `${t.value} (not a fixed folder yet)`;
  return t.value;
}

export function compatText(st: Status): string {
  const f = st.fss;
  if (!f) return '';
  if (st.formatSupported) return 'Works with this app';
  return f.formatVersion < st.minFormatVersion ? 'Too old for this app' : 'Newer than this app understands';
}
