package retention

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Schedule is a cron expression: five fields (minute, hour, day of month,
// month, day of week) or six with seconds first, as node-cron (and so
// docker-cleanup's CRON_EXPRESSION) accepts them. A field is *, a number,
// a range a-b, a step */n or a-b/n, or a list of these separated by commas;
// months and days of the week may be names (jan, mon). Day of week 0 and 7
// are Sunday. When both day fields are restricted, a day matching either
// one counts, as in cron. @hourly, @daily (@midnight), @weekly, @monthly
// and @yearly (@annually) are short forms.
type Schedule struct {
	sec, min, hour, dom, month, dow uint64
	domAny, dowAny                  bool
	loc                             *time.Location
}

var monthNames = map[string]int{"jan": 1, "feb": 2, "mar": 3, "apr": 4, "may": 5, "jun": 6, "jul": 7, "aug": 8, "sep": 9, "oct": 10, "nov": 11, "dec": 12}
var dayNames = map[string]int{"sun": 0, "mon": 1, "tue": 2, "wed": 3, "thu": 4, "fri": 5, "sat": 6}

// ParseSchedule parses a cron expression; times are in loc (nil: UTC).
func ParseSchedule(expr string, loc *time.Location) (*Schedule, error) {
	if loc == nil {
		loc = time.UTC
	}
	switch strings.TrimSpace(strings.ToLower(expr)) {
	case "@yearly", "@annually":
		expr = "0 0 1 1 *"
	case "@monthly":
		expr = "0 0 1 * *"
	case "@weekly":
		expr = "0 0 * * 0"
	case "@daily", "@midnight":
		expr = "0 0 * * *"
	case "@hourly":
		expr = "0 * * * *"
	}
	f := strings.Fields(expr)
	switch len(f) {
	case 5:
		f = append([]string{"0"}, f...)
	case 6:
	default:
		return nil, fmt.Errorf("schedule %q: want five fields (minute hour day month weekday), such as \"0 3 * * *\" for 3:00 every day", expr)
	}
	s := &Schedule{loc: loc}
	var err error
	parse := func(i int, lo, hi int, names map[string]int, what string) uint64 {
		if err != nil {
			return 0
		}
		var bits uint64
		bits, err = parseField(f[i], lo, hi, names)
		if err != nil {
			err = fmt.Errorf("schedule %q, %s: %w", expr, what, err)
		}
		return bits
	}
	s.sec = parse(0, 0, 59, nil, "seconds")
	s.min = parse(1, 0, 59, nil, "minute")
	s.hour = parse(2, 0, 23, nil, "hour")
	s.dom = parse(3, 1, 31, nil, "day of month")
	s.month = parse(4, 1, 12, monthNames, "month")
	s.dow = parse(5, 0, 7, dayNames, "day of week")
	if err != nil {
		return nil, err
	}
	if s.dow&(1<<7) != 0 {
		s.dow |= 1
	}
	s.domAny, s.dowAny = f[3] == "*" || f[3] == "?", f[5] == "*" || f[5] == "?"
	return s, nil
}

func parseField(field string, lo, hi int, names map[string]int) (uint64, error) {
	var bits uint64
	for part := range strings.SplitSeq(field, ",") {
		rng, stepStr, hasStep := strings.Cut(part, "/")
		step := 1
		if hasStep {
			n, err := strconv.Atoi(stepStr)
			if err != nil || n < 1 {
				return 0, fmt.Errorf("bad step %q", stepStr)
			}
			step = n
		}
		var a, b int
		switch {
		case rng == "*" || rng == "?":
			a, b = lo, hi
		case strings.Contains(rng, "-"):
			x, y, _ := strings.Cut(rng, "-")
			var err error
			if a, err = value(x, names); err != nil {
				return 0, err
			}
			if b, err = value(y, names); err != nil {
				return 0, err
			}
		default:
			v, err := value(rng, names)
			if err != nil {
				return 0, err
			}
			a, b = v, v
			if hasStep {
				b = hi
			}
		}
		if a < lo || b > hi || a > b {
			return 0, fmt.Errorf("%q is outside %d-%d", part, lo, hi)
		}
		for v := a; v <= b; v += step {
			bits |= 1 << v
		}
	}
	return bits, nil
}

func value(s string, names map[string]int) (int, error) {
	if v, ok := names[strings.ToLower(s)]; ok {
		return v, nil
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return 0, fmt.Errorf("%q is not a number", s)
	}
	return v, nil
}

func (s *Schedule) dayMatches(t time.Time) bool {
	dom := s.dom&(1<<t.Day()) != 0
	dow := s.dow&(1<<int(t.Weekday())) != 0
	if s.domAny || s.dowAny {
		return dom && dow
	}
	return dom || dow
}

// Next returns the first time after t that matches, or the zero time if
// none does within five years (such as 30 February).
func (s *Schedule) Next(t time.Time) time.Time {
	t = t.In(s.loc).Truncate(time.Second).Add(time.Second)
	limit := t.AddDate(5, 0, 0)
	for t.Before(limit) {
		if s.month&(1<<int(t.Month())) == 0 {
			t = time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, s.loc)
			continue
		}
		if !s.dayMatches(t) {
			t = time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, s.loc)
			continue
		}
		if s.hour&(1<<t.Hour()) == 0 {
			t = time.Date(t.Year(), t.Month(), t.Day(), t.Hour()+1, 0, 0, 0, s.loc)
			continue
		}
		if s.min&(1<<t.Minute()) == 0 {
			t = t.Truncate(time.Minute).Add(time.Minute)
			continue
		}
		if s.sec&(1<<t.Second()) == 0 {
			t = t.Add(time.Second)
			continue
		}
		return t
	}
	return time.Time{}
}
