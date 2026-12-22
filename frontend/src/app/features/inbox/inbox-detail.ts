import { Component, inject, input } from '@angular/core';
import type { ProcessedItem } from '@backend/features/intake';
import { ViewStore } from '@core/view-store';

/** Everything known about one processed document. */
@Component({
  selector: 'app-inbox-detail',
  template: `
    <dl>
      <dt>Arrived at</dt>
      <dd>{{ item().sourcePath }}</dd>
      <dt>Now at</dt>
      <dd>
        {{ item().currentPath }}
        @if (item().status === 'processed') {
          <button type="button" class="button small" (click)="view.openFile(item().currentPath)">
            Open
          </button>
        }
      </dd>
      <dt>Rule</dt>
      <dd>{{ item().rule || 'Exact project match' }}</dd>
      <dt>Projects</dt>
      <dd>
        @for (project of item().projects; track project.id) {
          <span class="chip">{{ project.name }}</span>
        } @empty {
          None
        }
      </dd>
      <dt>People</dt>
      <dd>
        @for (person of item().people; track $index) {
          <span class="chip" [attr.title]="person.email">{{ person.name }}</span>
        } @empty {
          None
        }
      </dd>
      @if (item().tags?.length) {
        <dt>Tags</dt>
        <dd>
          @for (tag of item().tags; track $index) {
            <span class="chip">{{ tag }}</span>
          }
        </dd>
      }
      @if (item().unmatched?.length) {
        <dt>Not matched</dt>
        <dd>{{ item().unmatched?.join(', ') }}</dd>
      }
      @if (item().summary) {
        <dt>Summary</dt>
        <dd>{{ item().summary }}</dd>
      }
    </dl>
  `,
  styles: `
    dl {
      display: grid;
      grid-template-columns: 100px 1fr;
      gap: 6px 12px;
      margin: 0;
      padding: 8px 14px 14px;
      overflow-wrap: anywhere;
    }
    dt {
      color: var(--color-secondary);
    }
    dd {
      display: flex;
      flex-wrap: wrap;
      align-items: center;
      gap: 6px;
      margin: 0;
    }
  `,
})
export class InboxDetail {
  readonly item = input.required<ProcessedItem>();
  protected readonly view = inject(ViewStore);
}
