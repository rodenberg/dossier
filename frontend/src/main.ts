import { bootstrapApplication } from '@angular/platform-browser';
import { appConfig } from './app/app.config';
import { App } from './app/app';
import { hideNativeContextMenu } from './app/core/runtime/native-context-menu';

hideNativeContextMenu();

bootstrapApplication(App, appConfig).catch((error) => console.error(error));
