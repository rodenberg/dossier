/** The folder of a dossier path; the parent of a top-level item is ''. */
export function parentPath(path: string): string {
  const index = path.lastIndexOf('/');
  return index < 0 ? '' : path.slice(0, index);
}

/** The last element of a dossier path. */
export function baseName(path: string): string {
  return path.slice(path.lastIndexOf('/') + 1);
}

/** Every ancestor folder of a path, nearest last, without the root. */
export function ancestors(path: string): string[] {
  const elements = path.split('/');
  const list: string[] = [];
  for (let count = 1; count < elements.length; count++) {
    list.push(elements.slice(0, count).join('/'));
  }
  return list;
}

/** Whether a path is a folder or sits under it. */
export function isWithin(path: string, folder: string): boolean {
  return folder === '' || path === folder || path.startsWith(folder + '/');
}

/** A path with " / " between its segments, as breadcrumbs show it. */
export function displayPath(path: string): string {
  return path === '' ? 'Dossier root' : path.split('/').join(' / ');
}

/** A size in bytes for people. */
export function formatSize(bytes: number): string {
  const units = ['bytes', 'KB', 'MB', 'GB'];
  let value = bytes;
  let unit = 0;
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024;
    unit++;
  }
  return unit === 0
    ? `${value} ${units[unit]}`
    : `${value.toFixed(value < 10 ? 1 : 0)} ${units[unit]}`;
}

/**
 * Whether two paths name the same folder. The disk ignores case, so a setting
 * may say "Projects" where the folder is "projects".
 */
export function samePath(first: string, second: string): boolean {
  return first.normalize().toLowerCase() === second.normalize().toLowerCase();
}
