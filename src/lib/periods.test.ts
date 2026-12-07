import { describe, it, expect } from 'vitest'
import {
  getWeekPeriodRange,
  getWeekEventRange,
  getWeekAttributionDate,
  getWeekPeriodsInMonth,
  getWeekPeriodNumber,
  getMonthPeriodRange,
  getMonthPeriodRangeByKey,
  getNextWeekPeriodRange,
  getNextMonthPeriodRange,
  dateOnlyToOffsetInstant,
  monthKeyToOffsetInstant,
} from './periods'

describe('date-only and month keys expand to browser-offset midnights', () => {
  // The wire form: an RFC3339 instant with an explicit ±HH:MM offset, never a
  // UTC `Z` (which would shift an east-of-UTC zero point to the previous day).
  const WIRE_RE = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}[+-]\d{2}:\d{2}$/

  it('expands a date-only key to local midnight with the browser offset', () => {
    const result = dateOnlyToOffsetInstant('2026-11-03')

    expect(result).toMatch(WIRE_RE)
    const parsed = new Date(result)
    expect(parsed.getFullYear()).toBe(2026)
    expect(parsed.getMonth()).toBe(10)
    expect(parsed.getDate()).toBe(3)
    expect(parsed.getHours()).toBe(0)
    expect(parsed.getMinutes()).toBe(0)
    expect(parsed.getSeconds()).toBe(0)
  })

  it('expands a month key to the first day at local midnight', () => {
    const result = monthKeyToOffsetInstant('2026-11')

    expect(result).toMatch(WIRE_RE)
    const parsed = new Date(result)
    expect(parsed.getFullYear()).toBe(2026)
    expect(parsed.getMonth()).toBe(10)
    expect(parsed.getDate()).toBe(1)
    expect(parsed.getHours()).toBe(0)
  })
})

describe('getWeekPeriodRange', () => {
  it('returns Sunday-Friday for a weekday', () => {
    // Wednesday 2026-10-14
    const date = new Date(2026, 9, 14)
    const result = getWeekPeriodRange(date)
    expect(result).toEqual({
      start: '2026-10-11', // Sunday
      end: '2026-10-16', // Friday
    })
  })

  it('keeps Sunday and Friday in the same period', () => {
    const sunday = new Date(2026, 9, 11)
    const friday = new Date(2026, 9, 16)
    const result = getWeekPeriodRange(sunday)
    expect(result).toEqual({
      start: '2026-10-11',
      end: '2026-10-16',
    })
    expect(getWeekPeriodRange(friday)).toEqual(result)
  })

  it('assigns Saturday to the following period', () => {
    const saturday = new Date(2026, 9, 17)
    expect(getWeekPeriodRange(saturday)).toEqual({
      start: '2026-10-18',
      end: '2026-10-23',
    })
  })

  it('handles a work week that starts in the prior month', () => {
    const date = new Date(2026, 9, 2)
    const result = getWeekPeriodRange(date)
    expect(result).toEqual({
      start: '2026-09-27',
      end: '2026-10-02',
    })
  })
})

describe('weekly attribution and event windows', () => {
  it('includes the Saturday immediately before the displayed Sunday-Friday period', () => {
    expect(getWeekEventRange('2026-11-29', '2026-12-04')).toEqual({
      start: '2026-11-28',
      end: '2026-12-04',
    })
    expect(getWeekEventRange('2026-11-30', '2026-12-06')).toEqual({
      start: '2026-11-30',
      end: '2026-12-06',
    })
  })

  it('attributes the period to its Monday for month grouping', () => {
    expect(getWeekAttributionDate('2026-11-29')).toEqual(new Date(2026, 10, 30))
  })

  it('lists monthly periods by their Monday workday', () => {
    expect(getWeekPeriodsInMonth(new Date(2026, 11, 1))).toEqual([
      { start: '2026-12-06', end: '2026-12-11' },
      { start: '2026-12-13', end: '2026-12-18' },
      { start: '2026-12-20', end: '2026-12-25' },
      { start: '2026-12-27', end: '2027-01-01' },
    ])
  })

  it('keeps report week numbers based on the Monday workday', () => {
    expect(getWeekPeriodNumber(new Date(2026, 10, 29))).toBe(49)
  })
})

describe('getMonthPeriodRange', () => {
  it('should return month key and range for a date', () => {
    const date = new Date(2026, 9, 14) // Oct 14, 2026
    const result = getMonthPeriodRange(date)
    expect(result).toEqual({
      monthKey: '2026-10',
      start: '2026-10-01',
      end: '2026-10-31',
    })
  })

  it('should handle February in non-leap year', () => {
    const date = new Date(2025, 1, 15) // Feb 15, 2025
    const result = getMonthPeriodRange(date)
    expect(result).toEqual({
      monthKey: '2025-02',
      start: '2025-02-01',
      end: '2025-02-28',
    })
  })

  it('should handle February in leap year', () => {
    const date = new Date(2024, 1, 15) // Feb 15, 2024
    const result = getMonthPeriodRange(date)
    expect(result).toEqual({
      monthKey: '2024-02',
      start: '2024-02-01',
      end: '2024-02-29',
    })
  })

  it('should handle December', () => {
    const date = new Date(2026, 11, 25) // Dec 25, 2026
    const result = getMonthPeriodRange(date)
    expect(result).toEqual({
      monthKey: '2026-12',
      start: '2026-12-01',
      end: '2026-12-31',
    })
  })
})

describe('getMonthPeriodRangeByKey', () => {
  it('should return range for a month key', () => {
    const result = getMonthPeriodRangeByKey('2026-10')
    expect(result).toEqual({
      start: '2026-10-01',
      end: '2026-10-31',
    })
  })

  it('should handle February in non-leap year', () => {
    const result = getMonthPeriodRangeByKey('2025-02')
    expect(result).toEqual({
      start: '2025-02-01',
      end: '2025-02-28',
    })
  })

  it('should handle February in leap year', () => {
    const result = getMonthPeriodRangeByKey('2024-02')
    expect(result).toEqual({
      start: '2024-02-01',
      end: '2024-02-29',
    })
  })

  it('should handle December', () => {
    const result = getMonthPeriodRangeByKey('2026-12')
    expect(result).toEqual({
      start: '2026-12-01',
      end: '2026-12-31',
    })
  })

  it('should handle January', () => {
    const result = getMonthPeriodRangeByKey('2026-01')
    expect(result).toEqual({
      start: '2026-01-01',
      end: '2026-01-31',
    })
  })
})

describe('getNextWeekPeriodRange', () => {
  it('returns the next Sunday-Friday period', () => {
    const result = getNextWeekPeriodRange('2026-10-11')
    expect(result).toEqual({
      start: '2026-10-18',
      end: '2026-10-23',
    })
  })

  it('should roll over a year boundary', () => {
    const result = getNextWeekPeriodRange('2026-12-27')
    expect(result).toEqual({
      start: '2027-01-03',
      end: '2027-01-08',
    })
  })
})

describe('getNextMonthPeriodRange', () => {
  it('should return the calendar month after the given month key', () => {
    const result = getNextMonthPeriodRange('2026-10')
    expect(result).toEqual({
      monthKey: '2026-11',
      start: '2026-11-01',
      end: '2026-11-30',
    })
  })

  it('should roll over a year boundary', () => {
    const result = getNextMonthPeriodRange('2026-12')
    expect(result).toEqual({
      monthKey: '2027-01',
      start: '2027-01-01',
      end: '2027-01-31',
    })
  })

  it('should handle February in a leap year', () => {
    const result = getNextMonthPeriodRange('2024-01')
    expect(result).toEqual({
      monthKey: '2024-02',
      start: '2024-02-01',
      end: '2024-02-29',
    })
  })
})
