import { Component, ElementRef, OnDestroy, effect, input, signal, viewChild } from '@angular/core';
import { IconButton } from '@shared/icon-button';

const WORKER_ADDRESS = '/pdfjs/pdf.worker.min.mjs';
const ZOOM_STEP = 1.2;
const MINIMUM_ZOOM = 0.4;
const MAXIMUM_ZOOM = 4;
/** The space kept around a page when it is fitted to the pane. */
const PAGE_MARGIN = 32;

interface PageView {
  number: number;
  width: number;
  height: number;
}

/**
 * The local PDF viewer: pages and zoom. Pages are drawn when they scroll
 * into view, so a long document opens at once. The file comes from the
 * dossier route; nothing is fetched from the network.
 */
@Component({
  selector: 'app-pdf-viewer',
  imports: [IconButton],
  template: `
    <div class="bar">
      <span class="muted">
        @if (pageCount() > 0) {
          Page {{ currentPage() }} of {{ pageCount() }}
        } @else if (failed()) {
          This PDF cannot be shown here
        } @else {
          Loading…
        }
      </span>
      <span class="spacer"></span>
      <app-icon-button icon="zoomOut" label="Zoom out" (pressed)="zoomBy(1 / zoomStep)" />
      <button type="button" class="button small quiet" (click)="fit()" aria-label="Fit to width">
        {{ percent() }}%
      </button>
      <app-icon-button icon="zoomIn" label="Zoom in" (pressed)="zoomBy(zoomStep)" />
    </div>
    <div #pages class="pages scroll" (scroll)="onScroll()">
      @for (page of pageViews(); track page.number) {
        <div
          class="page"
          [attr.data-page]="page.number"
          [style.width.px]="page.width * zoom()"
          [style.height.px]="page.height * zoom()"
        >
          <canvas [attr.aria-label]="'Page ' + page.number"></canvas>
        </div>
      }
    </div>
  `,
  styles: `
    :host {
      display: flex;
      flex: 1;
      flex-direction: column;
      min-height: 0;
    }
    .bar {
      display: flex;
      flex: none;
      align-items: center;
      gap: 3px;
      height: 36px;
      padding: 0 12px;
      border-bottom: 1px solid var(--color-border);
    }
    .spacer {
      flex: 1;
    }
    .pages {
      display: flex;
      flex: 1;
      flex-direction: column;
      align-items: center;
      gap: 12px;
      min-height: 0;
      padding: 12px;
      background: var(--color-toolbar);
    }
    .page {
      flex: none;
      background: #ffffff;
      box-shadow: var(--shadow-raised);
    }
    canvas {
      display: block;
      width: 100%;
      height: 100%;
    }
  `,
})
export class PdfViewer implements OnDestroy {
  readonly address = input.required<string>();
  protected readonly pageViews = signal<PageView[]>([]);
  protected readonly pageCount = signal(0);
  protected readonly currentPage = signal(1);
  protected readonly zoom = signal(1);
  protected readonly failed = signal(false);
  protected readonly zoomStep = ZOOM_STEP;
  protected readonly percent = () => Math.round(this.zoom() * 100);

  private readonly pages = viewChild<ElementRef<HTMLElement>>('pages');
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  private document: any;
  private observer: IntersectionObserver | undefined;
  private rendered = new Map<number, number>();
  private loadToken = 0;

  constructor() {
    effect(() => void this.load(this.address()));
    effect(() => {
      // Pages are observed again whenever the list or the zoom changes.
      this.pageViews();
      this.zoom();
      queueMicrotask(() => this.observe());
    });
  }

  ngOnDestroy(): void {
    this.observer?.disconnect();
    void this.document?.destroy?.();
  }

  private async load(address: string): Promise<void> {
    const token = ++this.loadToken;
    this.failed.set(false);
    this.pageViews.set([]);
    this.pageCount.set(0);
    this.rendered.clear();
    try {
      const pdfjs = await import('pdfjs-dist');
      pdfjs.GlobalWorkerOptions.workerSrc = WORKER_ADDRESS;
      const loaded = await pdfjs.getDocument({ url: address, enableXfa: false }).promise;
      if (token !== this.loadToken) {
        void loaded.destroy();
        return;
      }
      void this.document?.destroy?.();
      this.document = loaded;
      const views: PageView[] = [];
      for (let number = 1; number <= loaded.numPages; number++) {
        const page = await loaded.getPage(number);
        const viewport = page.getViewport({ scale: 1 });
        views.push({ number, width: viewport.width, height: viewport.height });
      }
      if (token !== this.loadToken) {
        return;
      }
      this.pageCount.set(loaded.numPages);
      this.pageViews.set(views);
      this.fit();
    } catch {
      if (token === this.loadToken) {
        this.failed.set(true);
      }
    }
  }

  /** Fits the widest page to the pane. */
  protected fit(): void {
    const pane = this.pages()?.nativeElement;
    const widest = Math.max(0, ...this.pageViews().map((page) => page.width));
    if (!pane || widest === 0) {
      return;
    }
    this.setZoom((pane.clientWidth - PAGE_MARGIN) / widest);
  }

  protected zoomBy(factor: number): void {
    this.setZoom(this.zoom() * factor);
  }

  private setZoom(value: number): void {
    this.zoom.set(Math.max(MINIMUM_ZOOM, Math.min(MAXIMUM_ZOOM, value)));
  }

  private observe(): void {
    const pane = this.pages()?.nativeElement;
    if (!pane) {
      return;
    }
    this.observer?.disconnect();
    this.observer = new IntersectionObserver(
      (entries) => {
        for (const entry of entries) {
          if (entry.isIntersecting) {
            void this.render(entry.target as HTMLElement);
          }
        }
      },
      { root: pane, rootMargin: '400px 0px' },
    );
    for (const page of pane.querySelectorAll<HTMLElement>('.page')) {
      this.observer.observe(page);
    }
  }

  private async render(container: HTMLElement): Promise<void> {
    const number = Number(container.dataset['page']);
    const scale = this.zoom() * (window.devicePixelRatio || 1);
    if (!this.document || this.rendered.get(number) === scale) {
      return;
    }
    this.rendered.set(number, scale);
    const page = await this.document.getPage(number);
    const viewport = page.getViewport({ scale });
    const canvas = container.querySelector('canvas');
    if (!canvas) {
      return;
    }
    canvas.width = viewport.width;
    canvas.height = viewport.height;
    try {
      await page.render({ canvas, canvasContext: canvas.getContext('2d'), viewport }).promise;
    } catch {
      // A newer render of the same page replaced this one.
    }
  }

  protected onScroll(): void {
    const pane = this.pages()?.nativeElement;
    if (!pane) {
      return;
    }
    const middle = pane.scrollTop + pane.clientHeight / 2;
    for (const page of pane.querySelectorAll<HTMLElement>('.page')) {
      if (page.offsetTop + page.offsetHeight >= middle) {
        this.currentPage.set(Number(page.dataset['page']));
        return;
      }
    }
  }
}
