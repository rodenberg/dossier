import { Component, ElementRef, effect, inject, input, viewChild } from '@angular/core';
import { DomSanitizer } from '@angular/platform-browser';
import { ApplicationService } from '@backend/app';
import type { ProjectContext } from '@backend/domain';
import type { Preview } from '@backend/features/navigation';
import { ToastStore } from '@core/toast-store';
import { UiStore } from '@core/ui-store';
import { ViewStore } from '@core/view-store';
import { Icon } from '@shared/icon';
import { ProjectTile } from '@shared/project-tile';

const STATUS_LABELS: Record<string, string> = {
  potential: 'Potential',
  active: 'Active',
  'on-hold': 'On hold',
  done: 'Done',
  archived: 'Archived',
};

/**
 * A rendered note. The HTML is built and made safe by the backend: raw
 * HTML is shown as text and remote images are never loaded. Links are
 * handled here: a dossier link opens in the reader, a web link opens in
 * the default browser on a click, and an ambiguous link opens a picker.
 */
@Component({
  selector: 'app-markdown-page',
  imports: [Icon, ProjectTile],
  template: `
    <article class="page">
      <header [class.project]="projectHeader()">
        @if (projectHeader(); as context) {
          <app-project-tile
            [initial]="context.project.initial"
            [color]="context.project.color"
            [iconAddress]="context.project.iconAddress"
            [size]="52"
          />
        }
        <h1>{{ projectHeader()?.project?.displayName || preview().title }}</h1>
      </header>
      @if (projectHeader(); as context) {
        <div class="chips">
          @if (context.project.entity; as entity) {
            <span class="chip"><app-icon name="buildings" [size]="13" /> {{ entity.name }}</span>
          }
          <span class="chip status" [attr.data-status]="context.project.status">
            <app-icon name="status" [size]="13" /> {{ statusLabel(context.project.status) }}
          </span>
          @if (context.project.personal) {
            <span class="chip"><app-icon name="user" [size]="13" /> Personal</span>
          }
          @for (tag of context.project.tags; track tag.id) {
            <span class="chip tag" [style.--tag]="tag.color"
              ><app-icon name="tag" [size]="13" /> &#64;{{ tag.label }}</span
            >
          }
          @if (context.project.ticket) {
            <span class="chip"
              ><app-icon name="ticket" [size]="13" /> {{ context.project.ticket }}</span
            >
          }
        </div>
      }
      <div #body class="markdown-body" [innerHTML]="html()" (click)="onClick($event)"></div>
      @if (preview().truncated) {
        <p class="muted">This note is long. Only its beginning is shown here.</p>
      }
    </article>
  `,
  styles: `
    :host {
      display: block;
    }
    /* Up to 76 characters per line, with at least 32px around. */
    .page {
      max-width: calc(76ch * 1.22 + 52px);
      margin: 0 auto;
      padding: 38px 26px 76px;
    }
    header {
      display: flex;
      align-items: center;
      gap: 16px;
      margin-bottom: 16px;
    }
    h1 {
      margin: 0;
      color: var(--color-ink-strong);
      font-size: 26px;
      font-weight: 700;
      line-height: 1.2;
      overflow-wrap: anywhere;
      user-select: text;
    }
    header.project h1 {
      font-size: 32px;
    }
    .chips {
      display: flex;
      flex-wrap: wrap;
      gap: 6px;
      margin: 0 0 26px;
    }
    .chip {
      height: 26px;
      font-size: var(--text-base);
    }
    .chip.status[data-status='active'] {
      background: var(--color-selection);
      color: var(--color-accent);
    }
    .chip.tag {
      background: color-mix(in srgb, var(--tag) 16%, var(--color-paper));
      color: color-mix(in srgb, var(--tag) 75%, var(--color-ink));
    }
  `,
})
export class MarkdownPage {
  readonly preview = input.required<Preview>();
  private readonly sanitizer = inject(DomSanitizer);
  private readonly view = inject(ViewStore);
  private readonly ui = inject(UiStore);
  private readonly toasts = inject(ToastStore);
  private readonly body = viewChild<ElementRef<HTMLElement>>('body');

  /**
   * The backend output is trusted as HTML: it comes from goldmark with raw
   * HTML disabled and every link and image rewritten by the safe renderer.
   */
  protected readonly html = () => this.sanitizer.bypassSecurityTrustHtml(this.preview().html);

  /** The project tile and chips show on the landing page of a project. */
  protected readonly projectHeader = (): ProjectContext | null =>
    this.preview().projectLanding ? this.preview().project : null;

  constructor() {
    effect(() => {
      this.preview();
      const body = this.body()?.nativeElement;
      if (!body) {
        return;
      }
      queueMicrotask(() => this.decorate(body));
    });
  }

  protected statusLabel(status: string): string {
    return STATUS_LABELS[status] ?? status;
  }

  /** Adds a copy button to every code block. */
  private decorate(body: HTMLElement): void {
    for (const block of body.querySelectorAll('pre')) {
      if (block.querySelector('.copy-code')) {
        continue;
      }
      const button = document.createElement('button');
      button.type = 'button';
      button.className = 'copy-code';
      button.textContent = 'Copy';
      block.appendChild(button);
    }
  }

  protected onClick(event: MouseEvent): void {
    const target = event.target as HTMLElement;
    const copy = target.closest<HTMLElement>('.copy-code');
    if (copy) {
      const code = copy.parentElement?.querySelector('code')?.textContent ?? '';
      void navigator.clipboard.writeText(code).then(
        () => this.toasts.show('Copied the code'),
        () => this.toasts.show('The code could not be copied', 'error'),
      );
      return;
    }
    const link = target.closest<HTMLAnchorElement>('a');
    if (!link) {
      return;
    }
    event.preventDefault();
    if (link.classList.contains('external-link')) {
      // A web link opens in the default browser, on this click only.
      void ApplicationService.OpenURL(link.getAttribute('href') ?? '').catch((error) =>
        this.toasts.showFailure(error),
      );
      return;
    }
    if (link.classList.contains('anchor-link')) {
      this.scrollToHeading(decodeURIComponent((link.getAttribute('href') ?? '').slice(1)));
      return;
    }
    if (link.classList.contains('ambiguous')) {
      try {
        this.ui.ambiguousLink.set(JSON.parse(link.dataset['candidates'] ?? '[]') as string[]);
      } catch {
        this.ui.ambiguousLink.set([]);
      }
      return;
    }
    const path = link.dataset['path'];
    if (path === undefined) {
      return;
    }
    if (link.dataset['folder'] === 'true') {
      void this.view.openFolder(path);
    } else {
      void this.view.openFile(path, link.dataset['anchor'] || undefined);
    }
  }

  /** Scrolls to a heading by its identifier or its text. */
  scrollToHeading(anchor: string): void {
    const body = this.body()?.nativeElement;
    if (!body || !anchor) {
      return;
    }
    const wanted = anchor.trim().toLocaleLowerCase();
    const headings = [...body.querySelectorAll<HTMLElement>('h1, h2, h3, h4, h5, h6')];
    const found =
      headings.find((heading) => heading.id.toLocaleLowerCase() === wanted) ??
      headings.find((heading) => (heading.textContent ?? '').trim().toLocaleLowerCase() === wanted);
    found?.scrollIntoView({ block: 'start' });
  }
}
