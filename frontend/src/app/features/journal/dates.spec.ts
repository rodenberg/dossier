import { describe, expect, it } from 'vitest';
import { parseTime, shiftDay } from './dates';

describe('journal dates', () => {
  it('steps over the ends of months and years', () => {
    expect(shiftDay('2027-01-01', -1)).toBe('2026-12-31');
    expect(shiftDay('2026-02-28', 1)).toBe('2026-03-01');
  });

  it('reads a stored time with nanoseconds', () => {
    expect(parseTime('2026-12-22T19:00:00.123456789Z').getUTCHours()).toBe(19);
  });
});
