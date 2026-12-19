import { Component, ElementRef, effect, inject, input, output, signal } from '@angular/core';
import { Service as Navigation } from '@backend/features/navigation';
import type { Destination } from '@backend/features/navigation';
import { displayPath } from '@core/paths';
import { Icon } from './icon';
import { ProjectTile } from './project-tile';

const SEARCH_DELAY_MILLISECONDS = 120;

/**
 * A searchable picker of destination folders: projects first, then every
 * other eligible folder. It emits the chosen dossier path.
 */
@Component({
  selector: 'app-destination-picker',
  imports: [Icon, ProjectTile],
  host: { '(document:mousedown)': 'onOutside($event)', '(keydown.escape)': 'onEscape($event)' },
  template: `
    <div class="picker" [class.open]="open()">
      <button
        type="button"
        class="current"
        aria-haspopup="listbox"
        [attr.aria-expanded]="open()"
        (click)="toggle()"
      >
        <app-icon name="folder" [size]="15" />
        <span>{{ value() === undefined ? placeholder() : label(value()!) }}</span>
        <app-icon name="chevronDown" [size]="14" />
      </button>
      @if (open()) {
        <div class="panel" [class.above]="above()">
          <input
            #query
            class="field"
            placeholder="Search projects and folders"
            aria-label="Search projects and folders"
            (input)="search(query.value)"
            (keydown.escape)="close($event)"
            (keydown.arrowdown)="focusFirst($event)"
          />
          <ul class="scroll" role="listbox">
            @if (allowRoot()) {
              <li>
                <button type="button" role="option" (click)="choose('')">
                  <app-icon name="house" [size]="15" /> <span class="path">Dossier root</span>
                </button>
              </li>
            }
            @for (destination of results(); track destination.path) {
              <li>
                <button
                  type="button"
                  role="option"
                  [attr.aria-selected]="destination.path === value()"
                  (click)="choose(destination.path)"
                >
                  @if (destination.project; as project) {
                    <app-project-tile
                      [initial]="project.initial"
                      [color]="project.color"
                      [iconAddress]="project.iconAddress"
                      [size]="16"
                    />
                  } @else {
                    <app-icon name="folder" [size]="15" />
                  }
                  <span class="path">{{ destination.label }}</span>
                  @if (destination.company) {
                    <span class="chip small">{{ destination.company }}</span>
                  }
                  @if (destination.personal) {
                    <span class="chip small">Personal</span>
                  }
                </button>
              </li>
            } @empty {
              <li class="none">No folder matches.</li>
            }
          </ul>
        </div>
      }
    </div>
  `,
  styles: `
    .picker {
      position: relative;
    }
    .current {
      display: flex;
      align-items: center;
      gap: 8px;
      width: 100%;
      min-height: 32px;
      padding: 0 10px;
      border: 1px solid var(--color-border);
      border-radius: var(--radius-md);
      background: var(--color-field);
      text-align: left;
      cursor: pointer;
    }
    .current span {
      flex: 1;
      min-width: 0;
      overflow: hidden;
      text-overflow: ellipsis;
      white-space: nowrap;
    }
    .current app-icon {
      color: var(--color-secondary);
    }
    .panel.above {
      inset: auto 0 calc(100% + 3px) 0;
    }
    .panel {
      position: absolute;
      inset: calc(100% + 3px) 0 auto 0;
      z-index: 20;
      display: flex;
      flex-direction: column;
      gap: 5px;
      padding: 6px;
      border: 1px solid var(--color-border);
      border-radius: var(--radius-lg);
      background: var(--color-raised);
      box-shadow: var(--shadow-overlay);
    }
    ul {
      max-height: 208px;
      margin: 0;
      padding: 0;
      list-style: none;
    }
    li button {
      display: flex;
      align-items: center;
      gap: 8px;
      width: 100%;
      min-height: 28px;
      padding: 3px 6px;
      border: none;
      border-radius: var(--radius-md);
      background: transparent;
      text-align: left;
      cursor: pointer;
    }
    li button:hover,
    li button:focus-visible,
    li button[aria-selected='true'] {
      background: var(--color-hover);
    }
    .path {
      flex: 1;
      min-width: 0;
      overflow: hidden;
      text-overflow: ellipsis;
      white-space: nowrap;
    }
    .chip.small {
      height: 16px;
      padding: 0 6px;
      font-size: 10px;
    }
    .none {
      padding: 6px;
      color: var(--color-secondary);
    }
    app-icon {
      color: var(--color-secondary);
    }
  `,
})
export class DestinationPicker {
  readonly value = input<string | undefined>(undefined);
  readonly placeholder = input('Choose a folder');
  readonly allowRoot = input(true);
  readonly changed = output<string>();

  protected readonly open = signal(false);
  /** The list opens upward when there is no room below. */
  protected readonly above = signal(false);
  protected readonly results = signal<Destination[]>([]);
  private readonly host = inject<ElementRef<HTMLElement>>(ElementRef);
  private timer: ReturnType<typeof setTimeout> | undefined;

  constructor() {
    effect(() => {
      if (this.open()) {
        this.search('');
      }
    });
  }

  protected label(path: string): string {
    return displayPath(path);
  }

  protected toggle(): void {
    const bounds = this.host.nativeElement.getBoundingClientRect();
    this.above.set(window.innerHeight - bounds.bottom < 340 && bounds.top > 340);
    this.open.update((open) => !open);
  }

  protected onOutside(event: Event): void {
    if (this.open() && !this.host.nativeElement.contains(event.target as Node)) {
      this.open.set(false);
    }
  }

  protected onEscape(event: Event): void {
    if (this.open()) {
      this.close(event);
    }
  }

  protected close(event: Event): void {
    event.stopPropagation();
    event.preventDefault();
    this.open.set(false);
  }

  protected search(query: string): void {
    clearTimeout(this.timer);
    this.timer = setTimeout(() => {
      void Navigation.Destinations(query).then((results) => this.results.set(results ?? []));
    }, SEARCH_DELAY_MILLISECONDS);
  }

  protected focusFirst(event: Event): void {
    event.preventDefault();
    const list = (event.target as HTMLElement).parentElement?.querySelector<HTMLButtonElement>(
      'li button',
    );
    list?.focus();
  }

  protected choose(path: string): void {
    this.open.set(false);
    this.changed.emit(path);
  }
}
