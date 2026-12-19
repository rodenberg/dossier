import { tagKey } from './tag-input';

describe('tagKey', () => {
  it('normalises a label the way the backend builds a tag key', () => {
    expect(tagKey('Reporting')).toBe('reporting');
    expect(tagKey('  #Year   End ')).toBe('year-end');
    expect(tagKey('##finance')).toBe('finance');
  });

  it('treats composed and decomposed accents as the same tag', () => {
    expect(tagKey('Caf\u00e9')).toBe(tagKey('Cafe\u0301'));
  });

  it('gives an empty key for an empty label', () => {
    expect(tagKey('   ')).toBe('');
    expect(tagKey('#')).toBe('');
  });
});
