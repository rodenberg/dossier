import { Component, inject, input, output, signal } from '@angular/core';
import { Service as Catalog } from '@backend/features/catalog';
import { readFailure } from '@core/runtime/failure';
import { WorkspaceStore } from '@core/workspace-store';
import { Icon } from './icon';

const MAXIMUM_BYTES = 5 * 1024 * 1024;

/** What an icon upload gives: the stored image and where it is served. */
export interface UploadedIcon {
  id: string;
  address: string;
}

/**
 * Choose icon: PNG, JPEG or WebP up to 5 MB. The backend checks the
 * dimensions before decoding, crops a square and keeps a 128 pixel PNG.
 * With an image set it shows the thumbnail, Replace and Remove.
 */
@Component({
  selector: 'app-icon-upload',
  imports: [Icon],
  template: `
    @if (address()) {
      <img [src]="address()" alt="Current icon" />
    }
    <label class="button">
      <app-icon name="image" [size]="14" /> {{ address() ? 'Replace' : 'Choose icon image' }}
      <input type="file" accept="image/png,image/jpeg,image/webp" (change)="pick($event)" />
    </label>
    @if (address()) {
      <button type="button" class="button quiet" (click)="changed.emit({ id: '', address: '' })">
        Remove
      </button>
    }
    @if (failure()) {
      <span class="error-text" role="alert">{{ failure() }}</span>
    }
  `,
  styles: `
    :host {
      display: flex;
      flex-wrap: wrap;
      align-items: center;
      gap: 8px;
    }
    img {
      width: 28px;
      height: 28px;
      border-radius: var(--radius-md);
      object-fit: cover;
    }
    label {
      position: relative;
      overflow: hidden;
    }
    input {
      position: absolute;
      inset: 0;
      opacity: 0;
      cursor: pointer;
    }
  `,
})
export class IconUpload {
  readonly address = input('');
  readonly changed = output<UploadedIcon>();
  protected readonly failure = signal('');
  private readonly workspace = inject(WorkspaceStore);

  protected pick(event: Event): void {
    const field = event.target as HTMLInputElement;
    const file = field.files?.[0];
    field.value = '';
    if (!file) {
      return;
    }
    this.failure.set('');
    if (file.size > MAXIMUM_BYTES) {
      this.failure.set('The image is larger than 5 MB.');
      return;
    }
    const reader = new FileReader();
    reader.onload = () => {
      void Catalog.SaveIcon(this.workspace.mutation(), String(reader.result)).then(
        (asset) => this.changed.emit({ id: asset.id, address: asset.address }),
        (error) => this.failure.set(readFailure(error).message),
      );
    };
    reader.onerror = () => this.failure.set('The image could not be read.');
    reader.readAsDataURL(file);
  }
}
