import { addDays, addMonths, addWeeks, format, getDay, getWeek, startOfMonth, startOfWeek, endOfMonth } from 'date-fns'
import { toBrowserOffsetInstant } from './time-format'

const WEEK_STARTS_ON = 0
const WEEK_END_OFFSET = 5

/** A yyyy-MM-dd period key → that day's local midnight, as an offset instant. */
export function dateOnlyToOffsetInstant(dateString: string): string {
  return toBrowserOffsetInstant(new Date(`${dateString}T00:00:00`))
}

/** A yyyy-MM month key → that month's local midnight start, as an offset instant. */
export function monthKeyToOffsetInstant(monthKey: string): string {
  return toBrowserOffsetInstant(new Date(`${monthKey}-01T00:00:00`))
}

/**
 * Returns the Sunday-Friday work-week range for a date.
 * Saturdays belong to the following period, whose start is the next day.
 */
export function getWeekPeriodRange(date: Date): { start: string; end: string } {
  const periodDate = getDay(date) === 6 ? addDays(date, 1) : date
  const start = startOfWeek(periodDate, { weekStartsOn: WEEK_STARTS_ON })
  const end = addDays(start, WEEK_END_OFFSET)
  return {
    start: format(start, 'yyyy-MM-dd'),
    end: format(end, 'yyyy-MM-dd'),
  }
}

/**
 * Saturday belongs to the next Sunday-Friday period, so its event window starts
 * one day before the displayed week start. Custom date ranges remain unchanged.
 */
export function getWeekEventRange(weekStart: string, weekEnd: string): { start: string; end: string } {
  const start = new Date(`${weekStart}T00:00:00`)
  const end = new Date(`${weekEnd}T00:00:00`)
  const isWorkWeek = !Number.isNaN(start.getTime())
    && !Number.isNaN(end.getTime())
    && getDay(start) === WEEK_STARTS_ON
    && getDay(end) === WEEK_END_OFFSET
    && format(addDays(start, WEEK_END_OFFSET), 'yyyy-MM-dd') === weekEnd

  return {
    start: isWorkWeek ? format(addDays(start, -1), 'yyyy-MM-dd') : weekStart,
    end: weekEnd,
  }
}

/** Returns the Monday used to attribute a Sunday-Friday work week to a month. */
export function getWeekAttributionDate(weekStart: string): Date {
  return addDays(new Date(`${weekStart}T00:00:00`), 1)
}

/** Returns work weeks whose Monday falls inside the selected calendar month. */
export function getWeekPeriodsInMonth(date: Date): Array<{ start: string; end: string }> {
  const month = getMonthPeriodRange(date)
  let monday = startOfWeek(new Date(`${month.start}T00:00:00`), { weekStartsOn: 1 })
  if (format(monday, 'yyyy-MM-dd') < month.start) monday = addWeeks(monday, 1)

  const weeks: Array<{ start: string; end: string }> = []
  for (; format(monday, 'yyyy-MM-dd') <= month.end; monday = addWeeks(monday, 1)) {
    weeks.push(getWeekPeriodRange(addDays(monday, -1)))
  }
  return weeks
}

/** Week numbering follows the work week's Monday, keeping established report numbers. */
export function getWeekPeriodNumber(date: Date): number {
  const { start } = getWeekPeriodRange(date)
  return getWeek(getWeekAttributionDate(start), { weekStartsOn: 1 })
}

/**
 * Returns the calendar month range for a given date, including the monthKey.
 */
export function getMonthPeriodRange(date: Date): { monthKey: string; start: string; end: string } {
  const monthKey = format(date, 'yyyy-MM')
  const start = startOfMonth(date)
  const end = endOfMonth(date)
  return {
    monthKey,
    start: format(start, 'yyyy-MM-dd'),
    end: format(end, 'yyyy-MM-dd'),
  }
}

/**
 * Returns the calendar month range for a given monthKey (yyyy-MM format).
 */
export function getMonthPeriodRangeByKey(monthKey: string): { start: string; end: string } {
  // Parse yyyy-MM to create a date in that month
  const [year, month] = monthKey.split('-').map(Number)
  const date = new Date(year, month - 1, 1)
  const start = startOfMonth(date)
  const end = endOfMonth(date)
  return {
    start: format(start, 'yyyy-MM-dd'),
    end: format(end, 'yyyy-MM-dd'),
  }
}

/**
 * Returns the Sunday-Friday period immediately following the given start date.
 */
export function getNextWeekPeriodRange(weekStart: string): { start: string; end: string } {
  const [year, month, day] = weekStart.split('-').map(Number)
  const date = new Date(year, month - 1, day)
  return getWeekPeriodRange(addWeeks(date, 1))
}

/**
 * Returns the calendar month immediately following the given monthKey
 * (yyyy-MM), including its derived monthKey and range.
 */
export function getNextMonthPeriodRange(monthKey: string): { monthKey: string; start: string; end: string } {
  const [year, month] = monthKey.split('-').map(Number)
  const date = new Date(year, month - 1, 1)
  return getMonthPeriodRange(addMonths(date, 1))
}
