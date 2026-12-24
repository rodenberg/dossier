import { Injectable, computed, signal } from '@angular/core';
import { Service as Settings } from '@backend/features/settings';
import type { Appearance, Theme as ColorTheme } from '@backend/features/settings';

/** System, Light or Dark. */
export type Theme = 'system' | 'light' | 'dark';

export type { ColorTheme };

const DEFAULT_LIGHT = 'dossier-light';
const DEFAULT_DARK = 'dossier-dark';

/**
 * Applies the appearance of this device to the document, with an immediate
 * preview: System, Light or Dark, and one color theme for each of light and
 * dark. Switching between light and dark brings back the theme chosen for it.
 */
@Injectable({ providedIn: 'root' })
export class ThemeStore {
  readonly theme = signal<Theme>('system');
  readonly lightTheme = signal(DEFAULT_LIGHT);
  readonly darkTheme = signal(DEFAULT_DARK);
  readonly themes = signal<ColorTheme[]>([]);
  readonly lightThemes = computed(() =>
    this.themes().filter((theme) => theme.appearance === 'light'),
  );
  readonly darkThemes = computed(() =>
    this.themes().filter((theme) => theme.appearance === 'dark'),
  );

  private readonly systemDark = window.matchMedia('(prefers-color-scheme: dark)');
  private appliedTokens: string[] = [];

  constructor() {
    // Under System, follow the Mac when it switches between light and dark.
    this.systemDark.addEventListener('change', () => this.applyColors());
  }

  async load(): Promise<void> {
    const [appearance, themes] = await Promise.all([Settings.Appearance(), Settings.Themes()]);
    this.themes.set(themes ?? []);
    this.apply(appearance);
  }

  async choose(theme: Theme): Promise<void> {
    const previous = this.snapshot();
    this.apply({ ...previous, theme });
    try {
      this.apply(await Settings.SetTheme(theme));
    } catch (error) {
      // A failed save restores the last saved control.
      this.apply(previous);
      throw error;
    }
  }

  async chooseColors(identifier: string): Promise<void> {
    const previous = this.snapshot();
    const chosen = this.themes().find((theme) => theme.identifier === identifier);
    if (!chosen) {
      return;
    }
    this.apply(
      chosen.appearance === 'dark'
        ? { ...previous, darkTheme: identifier }
        : { ...previous, lightTheme: identifier },
    );
    try {
      this.apply(await Settings.SetColorTheme(identifier));
    } catch (error) {
      this.apply(previous);
      throw error;
    }
  }

  async restoreDefaults(): Promise<void> {
    this.apply(await Settings.RestoreAppearanceDefaults());
  }

  /** Whether the document currently shows the dark appearance. */
  isDark(): boolean {
    const theme = this.theme();
    return theme === 'dark' || (theme === 'system' && this.systemDark.matches);
  }

  private snapshot(): Appearance {
    return { theme: this.theme(), lightTheme: this.lightTheme(), darkTheme: this.darkTheme() };
  }

  private apply(appearance: Appearance): void {
    this.theme.set(appearance.theme as Theme);
    this.lightTheme.set(appearance.lightTheme || DEFAULT_LIGHT);
    this.darkTheme.set(appearance.darkTheme || DEFAULT_DARK);
    const root = document.documentElement;
    if (appearance.theme === 'light' || appearance.theme === 'dark') {
      root.setAttribute('data-theme', appearance.theme);
    } else {
      root.removeAttribute('data-theme');
    }
    this.applyColors();
  }

  /**
   * Sets the tokens of the color theme of the current appearance on the
   * document. Tokens a theme leaves out fall back to the stylesheet.
   */
  private applyColors(): void {
    const style = document.documentElement.style;
    for (const token of this.appliedTokens) {
      style.removeProperty(token);
    }
    const identifier = this.isDark() ? this.darkTheme() : this.lightTheme();
    const theme = this.themes().find((candidate) => candidate.identifier === identifier);
    const tokens = Object.entries(theme?.tokens ?? {}).filter(
      (entry): entry is [string, string] =>
        entry[0].startsWith('--color-') && typeof entry[1] === 'string',
    );
    for (const [token, value] of tokens) {
      style.setProperty(token, value);
    }
    this.appliedTokens = tokens.map(([token]) => token);
  }
}
