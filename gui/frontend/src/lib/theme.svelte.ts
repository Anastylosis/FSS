export type ThemeChoice = 'system' | 'light' | 'dark';

const KEY = 'fss.theme';

function read(): ThemeChoice {
  try {
    const v = localStorage.getItem(KEY);
    if (v === 'light' || v === 'dark') return v;
  } catch {
    // storage can be blocked; fall back to the OS setting
  }
  return 'system';
}

function apply(choice: ThemeChoice) {
  const root = document.documentElement;
  if (choice === 'system') root.removeAttribute('data-theme');
  else root.setAttribute('data-theme', choice);
}

class Theme {
  choice = $state<ThemeChoice>(read());

  constructor() {
    apply(this.choice);
  }

  set(choice: ThemeChoice) {
    this.choice = choice;
    apply(choice);
    try {
      if (choice === 'system') localStorage.removeItem(KEY);
      else localStorage.setItem(KEY, choice);
    } catch {
      // not persisted; still applies for this session
    }
  }
}

export const theme = new Theme();
