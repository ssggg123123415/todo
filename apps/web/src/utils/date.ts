export function pad2(value: number): string {
  return String(value).padStart(2, '0');
}

/** 本地时区的 YYYY-MM-DD，避免 toISOString 的 UTC 偏移。 */
export function toDateString(date: Date): string {
  return `${date.getFullYear()}-${pad2(date.getMonth() + 1)}-${pad2(date.getDate())}`;
}

export function todayDateString(): string {
  return toDateString(new Date());
}

export function shiftDate(date: string, days: number): string {
  const [year, month, day] = date.split('-').map(Number);
  const shifted = new Date(year, (month ?? 1) - 1, (day ?? 1) + days, 12);
  return toDateString(shifted);
}

export function isSameLocalDate(isoDateTime: string, date = todayDateString()): boolean {
  return toDateString(new Date(isoDateTime)) === date;
}

/** 当前自然月区间，用于 mock 预算与聚合。 */
export function currentMonthRange(now = new Date()): { start: string; end: string } {
  const start = new Date(now.getFullYear(), now.getMonth(), 1, 12);
  const end = new Date(now.getFullYear(), now.getMonth() + 1, 0, 12);
  return { start: toDateString(start), end: toDateString(end) };
}
