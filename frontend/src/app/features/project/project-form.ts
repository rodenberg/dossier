import { Component, computed, inject, input, signal } from '@angular/core';
import type { Project } from '@backend/domain';
import type { ProjectInput } from '@backend/features/catalog';
import { ApplicationService } from '@backend/app';
import { Service as Confluence } from '@backend/features/confluence';
import { Service as Tickets } from '@backend/features/tickets';
import { CatalogStore } from '@core/catalog-store';
import { entityTree, indented } from '@core/entity-tree';
import { Autofocus } from '@shared/autofocus';
import { Icon } from '@shared/icon';
import { IconUpload, type UploadedIcon } from '@shared/icon-upload';
import { ProjectTile } from '@shared/project-tile';
import { SwatchPicker } from '@shared/swatch-picker';
import { TagInput } from '@shared/tag-input';

const NEW_ENTITY = '__new__';
const DEFAULT_COLOR = '#087565';

/** One custom property row of the form. */
interface CustomRow {
  key: string;
  text: string;
  /** The value as stored, kept when the text was not edited. */
  original: unknown;
  edited: boolean;
}

function customText(value: unknown): string {
  return Array.isArray(value) ? value.join(', ') : String(value ?? '');
}

/** Reads text back into a scalar: yes/no, a number, or the text itself. */
function customValue(text: string): unknown {
  const trimmed = text.trim();
  if (trimmed === 'true' || trimmed === 'false') {
    return trimmed === 'true';
  }
  if (trimmed !== '' && !Number.isNaN(Number(trimmed)) && /^-?\d+(\.\d+)?$/.test(trimmed)) {
    return Number(trimmed);
  }
  return trimmed;
}

/**
 * The fields of a project, shared by the New project dialog and the
 * Properties sheet. Inline entity and tag drafts are created only when
 * the form is submitted.
 */
@Component({
  selector: 'app-project-form',
  imports: [Icon, IconUpload, SwatchPicker, TagInput, ProjectTile, Autofocus],
  template: `
    <div>
      <label class="label" for="project-name">{{
        existing() ? 'Display name' : 'Project name'
      }}</label>
      @if (existing()) {
        <input
          id="project-name"
          class="field"
          [class.invalid]="nameProblem()"
          [value]="name()"
          (input)="setName($any($event.target).value)"
        />
      } @else {
        <input
          id="project-name"
          class="field"
          autofocus
          [class.invalid]="nameProblem()"
          [value]="name()"
          (input)="setName($any($event.target).value)"
        />
      }
      @if (nameProblem()) {
        <p class="error-text" role="alert">{{ nameProblem() }}</p>
      }
    </div>

    <div class="entity-row">
      <div class="grow">
        <label class="label" for="project-entity">Entity</label>
        <div class="select">
          @if (entity(); as chosen) {
            <app-project-tile
              [initial]="chosen.name.charAt(0).toUpperCase()"
              [color]="chosen.color"
              [iconAddress]="chosen.iconAddress"
              [size]="18"
            />
          }
          <select id="project-entity" class="field" (change)="setEntity($any($event.target).value)">
            <option value="" [selected]="entityId() === ''">Unassigned</option>
            @for (node of entityOptions(); track node.entity.id) {
              @let option = node.entity;
              <option [value]="option.id" [selected]="entityId() === option.id">
                {{ indented(node) }}{{ option.isDefault ? ' (default)' : '' }}
              </option>
            }
            <option [value]="newEntityValue" [selected]="entityId() === newEntityValue">
              Add entity…
            </option>
          </select>
          <app-icon class="caret" name="chevronDown" [size]="12" />
        </div>
      </div>
      <label class="check">
        <input
          type="checkbox"
          [checked]="personal()"
          (change)="personal.set($any($event.target).checked); touch()"
        />
        Personal
      </label>
    </div>
    @if (entityId() === newEntityValue) {
      <div>
        <label class="label" for="new-entity">New entity name</label>
        <input
          id="new-entity"
          class="field"
          [value]="newEntityName()"
          (input)="newEntityName.set($any($event.target).value); touch()"
        />
      </div>
    }

    <div>
      <label class="label" for="project-tags">Tags</label>
      <app-tag-input
        fieldId="project-tags"
        prefix="@"
        [value]="tags()"
        [known]="catalog.tags()"
        (changed)="tags.set($event); touch()"
      />
    </div>

    <div class="color-row">
      <div>
        <span class="label">Color</span>
        <app-swatch-picker
          [value]="color()"
          [swatches]="catalog.swatches()"
          [fallback]="inheritedColor()"
          (changed)="color.set($event); touch()"
        />
      </div>
      <app-icon-upload [address]="iconAddress()" (changed)="setIcon($event)" />
    </div>

    <button
      type="button"
      class="more"
      [attr.aria-expanded]="moreOpen()"
      (click)="moreOpen.set(!moreOpen())"
    >
      More properties <app-icon [name]="moreOpen() ? 'chevronDown' : 'chevronRight'" [size]="12" />
    </button>
    @if (moreOpen()) {
      <div class="grid">
        <div>
          <label class="label" for="project-status">Status</label>
          <select
            id="project-status"
            class="field"
            (change)="status.set($any($event.target).value); touch()"
          >
            @for (option of statuses; track option.value) {
              <option [value]="option.value" [selected]="status() === option.value">
                {{ option.label }}
              </option>
            }
          </select>
        </div>
        <div>
          <label class="label" for="project-priority">Priority</label>
          <select
            id="project-priority"
            class="field"
            (change)="priority.set($any($event.target).value); touch()"
          >
            <option value="" [selected]="priority() === ''">None</option>
            <option value="high" [selected]="priority() === 'high'">High</option>
            <option value="medium" [selected]="priority() === 'medium'">Medium</option>
            <option value="low" [selected]="priority() === 'low'">Low</option>
          </select>
        </div>
        <div>
          <label class="label" for="project-ticket">Ticket</label>
          <input
            id="project-ticket"
            class="field"
            placeholder="ES-785"
            [disabled]="!ticketed()"
            [attr.aria-describedby]="ticketed() ? null : 'project-ticket-hint'"
            [value]="ticket()"
            (input)="ticket.set($any($event.target).value); touch()"
          />
          @if (!ticketed()) {
            <p id="project-ticket-hint" class="muted">
              Register a ticket system for the entity under Settings, Entities.
            </p>
          }
        </div>
        <div class="wide">
          <label class="label" for="project-repo">Code folder</label>
          <div class="with-button">
            <input
              id="project-repo"
              class="field"
              placeholder="~/Work/example"
              [value]="repo()"
              (input)="repo.set($any($event.target).value); touch()"
            />
            <button type="button" class="button small" (click)="chooseCode()">Choose…</button>
          </div>
        </div>
        <div>
          <label class="label" for="project-confluence">Confluence space</label>
          <input
            id="project-confluence"
            class="field"
            placeholder="ENG"
            [disabled]="!documented()"
            [attr.aria-describedby]="documented() ? null : 'project-confluence-hint'"
            [value]="confluence()"
            (input)="confluence.set($any($event.target).value); touch()"
          />
          @if (!documented()) {
            <p id="project-confluence-hint" class="muted">
              Register Confluence for the entity under Settings, Entities.
            </p>
          }
        </div>
      </div>
      <div>
        <label class="label" for="project-aliases">Aliases, separated by commas</label>
        <input
          id="project-aliases"
          class="field"
          placeholder="Annual plan"
          [value]="aliases()"
          (input)="aliases.set($any($event.target).value); touch()"
        />
      </div>
      <div>
        <span class="label">Custom properties</span>
        @for (row of custom(); track $index; let index = $index) {
          <div class="custom-row">
            <input
              class="field"
              aria-label="Property name"
              placeholder="name"
              [value]="row.key"
              (input)="editCustom(index, 'key', $any($event.target).value)"
            />
            <input
              class="field"
              aria-label="Property value"
              placeholder="value"
              [value]="row.text"
              (input)="editCustom(index, 'text', $any($event.target).value)"
            />
            <button
              type="button"
              class="button quiet small"
              aria-label="Remove property"
              (click)="removeCustom(index)"
            >
              <app-icon name="close" [size]="12" />
            </button>
          </div>
        }
        <button type="button" class="button small" (click)="addCustom()">
          <app-icon name="plus" [size]="12" /> Add property
        </button>
      </div>
    }
  `,
  styles: `
    .wide {
      grid-column: 1 / -1;
    }
    .with-button input {
      flex: 1;
      min-width: 0;
    }
    .with-button {
      display: flex;
      align-items: center;
      gap: 6px;
    }
    :host {
      display: flex;
      flex-direction: column;
      gap: var(--space-4);
    }
    p {
      margin: 3px 0 0;
    }
    .entity-row {
      display: flex;
      align-items: flex-end;
      gap: 16px;
    }
    .grow {
      flex: 1;
      min-width: 0;
    }
    .select {
      position: relative;
      display: flex;
      align-items: center;
    }
    .select app-project-tile {
      position: absolute;
      left: 8px;
      pointer-events: none;
    }
    /* The native macOS style ignores padding, so the tile would cover the name. */
    .select select {
      appearance: none;
      padding-right: 28px;
    }
    .select app-project-tile + select {
      padding-left: 34px;
    }
    .caret {
      position: absolute;
      right: 9px;
      color: var(--color-secondary);
      pointer-events: none;
    }
    .check {
      display: inline-flex;
      align-items: center;
      gap: 8px;
      height: 28px;
      font-size: var(--text-md);
      cursor: pointer;
    }
    .check input {
      width: 14px;
      height: 14px;
      accent-color: var(--color-accent);
    }
    .color-row {
      display: flex;
      flex-wrap: wrap;
      align-items: flex-end;
      justify-content: space-between;
      gap: 12px;
    }
    .more {
      display: inline-flex;
      align-items: center;
      align-self: flex-start;
      gap: 6px;
      padding: 3px 0;
      border: none;
      background: none;
      color: var(--color-accent);
      font-weight: 600;
      cursor: pointer;
    }
    .grid {
      display: grid;
      grid-template-columns: 1fr 1fr;
      gap: var(--space-4);
    }
    .custom-row {
      display: grid;
      grid-template-columns: 1fr 1.4fr auto;
      gap: 6px;
      margin-bottom: 6px;
    }
  `,
})
export class ProjectForm {
  protected readonly indented = indented;
  protected readonly entityOptions = computed(() => entityTree(this.catalog.activeEntities()));
  /** The project being edited; absent for a new project. */
  readonly existing = input<Project | undefined>(undefined);
  /** The problem of the name, shown under its field. */
  readonly nameProblem = input('');
  protected readonly catalog = inject(CatalogStore);
  protected readonly newEntityValue = NEW_ENTITY;
  protected readonly statuses = [
    { value: 'potential', label: 'Potential' },
    { value: 'active', label: 'Active' },
    { value: 'on-hold', label: 'On hold' },
    { value: 'done', label: 'Done' },
    { value: 'archived', label: 'Archived' },
  ];

  readonly name = signal('');
  protected readonly entityId = signal('');
  protected readonly newEntityName = signal('');
  protected readonly personal = signal(false);
  protected readonly tags = signal<string[]>([]);
  protected readonly color = signal('');
  protected readonly iconId = signal('');
  protected readonly iconAddress = signal('');
  protected readonly status = signal('active');
  protected readonly priority = signal('');
  protected readonly ticket = signal('');
  protected readonly repo = signal('');
  protected readonly confluence = signal('');
  /** The entities that have a Confluence site. */
  private readonly confluenceEntities = signal<string[]>([]);
  protected readonly documented = computed(() =>
    this.confluenceEntities().includes(this.entityId()),
  );
  /** The entities that have a ticket system. */
  private readonly ticketEntities = signal<string[]>([]);
  protected readonly ticketed = computed(() => this.ticketEntities().includes(this.entityId()));
  protected readonly aliases = signal('');
  protected readonly custom = signal<CustomRow[]>([]);
  protected readonly moreOpen = signal(false);
  /** Whether anything was changed since the form opened. */
  readonly dirty = signal(false);
  private loaded = false;

  protected readonly entity = computed(() =>
    this.catalog.entities().find((entity) => entity.id === this.entityId()),
  );
  /** Colour defaults to the entity colour, or teal. */
  protected readonly inheritedColor = computed(() => this.entity()?.color ?? DEFAULT_COLOR);

  /** Fills the form: from a project, or with the defaults of a new one. */
  load(updated?: Project): void {
    if (this.loaded && !updated) {
      return;
    }
    this.loaded = true;
    const project = updated ?? this.existing();
    this.dirty.set(false);
    if (!project) {
      // The default entity is selected; personal starts off.
      this.entityId.set(this.catalog.defaultEntity()?.id ?? '');
      return;
    }
    this.name.set(project.displayName);
    this.entityId.set(project.entity?.id ?? '');
    this.personal.set(project.personal);
    this.tags.set((project.tags ?? []).map((tag) => tag.label));
    this.color.set(project.explicitColor);
    this.iconId.set(project.iconId);
    this.iconAddress.set(project.iconAddress);
    this.status.set(project.status);
    this.priority.set(project.priority);
    this.ticket.set(project.ticket);
    this.repo.set(project.repo);
    this.confluence.set(project.confluence);
    this.aliases.set((project.aliases ?? []).join(', '));
    this.custom.set(
      Object.entries(project.custom ?? {}).map(([key, value]) => ({
        key,
        text: customText(value),
        original: value,
        edited: false,
      })),
    );
  }

  constructor() {
    queueMicrotask(() => this.load());
    void Confluence.Entities().then((entities) => this.confluenceEntities.set(entities ?? []));
    void Tickets.Entities().then((entities) => this.ticketEntities.set(entities ?? []));
  }

  protected touch(): void {
    this.dirty.set(true);
  }

  protected setName(value: string): void {
    this.name.set(value);
    this.touch();
  }

  protected async chooseCode(): Promise<void> {
    const chosen = await ApplicationService.ChooseFolder('Choose the code folder', '');
    if (chosen) {
      this.repo.set(chosen);
      this.touch();
    }
  }

  protected setEntity(value: string): void {
    this.entityId.set(value);
    this.touch();
  }

  protected setIcon(icon: UploadedIcon): void {
    this.iconId.set(icon.id);
    this.iconAddress.set(icon.address);
    this.touch();
  }

  protected addCustom(): void {
    this.custom.update((rows) => [...rows, { key: '', text: '', original: '', edited: true }]);
    this.touch();
  }

  protected removeCustom(index: number): void {
    this.custom.update((rows) => rows.filter((_, position) => position !== index));
    this.touch();
  }

  protected editCustom(index: number, field: 'key' | 'text', value: string): void {
    this.custom.update((rows) =>
      rows.map((row, position) =>
        position === index
          ? { ...row, [field]: value, edited: row.edited || field === 'text' }
          : row,
      ),
    );
    this.touch();
  }

  /** The form as the backend takes it. */
  value(): ProjectInput {
    const custom: Record<string, unknown> = {};
    for (const row of this.custom()) {
      const key = row.key.trim();
      if (key !== '') {
        custom[key] = row.edited ? customValue(row.text) : row.original;
      }
    }
    const adding = this.entityId() === NEW_ENTITY && this.newEntityName().trim() !== '';
    return {
      name: this.name().trim(),
      entityId: this.entityId() === NEW_ENTITY ? '' : this.entityId(),
      newEntity: adding
        ? {
            id: '',
            name: this.newEntityName().trim(),
            orgKey: '',
            color: '',
            iconId: '',
            isDefault: false,
            parentId: '',
          }
        : null,
      personal: this.personal(),
      tags: this.tags(),
      color: this.color(),
      iconId: this.iconId(),
      status: this.status(),
      priority: this.priority(),
      ticket: this.ticket().trim(),
      repo: this.repo().trim(),
      confluence: this.confluence().trim(),
      aliases: this.aliases()
        .split(',')
        .map((alias) => alias.trim())
        .filter((alias) => alias !== ''),
      custom,
    };
  }
}
