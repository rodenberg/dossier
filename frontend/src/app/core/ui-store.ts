import { Injectable, signal } from '@angular/core';
import type { ProjectMeeting } from '@backend/features/daybook';
import type { ImportPlan, MovePlan } from '@backend/features/files';

/** The sections of the settings page. */
export type SettingsSection =
  'general' | 'files' | 'entities' | 'tags' | 'models' | 'agents' | 'logs' | 'appearance';

/** A request to move or rename, before its preview is confirmed. */
export interface MoveDraft {
  sourcePath: string;
  sourceName: string;
  folder: boolean;
  /** A rename keeps the folder and asks for a name. */
  rename: boolean;
  /** Set when the destination is already known, as after a drop. */
  destinationFolder?: string;
  plan?: MovePlan;
}

/** Which dialogs, sheets and overlays are open. */
@Injectable({ providedIn: 'root' })
export class UiStore {
  readonly settingsSection = signal<SettingsSection | undefined>(undefined);
  readonly newProjectOpen = signal(false);
  /** The project whose properties sheet is open. */
  readonly propertiesProjectId = signal<string | undefined>(undefined);
  /** The folder being given its first properties. */
  readonly newProperties = signal<{ folder: string; folders: number } | undefined>(undefined);
  readonly searchOpen = signal(false);
  /** The project whose list of meetings is open. */
  readonly projectMeetings = signal<{ project: string; meetings: ProjectMeeting[] } | undefined>(
    undefined,
  );
  /** The show and hide choices of the projects page. */
  readonly projectFiltersOpen = signal(false);
  /** The folder a new note is being created in. */
  readonly newNoteFolder = signal<string | undefined>(undefined);
  /** The folder an agent is being asked from. */
  readonly agentFolder = signal<string | undefined>(undefined);
  /** The folder a new folder is being created in. */
  readonly newFolderParent = signal<string | undefined>(undefined);
  readonly move = signal<MoveDraft | undefined>(undefined);
  readonly importPlan = signal<ImportPlan | undefined>(undefined);
  /** The candidates of an ambiguous link, for the path picker. */
  readonly ambiguousLink = signal<string[] | undefined>(undefined);
  readonly scanDetailsOpen = signal(false);
  /** Below 960 pixels the sidebar is an overlay; this shows it. */
  readonly sidebarOverlayOpen = signal(false);
  /** The dossier chooser shown over an open dossier, to switch. */
  readonly chooserOpen = signal(false);
  /** The PDF whose note is being regenerated. */
  readonly regeneratePath = signal<string | undefined>(undefined);

  /** Whether a modal dialog is open, which pauses the global shortcuts. */
  anyDialogOpen(): boolean {
    return Boolean(
      this.settingsSection() ||
      this.newProjectOpen() ||
      this.propertiesProjectId() ||
      this.newProperties() ||
      this.newNoteFolder() !== undefined ||
      this.agentFolder() !== undefined ||
      this.newFolderParent() !== undefined ||
      this.move() ||
      this.importPlan() ||
      this.regeneratePath() ||
      this.projectMeetings() ||
      this.ambiguousLink(),
    );
  }

  closeAll(): void {
    this.settingsSection.set(undefined);
    this.newProjectOpen.set(false);
    this.propertiesProjectId.set(undefined);
    this.newProperties.set(undefined);
    this.searchOpen.set(false);
    this.projectMeetings.set(undefined);
    this.newNoteFolder.set(undefined);
    this.agentFolder.set(undefined);
    this.newFolderParent.set(undefined);
    this.move.set(undefined);
    this.importPlan.set(undefined);
    this.ambiguousLink.set(undefined);
    this.regeneratePath.set(undefined);
    this.scanDetailsOpen.set(false);
    this.sidebarOverlayOpen.set(false);
    this.chooserOpen.set(false);
  }
}
