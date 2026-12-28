package handlers

import (
	"testing"
	"time"

	"car-backend/pkg/models"
)

func TestRideStartTimesUseLocalDays(t *testing.T) {
	la, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		t.Skip(err)
	}
	day := func(month time.Month, d int) time.Time { return time.Date(2026, month, d, 0, 0, 0, 0, la).UTC() }
	evening := time.Date(2026, 3, 6, 18, 30, 0, 0, la).UTC() // already March 7 in UTC
	end, friday := day(3, 9), 5

	cases := []struct {
		kind string
		end  *time.Time
		dow  *int
		want []string
	}{
		{"one_time", nil, nil, []string{"2026-03-06 18:30"}},
		// Clocks change on March 8; the ride stays at 6:30 PM
		{"daily", &end, nil, []string{"2026-03-06 18:30", "2026-03-07 18:30", "2026-03-08 18:30", "2026-03-09 18:30"}},
		{"weekly", &end, &friday, []string{"2026-03-06 18:30"}},
	}
	for _, c := range cases {
		got := rideStartTimes(&models.CarpoolSchedule{ScheduleType: c.kind, StartDate: day(3, 6), EndDate: c.end, StartTime: evening, DayOfWeek: c.dow}, la)
		if len(got) != len(c.want) {
			t.Errorf("%s: got %v", c.kind, got)
			continue
		}
		for i := range got {
			if s := got[i].In(la).Format("2006-01-02 15:04"); s != c.want[i] {
				t.Errorf("%s: ride %d at %s, want %s", c.kind, i, s, c.want[i])
			}
		}
	}

	open := rideStartTimes(&models.CarpoolSchedule{ScheduleType: "weekly", StartDate: day(3, 6), StartTime: evening, DayOfWeek: &friday}, la)
	if len(open) != 14 {
		t.Errorf("weekly without an end: got %d rides, want 14 over three months", len(open))
	}
}
