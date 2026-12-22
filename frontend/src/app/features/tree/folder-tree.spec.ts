import { splitName, visibleRange } from './folder-tree';

describe('splitName', () => {
  it('keeps the extension apart so truncation never hides it', () => {
    expect(splitName('Forecast assumptions.md', false)).toEqual(['Forecast assumptions', '.md']);
    expect(splitName('archive.tar.gz', false)).toEqual(['archive.tar', '.gz']);
  });

  it('does not split folders, dot files or names without an extension', () => {
    expect(splitName('notes.pdf', true)).toEqual(['notes.pdf', '']);
    expect(splitName('README', false)).toEqual(['README', '']);
    expect(splitName('.gitignore', false)).toEqual(['.gitignore', '']);
  });

  it('does not treat a long last part as an extension', () => {
    expect(splitName('Roadmap v2.final draft here', false)).toEqual([
      'Roadmap v2.final draft here',
      '',
    ]);
  });
});

describe('visibleRange', () => {
  it('includes the viewport and buffers without rendering thousands of rows', () => {
    for (const height of [26, 33]) {
      const range = visibleRange(5000, 2000 * height + 1, 20 * height, height);
      expect(range.start).toBeLessThan(2000);
      expect(range.end).toBeGreaterThan(2020);
      expect(range.end - range.start).toBeLessThan(60);
    }
  });
  it('keeps the last rows reachable after collapsing a large branch', () => {
    const range = visibleRange(500, 40000, 260, 26);
    expect(range.end).toBe(500);
    expect(range.start).toBeLessThanOrEqual(490);
    expect(visibleRange(12, 40000, 260, 26)).toEqual({ start: 0, end: 12 });
  });
});
