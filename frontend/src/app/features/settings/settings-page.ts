import { LogsSettings } from './logs-settings';
import { AgentsSettings } from './agents-settings';
import { ModelsSettings } from './models-settings';
import { Component, inject } from '@angular/core';
import { Service as Settings } from '@backend/features/settings';
import { UiStore, type SettingsSection } from '@core/ui-store';
import { Icon, type IconName } from '@shared/icon';
import { AppearanceSettings } from './appearance-settings';
import { EntitiesSettings } from './entities-settings';
import { FilesSettings } from './files-settings';
import { GeneralSettings } from './general-settings';
import { TagsSettings } from './tags-settings';

interface SectionEntry {
  key: SettingsSection;
  label: string;
  icon: IconName;
  title: string;
  description: string;
}

const SECTIONS: SectionEntry[] = [
  {
    key: 'general',
    label: 'General',
    icon: 'sliders',
    title: 'General',
    description: 'Choose the dossier folder and where projects and captures live.',
  },
  {
    key: 'files',
    label: 'Files and indexing',
    icon: 'tree',
    title: 'Files and indexing',
    description: 'Choose what appears in this dossier and how files are processed.',
  },
  {
    key: 'entities',
    label: 'Entities',
    icon: 'buildings',
    title: 'Entities',
    description: 'Entities that projects belong to. One can sit inside another.',
  },
  {
    key: 'tags',
    label: 'Tags',
    icon: 'tag',
    title: 'Tags',
    description: 'Keep the shared tags that projects carry into their folders.',
  },
  {
    key: 'models',
    label: 'Models',
    icon: 'command',
    title: 'Models',
    description: 'Choose the models that answer questions and process rules.',
  },
  {
    key: 'agents',
    label: 'agents.md',
    icon: 'edit',
    title: 'agents.md',
    description: 'Instructions for agents, kept at the root of the dossier folder.',
  },
  {
    key: 'logs',
    label: 'Logs',
    icon: 'clock',
    title: 'Logs',
    description: 'What was indexed, filed, moved and removed in the last 90 days.',
  },
  {
    key: 'appearance',
    label: 'Appearance',
    icon: 'palette',
    title: 'Appearance',
    description: 'Light or dark, and the color theme for each, on this Mac.',
  },
];

/**
 * Settings: a modal page with the sections on the left and one scrolling
 * column on the right. Each section has a title, one sentence about its
 * effect and a Close control; a back arrow above the sections also returns
 * to the dossier.
 */
@Component({
  selector: 'app-settings-page',
  imports: [
    Icon,
    GeneralSettings,
    FilesSettings,
    EntitiesSettings,
    TagsSettings,
    ModelsSettings,
    AgentsSettings,
    LogsSettings,
    AppearanceSettings,
  ],
  host: { '(document:keydown.escape)': 'onEscape($event)' },
  template: `
    <div class="window-handle"></div>
    <nav aria-label="Settings sections">
      <div class="nav-header">
        <button
          type="button"
          class="back"
          aria-label="Back to dossier"
          title="Back to dossier (Escape)"
          (click)="close()"
        >
          <app-icon name="left" [size]="15" />
        </button>
        <h1>Settings</h1>
      </div>
      @for (section of sections; track section.key) {
        <button
          type="button"
          [class.active]="ui.settingsSection() === section.key"
          [attr.aria-current]="ui.settingsSection() === section.key ? 'page' : null"
          (click)="open(section.key)"
        >
          <app-icon [name]="section.icon" [size]="15" /> {{ section.label }}
        </button>
      }
    </nav>
    <main
      class="scroll"
      role="dialog"
      aria-modal="true"
      [attr.aria-label]="current().title + ' settings'"
    >
      <div class="column" [class.wide]="ui.settingsSection() === 'agents'">
        <header>
          <div>
            <h2>{{ current().title }}</h2>
            <p class="muted">{{ current().description }}</p>
          </div>
          <button type="button" class="button quiet" (click)="close()">
            <app-icon name="close" [size]="14" /> Close
          </button>
        </header>
        @switch (ui.settingsSection()) {
          @case ('general') {
            <app-general-settings />
          }
          @case ('files') {
            <app-files-settings />
          }
          @case ('entities') {
            <app-entities-settings />
          }
          @case ('tags') {
            <app-tags-settings />
          }
          @case ('models') {
            <app-models-settings />
          }
          @case ('agents') {
            <app-agents-settings />
          }
          @case ('logs') {
            <app-logs-settings />
          }
          @case ('appearance') {
            <app-appearance-settings />
          }
        }
      </div>
    </main>
  `,
  styles: `
    :host {
      position: fixed;
      inset: var(--title-bar-height) 0 0 0;
      z-index: 70;
      display: flex;
      border-top: 1px solid var(--color-border);
      background: var(--color-paper);
    }
    .window-handle {
      position: fixed;
      inset: 0 0 auto 0;
      height: var(--title-bar-height);
      --wails-draggable: drag;
    }
    nav {
      display: flex;
      flex: none;
      flex-direction: column;
      gap: 2px;
      width: 192px;
      padding: 16px 10px;
      border-right: 1px solid var(--color-border);
    }
    .nav-header {
      display: flex;
      align-items: center;
      gap: 4px;
      margin: 0 0 12px;
    }
    h1 {
      margin: 0;
      font-size: 16px;
    }
    nav .nav-header .back {
      justify-content: center;
      width: 28px;
      height: 28px;
      padding: 0;
    }
    nav .nav-header .back app-icon {
      color: var(--color-ink);
    }
    nav button {
      display: flex;
      align-items: center;
      gap: 10px;
      height: 30px;
      padding: 0 10px;
      border: none;
      border-radius: var(--radius-md);
      background: transparent;
      color: var(--color-ink);
      font-size: var(--text-md);
      text-align: left;
      cursor: pointer;
    }
    nav button:hover {
      background: var(--color-hover);
    }
    nav button.active {
      background: var(--color-selection);
      font-weight: 600;
    }
    nav app-icon {
      color: var(--color-secondary);
    }
    nav button.active app-icon {
      color: var(--color-accent);
    }
    main {
      flex: 1;
      min-width: 0;
    }
    .column {
      max-width: 576px;
      margin: 0 auto;
      padding: 22px 26px 52px;
    }
    .column.wide {
      max-width: 960px;
    }
    header {
      display: flex;
      align-items: flex-start;
      justify-content: space-between;
      gap: 12px;
      margin-bottom: 16px;
      padding-bottom: 16px;
      border-bottom: 1px solid var(--color-border);
    }
    h2 {
      margin: 0;
      font-size: 19px;
    }
    header p {
      margin: 5px 0 0;
    }
  `,
})
export class SettingsPage {
  protected readonly ui = inject(UiStore);
  protected readonly sections = SECTIONS;
  private readonly opener = document.activeElement as HTMLElement | null;

  protected current(): SectionEntry {
    return SECTIONS.find((section) => section.key === this.ui.settingsSection()) ?? SECTIONS[0];
  }

  constructor() {
    // Settings opens on the last section used.
    void Settings.Layout().then((layout) => {
      const last = layout.settingsSection as SettingsSection;
      if (
        this.ui.settingsSection() === 'general' &&
        SECTIONS.some((section) => section.key === last)
      ) {
        this.ui.settingsSection.set(last);
      }
    });
  }

  protected open(section: SettingsSection): void {
    this.ui.settingsSection.set(section);
    void Settings.Layout().then((layout) =>
      Settings.SaveLayout({ ...layout, settingsSection: section }),
    );
  }

  protected close(): void {
    this.ui.settingsSection.set(undefined);
    this.opener?.focus();
  }

  protected onEscape(event: Event): void {
    if (!event.defaultPrevented) {
      event.preventDefault();
      this.close();
    }
  }
}
