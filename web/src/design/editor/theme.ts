// Monaco's theme from the kit's roles. Monaco takes colours as hex, and the
// theme's roles are written in the theme's own colour space, so each role is
// read off the element (getComputedStyle) and drawn into a 1×1 canvas, whose
// pixel gives it in sRGB. Defined once per scheme, at the editor's mount.
import type { MonacoApi } from './monacoSetup';

/** A CSS colour as six hex digits (no leading mark), through a canvas pixel; undefined where there is no canvas. */
export function cssColorHex(value: string): string | undefined {
  if (!value.trim() || typeof document === 'undefined') return undefined;
  const canvas = document.createElement('canvas');
  canvas.width = 1;
  canvas.height = 1;
  const ctx = canvas.getContext('2d', { willReadFrequently: true });
  if (!ctx) return undefined;
  ctx.fillStyle = value;
  ctx.fillRect(0, 0, 1, 1);
  const [r, g, b, a] = ctx.getImageData(0, 0, 1, 1).data;
  // a role that is see-through (transparent) has no colour of its own here: the caller's fallback role stands
  if (a !== 255) return undefined;
  return [r, g, b].map((n) => (n ?? 0).toString(16).padStart(2, '0')).join('');
}

const role = (el: Element, name: string) => cssColorHex(getComputedStyle(el).getPropertyValue(name));

/** The theme's name for the element's scheme, defined from its roles the first time it is asked for. */
export function kitTheme(m: MonacoApi, el: Element): string {
  const night = el.closest('[data-scheme="dark"]') !== null;
  const name = night ? 'arbor-kit-night' : 'arbor-kit-day';
  const hex = (n: string, fallback: string) => role(el, n) ?? fallback;
  const c = (n: string, fallback: string) => `#${hex(n, fallback)}`;
  const t = (n: string, fallback: string) => hex(n, fallback);
  m.editor.defineTheme(name, {
    base: night ? 'vs-dark' : 'vs',
    inherit: true,
    rules: [
      { token: 'string.key.json', foreground: t('--accent-ink', '000000') },
      { token: 'string.value.json', foreground: t('--ok-ink', '000000') },
      { token: 'number', foreground: t('--warn-ink', '000000') },
      { token: 'keyword.json', foreground: t('--warn-ink', '000000') },
      { token: 'delimiter', foreground: t('--ink-mute', '000000') },
    ],
    colors: {
      'editor.background': c('--paper', night ? '000000' : 'ffffff'),
      'editor.foreground': c('--ink', night ? 'ffffff' : '000000'),
      'editorGutter.background': c('--paper', night ? '000000' : 'ffffff'),
      'editor.lineHighlightBackground': c('--paper-soft', night ? '000000' : 'ffffff'),
      'editorLineNumber.foreground': c('--ink-mute', '808080'),
      'editorLineNumber.activeForeground': c('--ink-soft', '808080'),
      'editorCursor.foreground': c('--accent', '808080'),
      // the suggest and hover widgets: a lifted sheet of the paper, the selection the deeper paper, not Monaco's blue
      'editorWidget.background': c('--paper-float', night ? '000000' : 'ffffff'),
      'editorWidget.border': c('--rule', '808080'),
      'editorSuggestWidget.background': c('--paper-float', night ? '000000' : 'ffffff'),
      'editorSuggestWidget.border': c('--rule', '808080'),
      'editorSuggestWidget.foreground': c('--ink', night ? 'ffffff' : '000000'),
      'editorSuggestWidget.selectedBackground': c('--paper-deep', night ? '000000' : 'ffffff'),
      'editorSuggestWidget.selectedForeground': c('--ink', night ? 'ffffff' : '000000'),
      'editorSuggestWidget.selectedIconForeground': c('--ink', night ? 'ffffff' : '000000'),
      'editorSuggestWidget.highlightForeground': c('--accent-ink', '808080'),
      'editorSuggestWidget.focusHighlightForeground': c('--accent-ink', '808080'),
      'list.activeSelectionBackground': c('--paper-deep', night ? '000000' : 'ffffff'),
      'list.activeSelectionForeground': c('--ink', night ? 'ffffff' : '000000'),
      'list.hoverBackground': c('--paper-soft', night ? '000000' : 'ffffff'),
      'editorHoverWidget.background': c('--paper-float', night ? '000000' : 'ffffff'),
      'editorHoverWidget.border': c('--rule', '808080'),
      'editorHoverWidget.foreground': c('--ink', night ? 'ffffff' : '000000'),
    },
  });
  return name;
}
