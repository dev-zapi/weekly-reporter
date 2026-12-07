---
status: accepted
---

# Sunday-Friday reporting periods with Saturday assigned forward

Weekly work reports and plans use a Sunday-Friday displayed period. A date from Sunday through Friday belongs to the period beginning that Sunday. Saturday is assigned to the following period, whose Sunday is the next day.

Report event snapshots include the Saturday immediately before the displayed Sunday-Friday dates. Thus each Saturday's work is kept with the following work week without expanding the visible report period. Arbitrary date ranges retain their exact event-window start.

Weekly plans use the same Sunday-Friday keys. Their month attribution uses the included Monday workday, preserving the existing Monday-based week-to-month relationship. A Sunday-Friday week that crosses a month boundary belongs to the month containing its Monday.

The month-to-week association remains stable under this re-keying because the new Sunday key is exactly one day before the old Monday key, and the attribution date is that following Monday. Migration 0041 re-keys existing Monday-Sunday period-plan rows to Sunday-Friday keys without rewriting items, comments, or parent links. Existing reports and snapshots retain their original date ranges as historical records.

## Considered Options

- Sunday-Friday with Saturday assigned forward, matching the existing work-week note and keeping displayed reports to six days.
- Sunday-Saturday, which would put Saturday in the period ending that day and conflict with the established reporting convention.
- Monday-Sunday, which does not match the reporting period the user uses.

## Consequences

- Report creation UI, weekly plan views, month-plan attribution, and timeline weekly grouping share one date-range implementation per runtime.
- Report preview and create include the preceding Saturday in factual event snapshots for a Sunday-Friday period.
- Existing week-plan keys are re-keyed once. Existing final reports remain historical.
- Calendar week numbers continue to use the Monday workday, preserving familiar report titles.
