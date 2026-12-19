import { Component, computed, inject } from '@angular/core';
import { ThemeStore, type ColorTheme, type Theme } from '@core/theme-store';
import { ToastStore } from '@core/toast-store';
import { Icon, type IconName } from '@shared/icon';

const MODES: { key: Theme; label: string; icon: IconName }[] = [
  { key: 'system', label: 'System', icon: 'monitor' },
  { key: 'light', label: 'Light', icon: 'sun' },
  { key: 'dark', label: 'Dark', icon: 'moon' },
];

/**
 * Appearance: System, Light or Dark, and a color theme for each of light and
 * dark. Every choice is previewed at once.
 */
@Component({
  selector: 'app-appearance-settings',
  imports: [Icon],
  template: `
    <div class="modes" role="radiogroup" aria-label="Appearance">
      @for (mode of modes; track mode.key) {
        <button
          type="button"
          role="radio"
          [attr.aria-checked]="theme.theme() === mode.key"
          (click)="chooseMode(mode.key)"
        >
          <app-icon [name]="mode.icon" [size]="14" /> {{ mode.label }}
        </button>
      }
    </div>

    <h3>Themes</h3>
    @for (group of groups(); track group.key) {
      <div class="group-label">
        <app-icon [name]="group.icon" [size]="13" /> {{ group.label }}
      </div>
      <div class="themes" role="radiogroup" [attr.aria-label]="group.label + ' theme'">
        @for (option of group.themes; track option.identifier) {
          <button
            type="button"
            role="radio"
            [attr.aria-checked]="group.selected === option.identifier"
            [title]="option.name"
            (click)="chooseColors(option)"
          >
            <span
              class="swatch"
              [style.background]="token(option, '--color-window')"
              [style.border-color]="token(option, '--color-border')"
            >
              <span class="dot" [style.background]="token(option, '--color-accent')"></span>
            </span>
            <span class="name">{{ option.name }}</span>
          </button>
        }
      </div>
    }
    <div class="row">
      <span class="hint grow">
        One theme for each appearance: switching between light and dark brings back the one
        chosen.
      </span>
      <button
        type="button"
        class="button small"
        [disabled]="isDefault()"
        (click)="restore()"
      >
        Restore defaults
      </button>
    </div>
  `,
  styleUrl: './settings-card.css',
  styles: `
    .modes {
      display: inline-flex;
      align-self: flex-start;
      gap: 2px;
      padding: 2px;
      border: 1px solid var(--color-border);
      border-radius: var(--radius-md);
      background: var(--color-toolbar);
    }
    .modes button {
      display: inline-flex;
      align-items: center;
      gap: 6px;
      height: 26px;
      padding: 0 10px;
      border: none;
      border-radius: calc(var(--radius-md) - 2px);
      background: transparent;
      color: var(--color-secondary);
      font-size: var(--text-base);
      cursor: pointer;
    }
    .modes button:hover {
      color: var(--color-ink);
    }
    .modes button[aria-checked='true'] {
      background: var(--color-raised);
      box-shadow: 0 1px 2px rgba(0, 0, 0, 0.12);
      color: var(--color-ink-strong);
      font-weight: 600;
    }
    .group-label {
      display: flex;
      align-items: center;
      gap: 5px;
      margin: 4px 3px 0;
      color: var(--color-secondary);
      font-size: var(--text-sm);
    }
    .themes {
      display: grid;
      grid-template-columns: repeat(auto-fill, minmax(150px, 1fr));
      gap: 8px;
    }
    .themes button {
      display: flex;
      align-items: center;
      gap: 8px;
      height: 36px;
      padding: 0 10px;
      border: 1px solid var(--color-border);
      border-radius: var(--radius-md);
      background: var(--color-raised);
      color: var(--color-ink);
      font-size: var(--text-base);
      text-align: left;
      cursor: pointer;
    }
    .themes button:hover {
      background: var(--color-hover);
    }
    .themes button[aria-checked='true'] {
      border-color: var(--color-accent);
      box-shadow: 0 0 0 1px var(--color-accent);
      font-weight: 600;
    }
    .swatch {
      display: inline-flex;
      flex: none;
      align-items: center;
      justify-content: center;
      width: 28px;
      height: 18px;
      border: 1px solid;
      border-radius: var(--radius-sm);
    }
    .dot {
      width: 8px;
      height: 8px;
      border-radius: 50%;
    }
    .name {
      overflow: hidden;
      text-overflow: ellipsis;
      white-space: nowrap;
    }
    .row {
      margin-top: 8px;
    }
  `,
})
export class AppearanceSettings {
  protected readonly theme = inject(ThemeStore);
  private readonly toasts = inject(ToastStore);
  protected readonly modes = MODES;

  protected readonly groups = computed(() => [
    {
      key: 'light',
      label: 'Light',
      icon: 'sun' as IconName,
      themes: this.theme.lightThemes(),
      selected: this.theme.lightTheme(),
    },
    {
      key: 'dark',
      label: 'Dark',
      icon: 'moon' as IconName,
      themes: this.theme.darkThemes(),
      selected: this.theme.darkTheme(),
    },
  ]);

  protected readonly isDefault = computed(
    () =>
      this.theme.theme() === 'system' &&
      this.theme.lightTheme() === 'dossier-light' &&
      this.theme.darkTheme() === 'dossier-dark',
  );

  protected token(theme: ColorTheme, name: string): string {
    return theme.tokens?.[name] ?? '';
  }

  protected chooseMode(mode: Theme): void {
    void this.theme.choose(mode).catch((error) => this.toasts.showFailure(error));
  }

  protected chooseColors(option: ColorTheme): void {
    void this.theme.chooseColors(option.identifier).catch((error) => this.toasts.showFailure(error));
  }

  protected restore(): void {
    void this.theme.restoreDefaults().catch((error) => this.toasts.showFailure(error));
  }
}
