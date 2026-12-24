import { Component, computed, input, output, signal } from '@angular/core';
import type { Tag } from '@backend/domain';
import { Icon } from './icon';

/** Normalises a label the way the backend builds a tag key. */
export function tagKey(label: string): string {
  return label
    .trim()
    .replace(/^[#@]+/, '')
    .normalize('NFC')
    .toLocaleLowerCase()
    .split(/\s+/)
    .join('-');
}

/**
 * Tags with autocomplete, multi-select and inline creation. A tag typed
 * that the list does not know is a draft: it is created only when the form
 * is submitted. Backspace in the empty field removes the last tag.
 */
@Component({
  selector: 'app-tag-input',
  imports: [Icon],
  template: `
    <div class="box" (click)="field.focus()">
      @for (tag of value(); track tag) {
        <span class="tag" [style.--tag]="colorOf(tag)">
          {{ prefix() + labelOf(tag) }}
          <button
            type="button"
            [attr.aria-label]="'Remove tag ' + labelOf(tag)"
            (click)="remove(tag); $event.stopPropagation()"
          >
            <app-icon name="close" [size]="11" />
          </button>
        </span>
      }
      <input
        #field
        [attr.id]="fieldId()"
        placeholder="Add a tag"
        role="combobox"
        aria-autocomplete="list"
        [attr.aria-expanded]="suggestions().length > 0"
        [value]="query()"
        (input)="query.set(field.value)"
        (keydown)="onKey($event, field)"
        (blur)="commit(field)"
      />
    </div>
    @if (suggestions().length > 0) {
      <ul role="listbox">
        @for (tag of suggestions(); track tag.id; let index = $index) {
          <li>
            <button
              type="button"
              role="option"
              [class.active]="index === highlighted()"
              (mousedown)="$event.preventDefault(); add(tag.label, field)"
            >
              <span class="dot" [style.background]="tag.color"></span>{{ prefix() + tag.label }}
            </button>
          </li>
        }
      </ul>
    }
  `,
  styles: `
    :host {
      position: relative;
      display: block;
    }
    .box {
      display: flex;
      flex-wrap: wrap;
      align-items: center;
      gap: 5px;
      min-height: 36px;
      padding: 5px 8px;
      border: 1px solid var(--color-border);
      border-radius: var(--radius-md);
      background: var(--color-field);
      cursor: text;
    }
    .box:focus-within {
      border-color: var(--color-accent);
      outline: 2px solid color-mix(in srgb, var(--color-accent) 35%, transparent);
    }
    .tag {
      display: inline-flex;
      align-items: center;
      gap: 5px;
      height: 22px;
      padding: 0 5px 0 8px;
      border-radius: var(--radius-md);
      background: color-mix(in srgb, var(--tag) 18%, var(--color-field));
      color: color-mix(in srgb, var(--tag) 70%, var(--color-ink));
      font-size: var(--text-sm);
      font-weight: 600;
    }
    .tag button {
      display: inline-flex;
      padding: 2px;
      border: none;
      border-radius: var(--radius-sm);
      background: transparent;
      color: inherit;
      cursor: pointer;
    }
    .tag button:hover {
      background: var(--color-active);
    }
    input {
      flex: 1;
      min-width: 72px;
      height: 22px;
      border: none;
      background: transparent;
      outline: none;
      user-select: text;
    }
    ul {
      position: absolute;
      inset: calc(100% + 3px) 0 auto 0;
      z-index: 20;
      max-height: 160px;
      margin: 0;
      padding: 5px;
      overflow: auto;
      border: 1px solid var(--color-border);
      border-radius: var(--radius-lg);
      background: var(--color-raised);
      box-shadow: var(--shadow-overlay);
      list-style: none;
    }
    li button {
      display: flex;
      align-items: center;
      gap: 8px;
      width: 100%;
      padding: 5px 6px;
      border: none;
      border-radius: var(--radius-md);
      background: transparent;
      text-align: left;
      cursor: pointer;
    }
    li button:hover,
    li button.active {
      background: var(--color-hover);
    }
    .dot {
      width: 8px;
      height: 8px;
      border-radius: 50%;
    }
  `,
})
export class TagInput {
  /** The labels of the chosen tags. */
  readonly value = input.required<string[]>();
  /** The tags the dossier already has. */
  readonly known = input<Tag[]>([]);
  readonly fieldId = input('tags');
  /** Shown before each tag, such as "@" for project tags. */
  readonly prefix = input('');
  readonly changed = output<string[]>();

  protected readonly query = signal('');
  protected readonly highlighted = signal(0);

  protected readonly suggestions = computed(() => {
    const needle = tagKey(this.query());
    if (needle === '') {
      return [];
    }
    const chosen = new Set(this.value().map(tagKey));
    return this.known()
      .filter(
        (tag) =>
          !chosen.has(tag.key) && (tag.key.includes(needle) || tagKey(tag.label).includes(needle)),
      )
      .slice(0, 8);
  });

  protected labelOf(tag: string): string {
    return this.known().find((known) => known.key === tagKey(tag))?.label ?? tag;
  }

  protected colorOf(tag: string): string {
    return this.known().find((known) => known.key === tagKey(tag))?.color ?? '#5B5BD6';
  }

  protected add(label: string, field: HTMLInputElement): void {
    const key = tagKey(label);
    if (key !== '' && !this.value().some((tag) => tagKey(tag) === key)) {
      this.changed.emit([...this.value(), label.trim().replace(/^[#@]+/, '')]);
    }
    this.query.set('');
    field.value = '';
    this.highlighted.set(0);
  }

  protected remove(tag: string): void {
    this.changed.emit(this.value().filter((current) => current !== tag));
  }

  protected commit(field: HTMLInputElement): void {
    if (field.value.trim() !== '') {
      this.add(field.value, field);
    }
  }

  protected onKey(event: KeyboardEvent, field: HTMLInputElement): void {
    const suggestions = this.suggestions();
    if (event.key === 'Enter' || event.key === ',' || event.key === 'Tab') {
      if (field.value.trim() === '') {
        return;
      }
      event.preventDefault();
      const picked = suggestions[this.highlighted()];
      this.add(picked && event.key !== ',' ? picked.label : field.value, field);
    } else if (event.key === 'Backspace' && field.value === '' && this.value().length > 0) {
      this.remove(this.value()[this.value().length - 1]);
    } else if (event.key === 'ArrowDown' && suggestions.length > 0) {
      event.preventDefault();
      this.highlighted.update((index) => (index + 1) % suggestions.length);
    } else if (event.key === 'ArrowUp' && suggestions.length > 0) {
      event.preventDefault();
      this.highlighted.update((index) => (index - 1 + suggestions.length) % suggestions.length);
    } else if (event.key === 'Escape' && field.value !== '') {
      event.stopPropagation();
      this.query.set('');
      field.value = '';
    }
  }
}
