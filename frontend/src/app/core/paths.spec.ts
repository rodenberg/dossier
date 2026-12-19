import { ancestors, baseName, displayPath, formatSize, isWithin, parentPath } from './paths';

describe('paths', () => {
  it('gives the parent folder, with the root as an empty path', () => {
    expect(parentPath('1 - Projects/Data Warehouse/_index.md')).toBe('1 - Projects/Data Warehouse');
    expect(parentPath('AGENTS.md')).toBe('');
  });

  it('gives the last element', () => {
    expect(baseName('projects/Leviosa/readme.md')).toBe('readme.md');
    expect(baseName('readme.md')).toBe('readme.md');
  });

  it('lists every ancestor, nearest last, without the root', () => {
    expect(ancestors('a/b/c.md')).toEqual(['a', 'a/b']);
    expect(ancestors('c.md')).toEqual([]);
  });

  it('tells whether a path sits in a folder without matching a name prefix', () => {
    expect(isWithin('projects/Leviosa/notes.md', 'projects/Leviosa')).toBe(true);
    expect(isWithin('projects/Leviosa', 'projects/Leviosa')).toBe(true);
    expect(isWithin('projects/Leviosa 2/notes.md', 'projects/Leviosa')).toBe(false);
    expect(isWithin('anything', '')).toBe(true);
  });

  it('shows a path the way breadcrumbs do', () => {
    expect(displayPath('1 - Projects/Data Warehouse/Meetings')).toBe(
      '1 - Projects / Data Warehouse / Meetings',
    );
    expect(displayPath('')).toBe('Dossier root');
  });

  it('formats sizes for people', () => {
    expect(formatSize(512)).toBe('512 bytes');
    expect(formatSize(1536)).toBe('1.5 KB');
    expect(formatSize(5 * 1024 * 1024)).toBe('5.0 MB');
    expect(formatSize(300 * 1024 * 1024)).toBe('300 MB');
  });
});
