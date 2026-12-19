import { Injectable, inject } from '@angular/core';
import { Service as Files } from '@backend/features/files';
import type { Entry } from '@backend/features/navigation';
import type { MenuItem } from './menu-store';
import { baseName, parentPath } from './paths';
import { ToastStore } from './toast-store';
import { TreeStore } from './tree-store';
import { UiStore } from './ui-store';
import { ViewStore } from './view-store';
import { WorkspaceStore } from './workspace-store';

/**
 * The commands shared by the tree, the toolbar and the keyboard: what the
 * New menu, a row menu and the file menu offer.
 */
@Injectable({ providedIn: 'root' })
export class Actions {
  private readonly ui = inject(UiStore);
  private readonly view = inject(ViewStore);
  private readonly tree = inject(TreeStore);
  private readonly toasts = inject(ToastStore);
  private readonly workspace = inject(WorkspaceStore);

  /**
   * New note and New folder, with their target. Projects are not created
   * from the interface for now.
   */
  newItems(folder: string): MenuItem[] {
    const target = folder === '' ? 'Dossier root' : folder;
    const writable = this.workspace.writable();
    return [
      {
        label: 'New note',
        icon: 'filePlus',
        hint: target,
        disabled: !writable,
        run: () => this.ui.newNoteFolder.set(folder),
      },
      {
        label: 'New folder',
        icon: 'folderPlus',
        hint: target,
        disabled: !writable,
        run: () => this.newFolder(folder),
      },
    ];
  }

  newFolder(parent: string): void {
    void this.tree
      .reveal(parent)
      .then(() => this.tree.expand(parent))
      .then(() => this.ui.newFolderParent.set(parent));
    if (parent === '') {
      this.ui.newFolderParent.set('');
    }
  }

  /** The actions of one tree row or of the file shown. */
  entryItems(entry: Pick<Entry, 'path' | 'name' | 'folder'>, projectId?: string): MenuItem[] {
    const writable = this.workspace.writable();
    const items: MenuItem[] = [];
    if (entry.folder) {
      items.push(
        {
          label: 'New note',
          icon: 'filePlus',
          disabled: !writable,
          run: () => this.ui.newNoteFolder.set(entry.path),
        },
        {
          label: 'New folder',
          icon: 'folderPlus',
          disabled: !writable,
          run: () => this.newFolder(entry.path),
        },
      );
      if (projectId) {
        items.push({
          label: 'Properties',
          icon: 'sliders',
          run: () => this.ui.propertiesProjectId.set(projectId),
        });
      }
    } else {
      items.push(
        {
          label: 'Edit externally',
          icon: 'notePencil',
          run: () => void this.run(Files.EditExternally(entry.path)),
        },
        {
          label: 'Open in default app',
          icon: 'external',
          run: () => void this.run(Files.OpenExternally(entry.path)),
        },
      );
    }
    items.push(
      {
        label: 'Reveal in Finder',
        icon: 'reveal',
        separated: true,
        run: () => void this.run(Files.Reveal(entry.path)),
      },
      { label: 'Copy relative path', icon: 'copy', run: () => void this.copy(entry.path) },
      {
        label: 'Rename',
        icon: 'edit',
        separated: true,
        disabled: !writable,
        run: () =>
          this.ui.move.set({
            sourcePath: entry.path,
            sourceName: entry.name,
            folder: entry.folder,
            rename: true,
          }),
      },
      {
        label: 'Move to…',
        icon: 'move',
        disabled: !writable,
        run: () =>
          this.ui.move.set({
            sourcePath: entry.path,
            sourceName: entry.name,
            folder: entry.folder,
            rename: false,
          }),
      },
    );
    return items;
  }

  /** Starts a move after a drop inside the tree. */
  drop(sourcePath: string, folder: boolean, destinationFolder: string): void {
    this.ui.move.set({
      sourcePath,
      sourceName: baseName(sourcePath),
      folder,
      rename: false,
      destinationFolder,
    });
  }

  /** Why a drop is refused, or an empty string when it may proceed. */
  dropProblem(sourcePath: string, sourceIsFolder: boolean, destinationFolder: string): string {
    if (!this.workspace.writable()) {
      return 'This dossier is read-only';
    }
    if (parentPath(sourcePath) === destinationFolder) {
      return 'It is already in this folder';
    }
    if (
      sourceIsFolder &&
      (destinationFolder === sourcePath || destinationFolder.startsWith(sourcePath + '/'))
    ) {
      return 'A folder cannot be moved into itself';
    }
    return '';
  }

  async copy(text: string): Promise<void> {
    try {
      await navigator.clipboard.writeText(text);
      this.toasts.show('Copied the relative path');
    } catch {
      this.toasts.show('The path could not be copied', 'error');
    }
  }

  private async run(call: Promise<unknown>): Promise<void> {
    try {
      await call;
    } catch (error) {
      this.toasts.showFailure(error);
    }
  }

  /** Opens whatever a path is, after a create or a move. */
  async show(path: string, folder: boolean): Promise<void> {
    if (folder) {
      await this.view.openFolder(path);
    } else {
      await this.view.openFile(path);
    }
  }
}
