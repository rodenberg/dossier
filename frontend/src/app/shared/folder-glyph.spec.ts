import { folderGlyph } from './folder-glyph';

describe('folderGlyph', () => {
  it('gives the standard root folders their own glyph', () => {
    expect(folderGlyph('projects', 'Projects')).toBe('projects');
    expect(folderGlyph('operations', 'projects')).toBe('operations');
    expect(folderGlyph('sandbox', 'projects')).toBe('sandbox');
    expect(folderGlyph('Archive', 'projects')).toBe('archive');
  });

  it('leaves other folders and nested namesakes alone', () => {
    expect(folderGlyph('reference', 'projects')).toBeUndefined();
    expect(folderGlyph('projects/archive', 'projects')).toBeUndefined();
    expect(folderGlyph('', '')).toBeUndefined();
  });
});
