import { formatMoment } from './scan-details';

describe('formatMoment', () => {
  it('gives nothing for a missing or zero time', () => {
    expect(formatMoment(undefined)).toBe('');
    expect(formatMoment('')).toBe('');
    // The zero time of the backend.
    expect(formatMoment('0001-01-01T00:00:00Z')).toBe('');
    expect(formatMoment('not a date')).toBe('');
  });

  it('shows only the time of day for a moment today', () => {
    const now = new Date();
    now.setHours(9, 42, 0, 0);
    const formatted = formatMoment(now.toISOString());
    expect(formatted).toContain('42');
    expect(formatted).not.toMatch(/\d{4}/);
  });

  it('adds the date for a moment on another day', () => {
    const formatted = formatMoment('2026-03-05T15:30:00Z');
    expect(formatted).toMatch(/Mar/);
  });
});
