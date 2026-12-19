import { Component } from '@angular/core';
import { WorkspaceShell } from '@features/shell/workspace-shell';

/** The main window. */
@Component({
  selector: 'app-root',
  imports: [WorkspaceShell],
  template: `<app-workspace-shell />`,
})
export class App {}
