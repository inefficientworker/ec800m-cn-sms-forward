// Implements dark-mode-toggle guidance:
// - Keeps <meta name="color-scheme"> synchronized with localStorage
// - Toggles opposite of currently rendered scheme; removes override when matching system
// - Syncs changes across tabs via storage event

const STORAGE_KEY = 'color-scheme';

function getMeta(): HTMLMetaElement | null {
  return document.querySelector('meta[name="color-scheme"]');
}

function getSystemScheme(): 'light' | 'dark' {
  return window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light';
}

function readStoredScheme(): 'light' | 'dark' | null {
  try {
    const val = localStorage.getItem(STORAGE_KEY);
    return val === 'light' || val === 'dark' ? val : null;
  } catch {
    return null;
  }
}

function applyMeta(scheme: 'light' | 'dark' | null): void {
  const meta = getMeta();
  if (meta) {
    meta.content = scheme ?? 'light dark';
  }
}

export function initThemeToggle(button: HTMLButtonElement): void {
  applyMeta(readStoredScheme());

  button.addEventListener('click', () => {
    const stored = readStoredScheme();
    const system = getSystemScheme();
    const current = stored ?? system;
    const target: 'light' | 'dark' = current === 'dark' ? 'light' : 'dark';

    try {
      if (target === system) {
        localStorage.removeItem(STORAGE_KEY);
        applyMeta(null);
      } else {
        localStorage.setItem(STORAGE_KEY, target);
        applyMeta(target);
      }
    } catch {
      applyMeta(target);
    }
  });

  window.addEventListener('storage', (e) => {
    if (e.key === STORAGE_KEY) {
      applyMeta(readStoredScheme());
    }
  });
}
