import { readableTextColor } from './project-tile';

describe('readableTextColor', () => {
  it('puts white text on dark swatches', () => {
    expect(readableTextColor('#087565')).toBe('#ffffff');
    expect(readableTextColor('#4A55D9')).toBe('#ffffff');
    expect(readableTextColor('#000000')).toBe('#ffffff');
  });

  it('puts dark text on light swatches', () => {
    expect(readableTextColor('#F5E663')).toBe('#10231f');
    expect(readableTextColor('#ffffff')).toBe('#10231f');
  });

  it('falls back to white for a value that is not a hex colour', () => {
    expect(readableTextColor('teal')).toBe('#ffffff');
    expect(readableTextColor('')).toBe('#ffffff');
  });
});
