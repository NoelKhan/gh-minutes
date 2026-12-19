package report

import (
	"math"
	"time"
)

// Forecast projects the month-end total two ways and keeps the higher one as
// the headline, because a budget gate should err on the side of warning:
//
//   - linear: month-to-date spread over the days elapsed, times the days in the month;
//   - recent: month-to-date plus the last 7 days' daily rate for the days left.
type Forecast struct {
	MonthToDate float64   `json:"month_to_date"`
	Linear      float64   `json:"linear"`
	Recent      float64   `json:"recent_7_day"`
	Headline    float64   `json:"headline"`
	QuotaPct    float64   `json:"headline_pct_of_quota"`
	DaysElapsed float64   `json:"days_elapsed"`
	DaysInMonth int       `json:"days_in_month"`
	Complete    bool      `json:"month_complete"`
	CrossesOn   string    `json:"crosses_quota_on,omitempty"` // YYYY-MM-DD at the recent rate
	Daily       []float64 `json:"daily_billed"`
}

func forecast(all []costed, opt Options) Forecast {
	start := opt.Month
	end := start.AddDate(0, 1, 0)
	days := int(end.Sub(start).Hours() / 24)
	f := Forecast{DaysInMonth: days, Daily: make([]float64, days)}
	now := opt.Now.UTC()
	weekAgo := now.Add(-7 * 24 * time.Hour)
	var last7 float64
	for _, c := range all {
		if c.cost.Billed == 0 {
			continue
		}
		t := c.run.CreatedAt
		f.MonthToDate += c.cost.Billed
		if i := int(t.Sub(start).Hours() / 24); i >= 0 && i < days {
			f.Daily[i] += c.cost.Billed
		}
		if !t.Before(weekAgo) && t.Before(now) {
			last7 += c.cost.Billed
		}
	}
	for i := range f.Daily {
		f.Daily[i] = round1(f.Daily[i])
	}
	f.MonthToDate = round1(f.MonthToDate)
	if !now.Before(end) {
		f.Complete = true
		f.DaysElapsed = float64(days)
		f.Linear, f.Recent, f.Headline = f.MonthToDate, f.MonthToDate, f.MonthToDate
	} else {
		elapsed := math.Max(now.Sub(start).Hours()/24, 1.0/24) // at least an hour
		f.DaysElapsed = round1(elapsed)
		left := float64(days) - elapsed
		window := math.Min(7, elapsed)
		rate := last7 / window
		f.Linear = round1(f.MonthToDate / elapsed * float64(days))
		f.Recent = round1(f.MonthToDate + rate*left)
		f.Headline = math.Max(f.Linear, f.Recent)
		if opt.Quota > 0 && f.MonthToDate < opt.Quota && rate > 0 && f.Recent >= opt.Quota {
			d := (opt.Quota - f.MonthToDate) / rate
			f.CrossesOn = now.Add(time.Duration(d * 24 * float64(time.Hour))).Format("2006-01-02")
		} else if opt.Quota > 0 && f.MonthToDate >= opt.Quota {
			f.CrossesOn = "already"
		}
	}
	if opt.Quota > 0 {
		f.QuotaPct = round1(f.Headline / opt.Quota * 100)
	}
	return f
}
