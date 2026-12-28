package weekly

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"time"
	_ "time/tzdata"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/store"
)

// Period holds inclusive calendar dates and the UTC boundaries fixed at revision time.
type Period struct {
	Start    string    `json:"start"`
	End      string    `json:"end"`
	TimeZone string    `json:"time_zone"`
	StartAt  time.Time `json:"start_at"`
	EndAt    time.Time `json:"end_at_exclusive"`
}

func FreezePeriod(period Period) (*Period, error) {
	if period.TimeZone == "" || period.TimeZone == "Local" {
		return nil, errors.New("请选择有效的 IANA 时区")
	}
	zone, err := time.LoadLocation(period.TimeZone)
	if err != nil {
		return nil, errors.New("请选择有效的 IANA 时区")
	}
	startDate, startErr := time.Parse(time.DateOnly, period.Start)
	endDate, endErr := time.Parse(time.DateOnly, period.End)
	if startErr != nil || endErr != nil || endDate.Before(startDate) {
		return nil, errors.New("请选择有效的周报起止日期，结束日期不能早于开始日期")
	}
	// Move via a UTC calendar date before resolving local midnight. This keeps
	// both dates correct across daylight-saving transitions and skipped dates.
	start := localDateBoundary(startDate, zone)
	end := localDateBoundary(endDate.AddDate(0, 0, 1), zone)
	if !end.After(start) || start.UTC().IsZero() || start.UTC().Year() < 1 || end.UTC().Year() > 9999 {
		return nil, errors.New("周报日期超出有效范围")
	}
	period.StartAt, period.EndAt = start.UTC(), end.UTC()
	return &period, nil
}

func localDateBoundary(day time.Time, zone *time.Location) time.Time {
	boundary := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, zone)
	wallDate := day.Format(time.DateOnly)
	zoneStart, zoneEnd := boundary.ZoneBounds()
	if boundary.Format(time.DateOnly) < wallDate && !zoneEnd.IsZero() {
		return zoneEnd
	}
	// A backward clock change can repeat local midnight. Start at the first one.
	if !zoneStart.IsZero() && zoneStart.Add(-time.Nanosecond).Format(time.DateOnly) == wallDate {
		_, previousOffset := zoneStart.Add(-time.Nanosecond).Zone()
		return day.Add(-time.Duration(previousOffset) * time.Second).In(zone)
	}
	return boundary
}

func TaskPeriod(task core.Task) *Period {
	value := task.Metadata["weekly_period"]
	if value == nil {
		return nil
	}
	var period Period
	encoded, err := json.Marshal(value)
	if err != nil || json.Unmarshal(encoded, &period) != nil || period.Start == "" || period.End == "" || period.TimeZone == "" ||
		period.StartAt.IsZero() || !period.EndAt.After(period.StartAt) {
		return nil
	}
	return &period
}

func SetTaskPeriod(task *core.Task, period *Period) {
	task.Metadata = maps.Clone(task.Metadata)
	if period == nil {
		delete(task.Metadata, "weekly_period")
		return
	}
	if task.Metadata == nil {
		task.Metadata = make(map[string]any)
	}
	task.Metadata["weekly_period"] = *period
}

func PeriodLabel(task core.Task) string {
	if period := TaskPeriod(task); period != nil {
		return fmt.Sprintf("%s 至 %s（%s）", period.Start, period.End, period.TimeZone)
	}
	return ""
}

// Window preserves the legacy inclusive UTC cutoff when no period was selected.
type Window struct {
	Start     time.Time
	End       time.Time
	TimeZone  string
	Exclusive bool
}

func EvidenceWindow(task core.Task, fallback time.Time) Window {
	if period := TaskPeriod(task); period != nil {
		return Window{Start: period.StartAt, End: period.EndAt, TimeZone: period.TimeZone, Exclusive: true}
	}
	fallback = fallback.UTC()
	return Window{Start: fallback.AddDate(0, 0, -7), End: fallback, TimeZone: "UTC"}
}

func ReviewWindow(task core.Task, asOf time.Time, intent *store.WeeklyIntentSnapshot) Window {
	if intent != nil && !intent.Start.IsZero() && !intent.End.IsZero() {
		return Window{Start: intent.Start, End: intent.End, TimeZone: intent.TimeZone, Exclusive: intent.EndExclusive}
	}
	if intent == nil {
		// Legacy snapshots predate selected periods, including after task revision.
		return EvidenceWindow(core.Task{}, asOf)
	}
	return EvidenceWindow(task, asOf)
}

func (w Window) EndExclusive() time.Time {
	if w.Exclusive {
		return w.End
	}
	return time.Time{}
}

func (w Window) Contains(at time.Time) bool {
	return !at.Before(w.Start) && !at.After(w.End) && (!w.Exclusive || !at.Equal(w.End))
}
