-- Re-key existing Monday-Sunday plan rows to Sunday-Friday work periods.
-- Monday attribution stays on the same calendar date, preserving month links.
UPDATE period_plans
SET period_start = date(period_start, '-1 day'),
    period_end = date(period_end, '-2 days')
WHERE scope = 'week'
  AND strftime('%w', period_start) = '1'
  AND strftime('%w', period_end) = '0'
  AND julianday(period_end) - julianday(period_start) = 6;
