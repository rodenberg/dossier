/** A date of this Mac as yyyy-mm-dd. */
export function dayOf(value: Date): string {
  const two = (part: number) => String(part).padStart(2, '0');
  return `${value.getFullYear()}-${two(value.getMonth() + 1)}-${two(value.getDate())}`;
}

/** A stored time; its nanoseconds are cut to what every engine reads. */
export function parseTime(value: string): Date {
  return new Date(value.replace(/(\.\d{3})\d+/, '$1'));
}

/** The day some days before or after a date given as yyyy-mm-dd. */
export function shiftDay(date: string, days: number): string {
  const [year, month, day] = date.split('-').map(Number);
  return dayOf(new Date(year, month - 1, day + days));
}
