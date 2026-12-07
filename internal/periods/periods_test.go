package periods

import (
	"testing"
	"time"
)

func TestWeekRange(t *testing.T) {
	cases := []struct {
		name      string
		date      time.Time
		wantStart string
		wantEnd   string
	}{
		{"weekday", time.Date(2026, 10, 14, 13, 0, 0, 0, time.UTC), "2026-10-11", "2026-10-16"},
		{"sunday", time.Date(2026, 10, 11, 0, 0, 0, 0, time.UTC), "2026-10-11", "2026-10-16"},
		{"friday", time.Date(2026, 10, 16, 0, 0, 0, 0, time.UTC), "2026-10-11", "2026-10-16"},
		{"saturday advances", time.Date(2026, 10, 17, 0, 0, 0, 0, time.UTC), "2026-10-18", "2026-10-23"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			start, end := WeekRange(tc.date)
			if start != tc.wantStart || end != tc.wantEnd {
				t.Fatalf("WeekRange() = %s..%s, want %s..%s", start, end, tc.wantStart, tc.wantEnd)
			}
		})
	}
}

func TestNextWeekRange(t *testing.T) {
	start, end := NextWeekRange("2026-12-27")
	if start != "2027-01-03" || end != "2027-01-08" {
		t.Fatalf("NextWeekRange() = %s..%s", start, end)
	}
}

func TestMonthWeekStartRangeUsesMondayAttribution(t *testing.T) {
	start, end, ok := MonthWeekStartRange("2026-12-01", "2026-12-31")
	if !ok || start != "2026-12-06" || end != "2026-12-27" {
		t.Fatalf("MonthWeekStartRange() = %s..%s, ok=%v", start, end, ok)
	}

	start, end, ok = MonthWeekStartRange("2026-11-01", "2026-11-30")
	if !ok || start != "2026-11-01" || end != "2026-11-29" {
		t.Fatalf("November range = %s..%s, ok=%v", start, end, ok)
	}
}

func TestEventWindowStartIncludesOnlyBusinessWeekSaturday(t *testing.T) {
	if got := EventWindowStart("2026-11-29", "2026-12-04"); got != "2026-11-28" {
		t.Fatalf("business week event start = %s", got)
	}
	if got := EventWindowStart("2026-11-30", "2026-12-06"); got != "2026-11-30" {
		t.Fatalf("custom range event start = %s", got)
	}
}

func TestAttributionDateUsesMonday(t *testing.T) {
	got, ok := AttributionDate("2026-11-29")
	if !ok || got != "2026-11-30" {
		t.Fatalf("AttributionDate() = %s, ok=%v", got, ok)
	}
}
