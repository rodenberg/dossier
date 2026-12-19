import { Component, computed, inject, signal } from '@angular/core';
import { ApplicationService } from '@backend/app';
import { Service as Workspace } from '@backend/features/workspace';
import type {
  Preview,
  ProjectCandidate,
  RecentRoot,
  SetupRequest,
} from '@backend/features/workspace';
import { readFailure } from '@core/runtime/failure';
import { ToastStore } from '@core/toast-store';
import { UiStore } from '@core/ui-store';
import { WorkspaceStore } from '@core/workspace-store';
import { Icon } from '@shared/icon';
import { Toggle } from '@shared/toggle';

/**
 * First launch and switching dossiers. Choose dossier opens the native
 * folder picker; the folder is then inspected without writing, and the
 * review shows exactly what setup would do before anything is created.
 * A missing folder gets Retry and Choose another folder; it is never
 * replaced by a new one.
 */
@Component({
  selector: 'app-welcome',
  imports: [Icon, Toggle],
  template: `
    <div class="scroll surface">
      @if (!preview()) {
        <section class="card chooser">
          <app-icon class="mark" name="dossier" [size]="32" />
          <h1>{{ ui.chooserOpen() ? 'Switch dossier' : 'Choose a dossier' }}</h1>
          <p class="muted">
            A dossier is an ordinary folder of Markdown files and attachments. Nothing is imported
            or moved: the files stay where they are.
          </p>
          @if (missingRoot()) {
            <div class="notice" role="alert">
              <app-icon name="offline" [size]="15" />
              <div>
                <strong>{{ missingRoot() }}</strong>
                <span
                  >This folder is not available. It may be on a drive or a Dropbox folder that is
                  not mounted.</span
                >
              </div>
              <button type="button" class="button small" (click)="inspect(missingRoot())">
                Retry
              </button>
            </div>
          }
          <div class="row">
            <button type="button" class="button primary" [disabled]="busy()" (click)="choose()">
              <app-icon name="folderOpen" [size]="14" />
              {{ missingRoot() ? 'Choose another folder' : 'Choose dossier…' }}
            </button>
            @if (ui.chooserOpen()) {
              <button type="button" class="button" (click)="ui.chooserOpen.set(false)">
                Cancel
              </button>
            }
          </div>
          <label class="label" for="typed-path">Or type the folder path</label>
          <div class="row">
            <input
              id="typed-path"
              class="field"
              placeholder="~/Dropbox/dossier"
              [value]="typedPath()"
              (input)="typedPath.set($any($event.target).value)"
              (keydown.enter)="inspect(typedPath())"
            />
            <button
              type="button"
              class="button"
              [disabled]="busy() || !typedPath().trim()"
              (click)="inspect(typedPath())"
            >
              Inspect
            </button>
          </div>
          @if (failure()) {
            <p class="error-text" role="alert">{{ failure() }}</p>
          }
          @if (recents().length) {
            <h2 class="eyebrow">Recent dossiers</h2>
            <ul class="recents">
              @for (recent of recents(); track recent.path) {
                <li>
                  <button type="button" [disabled]="busy()" (click)="inspect(recent.path)">
                    <app-icon [name]="recent.available ? 'dossier' : 'offline'" [size]="15" />
                    <span class="name">{{ recent.name }}</span>
                    <span class="path">{{ recent.path }}</span>
                  </button>
                </li>
              }
            </ul>
          }
        </section>
      } @else {
        <section class="card review">
          <header>
            <h1>Review setup</h1>
            <p class="path-line" [attr.title]="preview()!.path">{{ preview()!.path }}</p>
            <div class="facts">
              <span class="chip"
                ><app-icon [name]="preview()!.readable ? 'passed' : 'failed'" [size]="13" />
                {{ preview()!.readable ? 'Readable' : 'Not readable' }}</span
              >
              <span class="chip"
                ><app-icon [name]="preview()!.writable ? 'passed' : 'lock'" [size]="13" />
                {{ preview()!.writable ? 'Writable' : 'Read-only' }}</span
              >
              @if (preview()!.empty) {
                <span class="chip">Empty folder</span>
              }
            </div>
          </header>

          @for (problem of preview()!.problems; track problem) {
            <div class="notice" role="alert">
              <app-icon name="warningCircle" [size]="15" />
              <div>
                <span>{{ problem }}</span>
              </div>
            </div>
          }

          <h2 class="eyebrow">Folders</h2>
          <div class="grid">
            <label for="projects-path">Projects</label>
            <div class="control">
              <input
                id="projects-path"
                class="field"
                list="folder-options"
                [value]="projectsPath()"
                (change)="setPath('projects', $any($event.target).value)"
              />
              <span class="muted">{{
                preview()!.projects.exists
                  ? 'Existing folder. Nothing is moved.'
                  : 'Will be created.'
              }}</span>
            </div>
            <label for="inbox-path">Inbox</label>
            <div class="control">
              <input
                id="inbox-path"
                class="field"
                list="folder-options"
                [value]="inboxPath()"
                (change)="setPath('inbox', $any($event.target).value)"
              />
              <span class="muted">{{
                preview()!.inbox.exists
                  ? 'Existing folder, reused. An "unknown" folder is added if missing.'
                  : 'Will be created with an "unknown" folder.'
              }}</span>
            </div>
            <label for="meetings-path">Central meetings</label>
            <div class="control">
              <div class="inline">
                <app-toggle
                  label="Route dated meetings to a central folder"
                  [checked]="meetingsEnabled()"
                  (changed)="toggleMeetings($event)"
                />
                @if (meetingsEnabled()) {
                  <input
                    id="meetings-path"
                    class="field"
                    list="folder-options"
                    [value]="meetingsPath()"
                    (change)="setPath('meetings', $any($event.target).value)"
                  />
                } @else {
                  <span class="muted">Off. Meetings are filed in their project folder.</span>
                }
              </div>
            </div>
            <label for="database-name">Dossier database</label>
            <div class="control">
              <input
                id="database-name"
                class="field"
                [value]="databaseName()"
                [readOnly]="!preview()!.database.needsAlternate"
                (change)="databaseName.set($any($event.target).value)"
              />
              @for (occupied of preview()!.database.occupied; track occupied.name) {
                <span class="muted">{{ occupied.name }} is left alone: {{ occupied.reason }}.</span>
              }
            </div>
          </div>
          <datalist id="folder-options">
            @for (folder of preview()!.folders; track folder) {
              <option [value]="folder"></option>
            }
          </datalist>

          <h2 class="eyebrow">Projects</h2>
          @if (candidates().length === 0) {
            <p class="muted">
              No project folders were found in "{{ projectsPath() }}". You can create projects after
              setup.
            </p>
          } @else {
            <p class="muted">
              Each selected folder becomes a project and gets a hidden "_.md" properties file.
              Deselect anything that is not a project.
            </p>
            <ul class="candidates">
              @for (candidate of candidates(); track candidate.path) {
                <li>
                  <label class="candidate">
                    <input
                      type="checkbox"
                      [checked]="selected().has(candidate.path)"
                      [disabled]="!!candidate.problem"
                      (change)="toggleCandidate(candidate.path)"
                    />
                    <span class="name">{{ candidate.name }}</span>
                    @if (candidate.group) {
                      <span class="chip small">{{ candidate.group }}</span>
                    }
                    <span class="muted">{{ describe(candidate) }}</span>
                  </label>
                  @if (candidate.problem) {
                    <p class="error-text">{{ candidate.problem }}</p>
                  }
                  @if (candidate.conversions?.length) {
                    <details>
                      <summary>Values taken from {{ candidate.homepage }}</summary>
                      <ul>
                        @for (conversion of candidate.conversions; track conversion.field) {
                          <li>
                            <code>{{ conversion.field }}</code>: {{ conversion.from }} →
                            {{ conversion.to || 'not imported' }}
                            @if (conversion.review) {
                              <em>(kept for review)</em>
                            }
                          </li>
                        }
                      </ul>
                    </details>
                  }
                </li>
              }
            </ul>
          }

          @if (preview()!.orgs?.length) {
            <h2 class="eyebrow">Companies</h2>
            <p class="muted">
              Org notes found in "orgs". Selected ones are imported as companies; the notes are not
              changed.
            </p>
            <ul class="candidates">
              @for (org of preview()!.orgs; track org.key) {
                <li>
                  <label class="candidate">
                    <input
                      type="checkbox"
                      [checked]="orgs().has(org.key)"
                      (change)="toggleOrg(org.key)"
                    />
                    <span class="name">{{ org.name }}</span>
                    <span class="muted">{{ org.path }}</span>
                  </label>
                </li>
              }
            </ul>
          }

          <h2 class="eyebrow">Hidden files</h2>
          <p class="muted">
            One pattern per line. Internal database, metadata and credential files are always
            hidden.
          </p>
          <textarea
            class="field"
            rows="6"
            aria-label="Ignore patterns"
            [value]="patterns()"
            (change)="setPatterns($any($event.target).value)"
          ></textarea>

          @if (preview()!.inboxContents?.length) {
            <h2 class="eyebrow">Already in the inbox</h2>
            <p class="muted">
              {{ preview()!.counts.inboxFiles }} files are waiting. They are handled once setup
              finishes.
            </p>
            <ul class="plain-list">
              @for (name of preview()!.inboxContents; track name) {
                <li>{{ name }}</li>
              }
            </ul>
          }

          <p class="summary">{{ summary() }}</p>
          @if (failure()) {
            <p class="error-text" role="alert">{{ failure() }}</p>
          }
          <footer>
            <button type="button" class="button quiet" [disabled]="busy()" (click)="cancel()">
              Cancel
            </button>
            <span class="spacer"></span>
            <button
              type="button"
              class="button"
              [disabled]="busy() || !preview()!.readable"
              (click)="openReadOnly()"
            >
              Open read-only
            </button>
            <button
              type="button"
              class="button primary"
              [disabled]="busy() || !canSetUp()"
              (click)="setUp()"
            >
              Set up dossier
            </button>
          </footer>
        </section>
      }
    </div>
  `,
  styles: `
    :host {
      display: flex;
      flex: 1;
      min-height: 0;
    }
    .surface {
      flex: 1;
      padding: 20px;
    }
    .card {
      display: flex;
      flex-direction: column;
      gap: 12px;
      max-width: 496px;
      margin: 4vh auto;
      padding: 26px;
      border: 1px solid var(--color-border);
      border-radius: var(--radius-modal);
      background: var(--color-paper);
    }
    .card.review {
      max-width: 656px;
    }
    .mark {
      align-self: flex-start;
      color: var(--color-accent);
    }
    h1 {
      margin: 0;
      color: var(--color-ink-strong);
      font-size: 22px;
    }
    h2.eyebrow {
      margin: 12px 0 0;
    }
    p {
      margin: 0;
      line-height: 1.5;
    }
    .row {
      display: flex;
      gap: 8px;
    }
    .path-line {
      overflow: hidden;
      color: var(--color-secondary);
      font-family: var(--font-mono);
      font-size: var(--text-sm);
      text-overflow: ellipsis;
      white-space: nowrap;
      user-select: text;
    }
    .facts {
      display: flex;
      flex-wrap: wrap;
      gap: 6px;
      margin-top: 6px;
    }
    .notice {
      display: flex;
      align-items: center;
      gap: 10px;
      padding: 10px 12px;
      border: 1px solid var(--color-warning);
      border-radius: var(--radius-md);
      background: var(--color-warning-soft);
    }
    .notice div {
      display: flex;
      flex: 1;
      flex-direction: column;
      min-width: 0;
      overflow-wrap: anywhere;
    }
    .recents,
    .candidates,
    .plain-list {
      display: flex;
      flex-direction: column;
      gap: 2px;
      margin: 0;
      padding: 0;
      list-style: none;
    }
    .recents button {
      display: grid;
      grid-template-columns: auto 1fr;
      gap: 0 10px;
      width: 100%;
      padding: 6px 8px;
      border: none;
      border-radius: var(--radius-md);
      background: transparent;
      text-align: left;
      cursor: pointer;
    }
    .recents button:hover {
      background: var(--color-hover);
    }
    .recents app-icon {
      grid-row: span 2;
      align-self: center;
      color: var(--color-secondary);
    }
    .recents .name {
      font-weight: 600;
    }
    .recents .path {
      overflow: hidden;
      color: var(--color-subtle);
      font-size: var(--text-sm);
      text-overflow: ellipsis;
      white-space: nowrap;
    }
    .grid {
      display: grid;
      grid-template-columns: 128px 1fr;
      gap: 10px 12px;
      align-items: start;
    }
    .grid > label {
      padding-top: 6px;
      font-weight: 500;
    }
    .control {
      display: flex;
      flex-direction: column;
      gap: 3px;
      min-width: 0;
      font-size: var(--text-sm);
    }
    .inline {
      display: flex;
      align-items: center;
      gap: 10px;
      min-height: 28px;
    }
    .candidates li {
      padding: 5px 6px;
      border-radius: var(--radius-md);
    }
    .candidates li:hover {
      background: var(--color-hover);
    }
    .candidate {
      display: flex;
      align-items: center;
      gap: 8px;
      cursor: pointer;
    }
    .candidate input {
      width: 12px;
      height: 12px;
      accent-color: var(--color-accent);
    }
    .candidate .name {
      font-weight: 600;
    }
    .candidate .muted {
      font-size: var(--text-sm);
    }
    .chip.small {
      height: 16px;
      padding: 0 6px;
      font-size: 10px;
    }
    details {
      margin: 3px 0 0 20px;
      color: var(--color-secondary);
      font-size: var(--text-sm);
    }
    summary {
      cursor: pointer;
    }
    .plain-list {
      max-height: 96px;
      overflow: auto;
      color: var(--color-secondary);
      font-size: var(--text-sm);
    }
    .summary {
      margin-top: 10px;
      color: var(--color-ink-strong);
      font-weight: 600;
    }
    footer {
      display: flex;
      align-items: center;
      gap: 10px;
      margin-top: 6px;
    }
    .spacer {
      flex: 1;
    }
  `,
})
export class Welcome {
  protected readonly ui = inject(UiStore);
  private readonly workspace = inject(WorkspaceStore);
  private readonly toasts = inject(ToastStore);

  protected readonly preview = signal<Preview | undefined>(undefined);
  protected readonly recents = signal<RecentRoot[]>([]);
  protected readonly busy = signal(false);
  protected readonly failure = signal('');
  protected readonly typedPath = signal('');
  protected readonly missingRoot = signal('');

  protected readonly projectsPath = signal('');
  protected readonly inboxPath = signal('');
  protected readonly meetingsPath = signal('');
  protected readonly meetingsEnabled = signal(false);
  protected readonly databaseName = signal('');
  protected readonly patterns = signal('');
  protected readonly selected = signal(new Set<string>());
  protected readonly orgs = signal(new Set<string>());

  protected readonly candidates = computed<ProjectCandidate[]>(
    () => this.preview()?.candidates ?? [],
  );

  protected readonly summary = computed(() => {
    const preview = this.preview();
    if (!preview) {
      return '';
    }
    const chosen = this.candidates().filter((candidate) => this.selected().has(candidate.path));
    const missing = chosen.reduce((total, candidate) => total + candidate.missingSidecars, 0);
    const count = (value: number, one: string, many: string) =>
      value === 1 ? `1 ${one}` : `${value} ${many}`;
    return (
      [
        count(chosen.length, 'project', 'projects'),
        count(missing, 'missing metadata file', 'missing metadata files'),
        count(preview.counts.pdfsToConvert, 'PDF to convert', 'PDFs to convert'),
      ].join(', ') +
      '.' +
      (preview.counts.incomplete
        ? ' Counts are incomplete: part of the folder could not be listed.'
        : '')
    );
  });

  protected readonly canSetUp = computed(() => {
    const preview = this.preview();
    return Boolean(
      preview &&
      preview.writable &&
      !preview.database.owned &&
      this.projectsPath().trim() &&
      this.inboxPath().trim() &&
      this.databaseName().trim(),
    );
  });

  constructor() {
    void Workspace.Recent().then((recents) => this.recents.set(recents ?? []));
    const state = this.workspace.state();
    if (!state.open && state.lastRoot && !state.lastRootAvailable) {
      this.missingRoot.set(state.lastRoot);
    }
  }

  protected async choose(): Promise<void> {
    try {
      const start = this.workspace.state().root || this.workspace.state().lastRoot || '';
      const path = await ApplicationService.ChooseFolder('Choose dossier', start);
      if (path) {
        await this.inspect(path);
      }
    } catch (error) {
      this.failure.set(
        readFailure(error).message ||
          'The folder picker is not available here. Type the path instead.',
      );
    }
  }

  /** Looks at a folder without writing; a dossier that is set up opens at once. */
  protected async inspect(path: string): Promise<void> {
    if (!path.trim()) {
      return;
    }
    this.busy.set(true);
    this.failure.set('');
    try {
      const preview = await Workspace.Inspect(path);
      if (!preview.available) {
        this.missingRoot.set(preview.path);
        this.preview.set(undefined);
        return;
      }
      this.missingRoot.set('');
      if (preview.setUp) {
        await this.workspace.openFolder(preview.path);
        this.ui.chooserOpen.set(false);
        return;
      }
      this.adopt(preview, true);
    } catch (error) {
      this.failure.set(readFailure(error).message);
    } finally {
      this.busy.set(false);
    }
  }

  /** Takes a preview into the form; the first one also sets the defaults. */
  private adopt(preview: Preview, first: boolean): void {
    this.preview.set(preview);
    if (first) {
      this.projectsPath.set(preview.projects.suggested);
      this.inboxPath.set(preview.inbox.suggested);
      this.meetingsPath.set(preview.meetings.options?.[0] ?? 'meetings');
      this.meetingsEnabled.set(false);
      this.databaseName.set(preview.database.name);
      this.patterns.set((preview.patterns ?? []).join('\n'));
      this.orgs.set(new Set((preview.orgs ?? []).map((org) => org.key)));
    }
    this.selected.set(
      new Set(
        (preview.candidates ?? [])
          .filter((candidate) => candidate.selected)
          .map((candidate) => candidate.path),
      ),
    );
  }

  private request(): SetupRequest {
    return {
      path: this.preview()?.path ?? '',
      projectsPath: this.projectsPath().trim(),
      inboxPath: this.inboxPath().trim(),
      meetingsPath: this.meetingsEnabled() ? this.meetingsPath().trim() : '',
      databaseName: this.databaseName().trim(),
      projects: [...this.selected()],
      orgs: [...this.orgs()],
      patterns: this.patterns()
        .split('\n')
        .map((line) => line.trim())
        .filter((line) => line !== ''),
    };
  }

  /** A changed choice is previewed again, so the checklist follows it. */
  private async review(): Promise<void> {
    try {
      this.adopt(await Workspace.Review(this.request()), false);
      this.failure.set('');
    } catch (error) {
      this.failure.set(readFailure(error).message);
    }
  }

  protected setPath(kind: 'projects' | 'inbox' | 'meetings', value: string): void {
    ({ projects: this.projectsPath, inbox: this.inboxPath, meetings: this.meetingsPath })[kind].set(
      value,
    );
    void this.review();
  }

  protected toggleMeetings(enabled: boolean): void {
    this.meetingsEnabled.set(enabled);
  }

  protected setPatterns(value: string): void {
    this.patterns.set(value);
    void this.review();
  }

  protected toggleCandidate(path: string): void {
    this.selected.update((selected) => {
      const next = new Set(selected);
      if (!next.delete(path)) {
        next.add(path);
      }
      return next;
    });
  }

  protected toggleOrg(key: string): void {
    this.orgs.update((orgs) => {
      const next = new Set(orgs);
      if (!next.delete(key)) {
        next.add(key);
      }
      return next;
    });
  }

  protected describe(candidate: ProjectCandidate): string {
    const parts: string[] = [];
    if (candidate.sidecar === 'managed') {
      parts.push('already a project');
    } else if (candidate.sidecar === 'unmanaged') {
      parts.push('existing _.md will be merged');
    }
    if (candidate.orgKey) {
      parts.push('company ' + candidate.orgKey);
    }
    if (candidate.missingSidecars > 0) {
      parts.push(
        candidate.missingSidecars === 1
          ? '1 metadata file to create'
          : candidate.missingSidecars + ' metadata files to create',
      );
    }
    return parts.join(' · ');
  }

  /** Cancel before setup leaves the folder unchanged. */
  protected cancel(): void {
    this.preview.set(undefined);
    this.failure.set('');
  }

  protected async openReadOnly(): Promise<void> {
    const preview = this.preview();
    if (!preview) {
      return;
    }
    this.busy.set(true);
    try {
      await this.workspace.openReadOnly(preview.path);
      this.ui.chooserOpen.set(false);
    } catch (error) {
      this.failure.set(readFailure(error).message);
    } finally {
      this.busy.set(false);
    }
  }

  protected async setUp(): Promise<void> {
    this.busy.set(true);
    this.failure.set('');
    try {
      await this.workspace.setUp(this.request());
      this.ui.chooserOpen.set(false);
      this.toasts.show('The dossier is set up. The first scan runs in the background.', 'success');
    } catch (error) {
      // The values stay in the form for another try.
      this.failure.set(readFailure(error).message);
    } finally {
      this.busy.set(false);
    }
  }
}
