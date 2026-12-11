package llm

import "time"

// DailySchedule has one hard cap during the day and a higher one at night, when engineers'
// laptops don't need the model.
type DailySchedule struct {
	Day, Night int
	// Night window in minutes after midnight; it may wrap past midnight (22:00-06:00).
	From, To int
	Loc      *time.Location
}

func (s DailySchedule) HardCap(t time.Time) (int, bool) {
	lt := t.In(s.Loc)
	m := lt.Hour()*60 + lt.Minute()
	var night bool
	if s.From <= s.To {
		night = m >= s.From && m < s.To
	} else {
		night = m >= s.From || m < s.To
	}
	if night {
		return s.Night, true
	}
	return s.Day, false
}
