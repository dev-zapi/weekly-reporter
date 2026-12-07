// Package periods defines the date semantics shared by the Go API's weekly
// reports, plans, and event queries.
package periods

import (
	"time"
)

const dateLayout = "2006-01-02"

// WeekRange returns the Sunday-Friday work period for date. Saturday belongs
// to the period that starts on the following Sunday.
func WeekRange(date time.Time) (start, end string) {
	day := time.Date(date.Year(), date.Month(), date.Day(), 0, 0, 0, 0, date.Location())
	if day.Weekday() == time.Saturday {
		day = day.AddDate(0, 0, 1)
	}
	first := day.AddDate(0, 0, -int(day.Weekday()))
	last := first.AddDate(0, 0, 5)
	return first.Format(dateLayout), last.Format(dateLayout)
}

// NextWeekRange returns the next Sunday-Friday period from a stored Sunday key.
func NextWeekRange(weekStart string) (start, end string) {
	date, err := time.Parse(dateLayout, weekStart)
	if err != nil {
		return "", ""
	}
	return WeekRange(date.AddDate(0, 0, 7))
}

// AttributionDate returns the Monday workday used to assign a week to a month.
func AttributionDate(weekStart string) (string, bool) {
	date, err := time.Parse(dateLayout, weekStart)
	if err != nil {
		return "", false
	}
	return date.AddDate(0, 0, 1).Format(dateLayout), true
}

// MonthWeekStartRange returns period-start keys for work weeks whose Monday
// attribution date falls inside the given calendar month.
func MonthWeekStartRange(monthStart, monthEnd string) (start, end string, ok bool) {
	first, err := time.Parse(dateLayout, monthStart)
	if err != nil {
		return "", "", false
	}
	last, err := time.Parse(dateLayout, monthEnd)
	if err != nil || last.Before(first) {
		return "", "", false
	}

	firstMonday := first
	for firstMonday.Weekday() != time.Monday {
		firstMonday = firstMonday.AddDate(0, 0, 1)
	}
	lastMonday := last
	for lastMonday.Weekday() != time.Monday {
		lastMonday = lastMonday.AddDate(0, 0, -1)
	}
	return firstMonday.AddDate(0, 0, -1).Format(dateLayout),
		lastMonday.AddDate(0, 0, -1).Format(dateLayout), true
}

// EventWindowStart assigns the Saturday before a Sunday-Friday period to that
// period. Other explicit date ranges keep their exact start date.
func EventWindowStart(weekStart, weekEnd string) string {
	start, err := time.Parse(dateLayout, weekStart)
	if err != nil {
		return weekStart
	}
	end, err := time.Parse(dateLayout, weekEnd)
	if err != nil || start.Weekday() != time.Sunday || end.Weekday() != time.Friday ||
		end.Sub(start) != 5*24*time.Hour {
		return weekStart
	}
	return start.AddDate(0, 0, -1).Format(dateLayout)
}
