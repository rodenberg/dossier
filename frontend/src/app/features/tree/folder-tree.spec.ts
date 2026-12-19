import { splitName } from './folder-tree';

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
