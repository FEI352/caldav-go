package caldav

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ---------- RRULE single-date occurrence evaluation ----------
// Mirrors sync_caldav_to_dailynote.get_caldav_events_for_date semantics for the
// common rule shapes (DAILY/WEEKLY/MONTHLY/YEARLY + INTERVAL/COUNT/UNTIL/BY*).
// Occurrences are returned as HKT wall-clock times on the target date.

type rrule struct {
	Freq      string
	Interval  int
	Count     int // 0 = unbounded
	Until     time.Time
	HasUntil  bool
	UntilDate bool
	ByDay     []string // raw tokens e.g. MO, -1FR
	ByMonthDay []int
	ByMonth   []int
	ByYearDay []int
	ByHour    []int
	ByMinute  []int
	Wkst      string
}

func parseRRule(s string) *rrule {
	r := &rrule{Interval: 1, Wkst: "MO"}
	for _, part := range strings.Split(s, ";") {
		kv := strings.SplitN(part, "=", 2)
		if len(kv) != 2 {
			continue
		}
		k := strings.ToUpper(strings.TrimSpace(kv[0]))
		v := strings.TrimSpace(kv[1])
		switch k {
		case "FREQ":
			r.Freq = strings.ToUpper(v)
		case "INTERVAL":
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				r.Interval = n
			}
		case "COUNT":
			if n, err := strconv.Atoi(v); err == nil {
				r.Count = n
			}
		case "UNTIL":
			r.HasUntil = true
			if t, err := time.Parse("20060102T150405Z", v); err == nil {
				r.Until = t
			} else if t, err := time.Parse("20060102T150405", v); err == nil {
				r.Until = time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), 0, hkt)
			} else if t, err := time.Parse("20060102", v); err == nil {
				r.UntilDate = true
				r.Until = time.Date(t.Year(), t.Month(), t.Day(), 23, 59, 59, 0, hkt)
			}
		case "BYDAY", "BYWEEKDAY":
			for _, x := range strings.Split(v, ",") {
				r.ByDay = append(r.ByDay, strings.ToUpper(strings.TrimSpace(x)))
			}
		case "BYMONTHDAY":
			r.ByMonthDay = parseIntList(v)
		case "BYMONTH":
			r.ByMonth = parseIntList(v)
		case "BYYEARDAY":
			r.ByYearDay = parseIntList(v)
		case "BYHOUR":
			r.ByHour = parseIntList(v)
		case "BYMINUTE":
			r.ByMinute = parseIntList(v)
		case "WKST":
			r.Wkst = strings.ToUpper(v)
		}
	}
	return r
}

func parseIntList(v string) []int {
	var out []int
	for _, x := range strings.Split(v, ",") {
		if n, err := strconv.Atoi(strings.TrimSpace(x)); err == nil {
			out = append(out, n)
		}
	}
	return out
}

func weekdayOf(tok string) time.Weekday {
	switch tok {
	case "MO":
		return time.Monday
	case "TU":
		return time.Tuesday
	case "WE":
		return time.Wednesday
	case "TH":
		return time.Thursday
	case "FR":
		return time.Friday
	case "SA":
		return time.Saturday
	default:
		return time.Sunday
	}
}

func daysInMonth(y int, m time.Month) int {
	return time.Date(y, m+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

func (r *rrule) byMonthDayMatch(d time.Time) bool {
	if len(r.ByMonthDay) == 0 {
		return false
	}
	dim := daysInMonth(d.Year(), d.Month())
	for _, n := range r.ByMonthDay {
		day := n
		if day < 0 {
			day = dim + n + 1
		}
		if d.Day() == day {
			return true
		}
	}
	return false
}

// byDayMatchMonthly checks BYDAY within a month (ordinal aware).
func (r *rrule) byDayMatchMonthly(d time.Time) bool {
	for _, tok := range r.ByDay {
		wd, ord := splitByDay(tok)
		if wd != d.Weekday() {
			continue
		}
		if ord == 0 {
			return true
		}
		if ord > 0 {
			if (d.Day()-1)/7+1 == ord {
				return true
			}
		} else {
			dim := daysInMonth(d.Year(), d.Month())
			if (dim-d.Day())/7+1 == -ord {
				return true
			}
		}
	}
	return false
}

func splitByDay(tok string) (time.Weekday, int) {
	// tok like MO, -1FR, +2TU, 20MO
	i := 0
	sign := 1
	if i < len(tok) && (tok[i] == '+' || tok[i] == '-') {
		if tok[i] == '-' {
			sign = -1
		}
		i++
	}
	j := i
	for j < len(tok) && tok[j] >= '0' && tok[j] <= '9' {
		j++
	}
	ord := 0
	if j > i {
		n, _ := strconv.Atoi(tok[i:j])
		ord = sign * n
	}
	return weekdayOf(tok[j:]), ord
}

func (r *rrule) monthMatch(d time.Time, start time.Time) bool {
	if len(r.ByMonth) > 0 {
		ok := false
		for _, m := range r.ByMonth {
			if int(d.Month()) == m {
				ok = true
			}
		}
		if !ok {
			return false
		}
	}
	if len(r.ByYearDay) > 0 {
		yday := d.YearDay()
		ydays := 365
		if d.Year()%4 == 0 && (d.Year()%100 != 0 || d.Year()%400 == 0) {
			ydays = 366
		}
		for _, n := range r.ByYearDay {
			day := n
			if day < 0 {
				day = ydays + n + 1
			}
			if yday == day {
				return true
			}
		}
		return false
	}
	if len(r.ByMonthDay) > 0 {
		return r.byMonthDayMatch(d)
	}
	if len(r.ByDay) > 0 {
		if r.Freq == "MONTHLY" || r.Freq == "YEARLY" {
			// ordinal only applies monthly; yearly plain BYDAY w/ ordinal = within year — approximate monthly
			return r.byDayMatchMonthly(d)
		}
		for _, tok := range r.ByDay {
			wd, _ := splitByDay(tok)
			if wd == d.Weekday() {
				return true
			}
		}
		return false
	}
	// default: same day-of-month (monthly) / same month+day (yearly)
	if r.Freq == "YEARLY" {
		if len(r.ByMonth) > 0 {
			return d.Day() == start.Day()
		}
		return d.Month() == start.Month() && d.Day() == start.Day()
	}
	return d.Day() == start.Day()
}

// calendarDaysBetween returns the signed number of calendar days from a's local
// calendar date to b's local calendar date, ignoring clock time and DST offsets.
func calendarDaysBetween(a, b time.Time) int {
	ay, am, ad := a.Date()
	by, bm, bd := b.Date()
	a0 := time.Date(ay, am, ad, 0, 0, 0, 0, time.UTC)
	b0 := time.Date(by, bm, bd, 0, 0, 0, 0, time.UTC)
	return int(b0.Sub(a0) / (24 * time.Hour))
}

func (r *rrule) dayMatches(d time.Time, start time.Time) bool {
	switch r.Freq {
	case "DAILY":
		diff := calendarDaysBetween(start, d)
		if diff < 0 || diff%r.Interval != 0 {
			return false
		}
		if len(r.ByMonth) > 0 {
			ok := false
			for _, m := range r.ByMonth {
				if int(d.Month()) == m {
					ok = true
				}
			}
			if !ok {
				return false
			}
		}
		if len(r.ByMonthDay) > 0 && !r.byMonthDayMatch(d) {
			return false
		}
		if len(r.ByDay) > 0 {
			ok := false
			for _, tok := range r.ByDay {
				wd, _ := splitByDay(tok)
				if wd == d.Weekday() {
					ok = true
				}
			}
			if !ok {
				return false
			}
		}
		return true
	case "WEEKLY":
		wkst := weekdayOf(r.Wkst)
		startDay := time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, start.Location())
		dDay := time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, d.Location())
		startWeek := startDay.AddDate(0, 0, -((int(start.Weekday()) - int(wkst) + 7) % 7))
		dWeek := dDay.AddDate(0, 0, -((int(d.Weekday()) - int(wkst) + 7) % 7))
		weeks := calendarDaysBetween(startWeek, dWeek) / 7
		if weeks < 0 || weeks%r.Interval != 0 {
			return false
		}
		if len(r.ByDay) == 0 {
			return d.Weekday() == start.Weekday()
		}
		for _, tok := range r.ByDay {
			wd, _ := splitByDay(tok)
			if wd == d.Weekday() {
				return true
			}
		}
		return false
	case "MONTHLY":
		mdiff := (d.Year()-start.Year())*12 + int(d.Month()) - int(start.Month())
		if mdiff < 0 || mdiff%r.Interval != 0 {
			return false
		}
		return r.monthMatch(d, start)
	case "YEARLY":
		ydiff := d.Year() - start.Year()
		if ydiff < 0 || ydiff%r.Interval != 0 {
			return false
		}
		return r.monthMatch(d, start)
	case "HOURLY", "MINUTELY", "SECONDLY":
		// Sub-daily frequencies: handled by caller time expansion only for the
		// trivial same-day case; treat day as matching and expand in timesOfDay.
		return true
	default:
		return false
	}
}

func (r *rrule) timesOfDay(start time.Time) [][3]int {
	hours := r.ByHour
	if len(hours) == 0 {
		hours = []int{start.Hour()}
	}
	mins := r.ByMinute
	if len(mins) == 0 {
		mins = []int{start.Minute()}
	}
	var out [][3]int
	for _, h := range hours {
		for _, m := range mins {
			out = append(out, [3]int{h, m, start.Second()})
		}
	}
	return out
}

// OccurrencesOnDate returns HKT wall times of occurrences on target (YYYY-MM-DD in HKT).
func OccurrencesOnDate(startHKT time.Time, ruleStr string, target time.Time) []time.Time {
	r := parseRRule(ruleStr)
	if r.Freq == "" {
		return nil
	}
	startDate := time.Date(startHKT.Year(), startHKT.Month(), startHKT.Day(), 0, 0, 0, 0, hkt)
	targetDate := time.Date(target.Year(), target.Month(), target.Day(), 0, 0, 0, 0, hkt)
	if targetDate.Before(startDate) {
		return nil
	}
	count := 0
	var out []time.Time
	// day-step from start date to target date (cap ~55 years of days)
	days := calendarDaysBetween(startDate, targetDate)
	if days > 20000 {
		return nil
	}
	times := r.timesOfDay(startHKT)
	for i := 0; i <= days; i++ {
		d := startDate.AddDate(0, 0, i)
		if !r.dayMatches(d, startHKT) {
			continue
		}
		for _, tt := range times {
			occ := time.Date(d.Year(), d.Month(), d.Day(), tt[0], tt[1], tt[2], 0, hkt)
			if occ.Before(startHKT) {
				continue
			}
			if r.HasUntil && occ.After(r.Until) {
				return sortedTimes(out)
			}
			count++
			if r.Count > 0 && count > r.Count {
				return sortedTimes(out)
			}
			if d.Equal(targetDate) {
				out = append(out, occ)
			}
		}
		if r.Count > 0 && count >= r.Count && !d.Equal(targetDate) {
			break
		}
	}
	return sortedTimes(out)
}

func sortedTimes(in []time.Time) []time.Time {
	for i := 1; i < len(in); i++ {
		for j := i; j > 0 && in[j].Before(in[j-1]); j-- {
			in[j], in[j-1] = in[j-1], in[j]
		}
	}
	return in
}

// pyTimedeltaStr mirrors str(timedelta) for inspect TRIGGER rendering.
func pyTimedeltaStr(d time.Duration) string {
	if d == 0 {
		return "0:00:00"
	}
	neg := d < 0
	if neg {
		d = -d
	}
	totalSec := int(d.Seconds())
	days := totalSec / 86400
	rem := totalSec % 86400
	hh := rem / 3600
	mm := (rem % 3600) / 60
	ss := rem % 60
	core := fmt.Sprintf("%d:%02d:%02d", hh, mm, ss)
	if days > 0 {
		word := "days"
		if days == 1 {
			word = "day"
		}
		if neg {
			// Python normalizes negatives: -1 day, 23:45:00 style
			return fmtDurationNeg(days, hh, mm, ss)
		}
		return fmt.Sprintf("%d %s, %s", days, word, core)
	}
	if neg {
		return "-" + core
	}
	return core
}

func fmtDurationNeg(days, hh, mm, ss int) string {
	// negative timedelta: -(days, hh:mm:ss) renders as "-N day(s), H:MM:SS" with
	// the time part being (24:00:00 - positive time) when positive time != 0.
	// Our caller passes already-absolute components with days>0 only when neg
	// original had days component after normalization in caller; keep simple:
	word := "days"
	if days == 1 {
		word = "day"
	}
	if hh == 0 && mm == 0 && ss == 0 {
		return fmt.Sprintf("-%d %s, 0:00:00", days, word)
	}
	invH := 23 - hh
	invM := 59 - mm
	invS := 60 - ss
	if invS == 60 {
		invS = 0
		invM++
	}
	if invM == 60 {
		invM = 0
		invH++
	}
	return fmt.Sprintf("-%d %s, %d:%02d:%02d", days, word, invH, invM, invS)
}

// ParseICSDuration parses PnW / PnDTnHnMnS (with optional leading -).
func ParseICSDuration(s string) (time.Duration, bool) {
	orig := s
	neg := false
	if strings.HasPrefix(s, "-") {
		neg = true
		s = s[1:]
	} else if strings.HasPrefix(s, "+") {
		s = s[1:]
	}
	if !strings.HasPrefix(s, "P") {
		return 0, false
	}
	s = s[1:]
	var d time.Duration
	num := ""
	flush := func(unit byte) bool {
		if num == "" {
			return true
		}
		n, err := strconv.Atoi(num)
		if err != nil {
			return false
		}
		num = ""
		switch unit {
		case 'W':
			d += time.Duration(n) * 7 * 24 * time.Hour
		case 'D':
			d += time.Duration(n) * 24 * time.Hour
		case 'H':
			d += time.Duration(n) * time.Hour
		case 'M':
			d += time.Duration(n) * time.Minute
		case 'S':
			d += time.Duration(n) * time.Second
		}
		return true
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= '0' && c <= '9' {
			num += string(c)
			continue
		}
		if !flush(c) {
			return 0, false
		}
	}
	_ = orig
	if neg {
		d = -d
	}
	return d, true
}
