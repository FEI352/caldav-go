package caldav

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

func newUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x@hermes", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func canonicalRRule(s string) string {
	parts := map[string]string{}
	var order []string
	for _, seg := range strings.Split(s, ";") {
		kv := strings.SplitN(seg, "=", 2)
		if len(kv) != 2 {
			continue
		}
		k := strings.ToUpper(strings.TrimSpace(kv[0]))
		parts[k] = strings.TrimSpace(kv[1])
		order = append(order, k)
	}
	pref := []string{"FREQ", "UNTIL", "COUNT", "INTERVAL", "BYSECOND", "BYMINUTE", "BYHOUR", "BYDAY", "BYMONTHDAY", "BYYEARDAY", "BYWEEKNO", "BYMONTH", "BYSETPOS", "WKST"}
	var out []string
	seen := map[string]bool{}
	for _, k := range pref {
		if v, ok := parts[k]; ok {
			out = append(out, k+"="+v)
			seen[k] = true
		}
	}
	for _, k := range order {
		if !seen[k] {
			out = append(out, k+"="+parts[k])
			seen[k] = true
		}
	}
	return strings.Join(out, ";")
}

func buildEventICS(summary, dateStr, startTime string, durationMin int, desc, rruleStr string) (string, string) {
	uid := newUID()
	hh, _ := strconv.Atoi(strings.Split(startTime, ":")[0])
	mm := 0
	if p := strings.Split(startTime, ":"); len(p) > 1 {
		mm, _ = strconv.Atoi(p[1])
	}
	yp := strings.Split(dateStr, "-")
	y, _ := strconv.Atoi(yp[0])
	mo, _ := strconv.Atoi(yp[1])
	dy, _ := strconv.Atoi(yp[2])
	start := time.Date(y, time.Month(mo), dy, hh, mm, 0, 0, hkt)
	end := start.Add(time.Duration(durationMin) * time.Minute)
	if desc == "" {
		desc = summary
	}
	ev := &Comp{Name: "VEVENT"}
	ev.Props = append(ev.Props, &Prop{Name: "UID", Value: uid})
	ev.Props = append(ev.Props, &Prop{Name: "SUMMARY", Value: escapeText(summary)})
	ev.Props = append(ev.Props, &Prop{Name: "DESCRIPTION", Value: escapeText(desc)})
	ev.Props = append(ev.Props, &Prop{Name: "DTSTART", Params: ";TZID=\"UTC+08:00\"", Value: start.Format("20060102T150405")})
	ev.Props = append(ev.Props, &Prop{Name: "DTEND", Params: ";TZID=\"UTC+08:00\"", Value: end.Format("20060102T150405")})
	ev.Props = append(ev.Props, &Prop{Name: "DTSTAMP", Value: time.Now().UTC().Format("20060102T150405Z")})
	if rruleStr != "" {
		ev.Props = append(ev.Props, &Prop{Name: "RRULE", Value: canonicalRRule(rruleStr)})
	}
	var b strings.Builder
	b.WriteString("BEGIN:VCALENDAR\r\n")
	b.WriteString(foldLine("PRODID:-//Hermes Calendar Builder//mxm.dk//") + "\r\n")
	b.WriteString(foldLine("VERSION:2.0") + "\r\n")
	var eb strings.Builder
	ev.serialize(&eb)
	s := eb.String()
	// VALARM injection mirroring caldav_direct._attach_valarm (raw summary text)
	valarm := "\r\nBEGIN:VALARM\r\nACTION:DISPLAY\r\nDESCRIPTION:" + summary + "\r\nTRIGGER:P0D\r\nEND:VALARM"
	s = strings.ReplaceAll(s, "\r\nEND:VEVENT", valarm+"\r\nEND:VEVENT")
	b.WriteString(s)
	b.WriteString("END:VCALENDAR\r\n")
	return b.String(), uid
}

type pushEventInput struct {
	Summary     string `json:"summary"`
	Date        string `json:"date"`
	Time        string `json:"time"`
	DurationMin int    `json:"duration_min"`
	Description string `json:"description"`
	RRule       string `json:"rrule"`
	Upsert      bool   `json:"upsert"`
}

func upsertDelete(c *calClient, summary string, verbose bool) {
	events, err := c.listEvents()
	if err != nil {
		return
	}
	target := strings.TrimSpace(summary)
	for _, e := range events {
		m := metaOf(e)
		if m.summary != "" && strings.TrimSpace(m.summary) == target {
			_ = c.deleteEvent(e.Href)
			if verbose {
				fmt.Println("UPSERT: deleted existing event with exact matching SUMMARY")
			}
		}
	}
}

func doPush(c *calClient, in pushEventInput) (string, bool) {
	dateStr := in.Date
	if dateStr == "" {
		dateStr = time.Now().In(hkt).Format("2006-01-02")
	}
	startTime := in.Time
	if startTime == "" {
		startTime = "09:00"
	}
	dur := in.DurationMin
	if dur == 0 {
		dur = 30
	}
	desc := in.Description
	if desc == "" {
		desc = in.Summary
	}
	// 15m warning (best-effort, mirrors python try/except pass)
	if existing, err := eventsForDate(c, dateStr); err == nil {
		gapWarnings(existing, dateStr, startTime, in.Summary, in.Upsert, false)
	}
	if in.Upsert {
		upsertDelete(c, in.Summary, true)
	}
	ics, uid := buildEventICS(in.Summary, dateStr, startTime, dur, desc, in.RRule)
	if err := c.saveEvent("", ics); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %s\n", err.Error())
		return "", false
	}
	return uid, true
}

func runPush(args []string) int {
	// manual argparse-compatible parsing
	var batchArg, title, dateStr, timeStr, desc, rruleStr string
	hasBatch := false
	upsert := false
	var positional []string
	duration := 0
	for i := 0; i < len(args); i++ {
		a := args[i]
		next := func() string {
			if i+1 < len(args) {
				i++
				return args[i]
			}
			return ""
		}
		switch a {
		case "--batch":
			batchArg = next()
			hasBatch = true
		case "--summary", "--title":
			title = next()
		case "--date":
			dateStr = next()
		case "--time", "--start-time":
			timeStr = next()
		case "--duration":
			duration, _ = strconv.Atoi(next())
		case "--desc", "--description":
			desc = next()
		case "--rrule":
			rruleStr = next()
		case "--upsert":
			upsert = true
		case "-h", "--help":
			fmt.Println("usage: caldav-push [--batch JSON] [summary date time [duration] [desc]] [--summary S] [--date D] [--time HH:MM] [--duration N] [--desc T] [--rrule R] [--upsert]")
			return 0
		default:
			if strings.HasPrefix(a, "--batch=") {
				batchArg = strings.TrimPrefix(a, "--batch=")
				hasBatch = true
			} else if strings.HasPrefix(a, "--") {
				// unknown flag: consume value if next doesn't start with --
				// (argparse would error; be lenient)
				_ = next()
			} else {
				positional = append(positional, a)
			}
		}
	}
	c := newCalClient()
	if hasBatch {
		var raw []byte
		var err error
		if _, serr := os.Stat(batchArg); serr == nil {
			raw, err = os.ReadFile(batchArg)
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error parsing --batch JSON: %s\n", err.Error())
				return 1
			}
		} else {
			raw = []byte(batchArg)
		}
		var events []pushEventInput
		var single pushEventInput
		if err := json.Unmarshal(raw, &events); err != nil {
			if err2 := json.Unmarshal(raw, &single); err2 == nil {
				events = []pushEventInput{single}
				err = nil
			}
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error parsing --batch JSON: %s\n", err.Error())
			return 1
		}
		// per-date existing cache for warnings
		existingByDate := map[string][]dayEvent{}
		var created []string
		for _, in := range events {
			summary := strings.TrimSpace(in.Summary)
			if summary == "" {
				continue
			}
			d0 := in.Date
			if d0 == "" {
				d0 = time.Now().In(hkt).Format("2006-01-02")
				in.Date = d0
			}
			st := in.Time
			if st == "" {
				st = "09:00"
				in.Time = st
			}
			if _, ok := existingByDate[d0]; !ok {
				if ex, err := eventsForDate(c, d0); err == nil {
					existingByDate[d0] = ex
				} else {
					existingByDate[d0] = nil
				}
			}
			gapWarnings(existingByDate[d0], d0, st, summary, in.Upsert, true)
			if in.Upsert {
				upsertDelete(c, summary, false)
			}
			dur := in.DurationMin
			if dur == 0 {
				dur = 30
			}
			d := in.Description
			if d == "" {
				d = summary
			}
			ics, uid := buildEventICS(summary, d0, st, dur, d, in.RRule)
			if err := c.saveEvent("", ics); err != nil {
				fmt.Fprintf(os.Stderr, "Error: %s\n", err.Error())
				return 1
			}
			existingByDate[d0] = append(existingByDate[d0], dayEvent{Summary: summary, HHMM: st})
			created = append(created, fmt.Sprintf("• [%s %s] %s (uid=%s)", d0, st, summary, uid))
		}
		fmt.Printf("SUCCESS: batch created %d event(s):\n", len(created))
		for _, line := range created {
			fmt.Println("  " + line)
		}
		return 0
	}
	summary := title
	if summary == "" && len(positional) > 0 {
		summary = positional[0]
	}
	if dateStr == "" && len(positional) > 1 {
		dateStr = positional[1]
	}
	if timeStr == "" && len(positional) > 2 {
		timeStr = positional[2]
	}
	if duration == 0 && len(positional) > 3 {
		duration, _ = strconv.Atoi(positional[3])
	}
	if desc == "" && len(positional) > 4 {
		desc = positional[4]
	}
	if duration == 0 {
		duration = 30
	}
	if desc == "" {
		desc = summary
	}
	if summary == "" || dateStr == "" || timeStr == "" {
		fmt.Println("usage: caldav-push [--batch JSON] [summary date time [duration] [desc]] [--summary S] [--date D] [--time HH:MM] [--duration N] [--desc T] [--rrule R] [--upsert]")
		fmt.Fprintln(os.Stderr, "\n[Error] Missing required fields: summary, date, or start_time")
		return 1
	}
	uid, ok := doPush(c, pushEventInput{Summary: summary, Date: dateStr, Time: timeStr, DurationMin: duration, Description: desc, RRule: rruleStr, Upsert: upsert})
	if !ok {
		return 1
	}
	fmt.Printf("SUCCESS: created uid=%s\n", uid)
	return 0
}

// ---------- caldav-mod ----------

func runMod(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: caldav-mod {search,inspect,reconcile,replace,rename,description,delete,exclude,reschedule} ...")
		return 2
	}
	cmd := args[0]
	rest := args[1:]
	// aliases
	switch cmd {
	case "list", "find":
		cmd = "search"
	case "desc":
		cmd = "description"
	case "del", "rm":
		cmd = "delete"
	case "ex":
		cmd = "exclude"
	case "move":
		cmd = "reschedule"
	}
	if cmd == "reconcile" {
		dateStr := ""
		syncNote := false
		for _, a := range rest {
			if a == "--sync" {
				syncNote = true
			} else if !strings.HasPrefix(a, "-") {
				dateStr = a
			}
		}
		return runReconcile(dateStr, syncNote)
	}
	c := newCalClient()
	events, err := c.listEvents()
	if err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		return 1
	}
	switch cmd {
	case "search":
		if len(rest) < 1 {
			fmt.Fprintln(os.Stderr, "usage: caldav-mod search <keyword>")
			return 2
		}
		kw := rest[0]
		matched := findTargets(events, kw, true)
		if len(matched) == 0 {
			fmt.Printf("No events matching %s\n", pyReprStr(kw))
		} else {
			fmt.Printf("Found %d event(s) matching %s:\n", len(matched), pyReprStr(kw))
			for _, m := range matched {
				rs := ""
				if m.rruleStr != "" {
					rs = fmt.Sprintf(" [RRULE: %s]", m.rruleStr)
				}
				fmt.Printf("  • %s | %s | %s%s\n", m.uid, m.dtstartStr, m.summary, rs)
			}
		}
		return 0
	case "inspect":
		if len(rest) < 1 {
			fmt.Fprintln(os.Stderr, "usage: caldav-mod inspect <target>")
			return 2
		}
		hits := findTargets(events, rest[0], true)
		type alarmOut struct {
			Action  string `json:"action"`
			Trigger string `json:"trigger"`
		}
		type evOut struct {
			RawICS      string     `json:"raw_ics"`
			Summary     string     `json:"summary"`
			UID         string     `json:"uid"`
			Dtstart     string     `json:"dtstart"`
			Dtend       string     `json:"dtend"`
			RRule       string     `json:"rrule"`
			Exdates     []string   `json:"exdates"`
			Description string     `json:"description"`
			Alarms      []alarmOut `json:"alarms"`
			ParseError  string     `json:"parse_error,omitempty"`
		}
		out := struct {
			Total  int     `json:"total"`
			Events []evOut `json:"events"`
		}{Events: []evOut{}}
		for _, m := range hits {
			eo := evOut{RawICS: m.ev.Raw, Summary: m.summary, UID: m.uid, Dtstart: m.dtstartStr, Exdates: []string{}, Description: m.desc, Alarms: []alarmOut{}, RRule: m.rruleStr}
			if m.comp != nil {
				if ep := m.comp.Get("DTEND"); ep != nil {
					if dv, ok := parseDTValue(ep); ok {
						eo.Dtend = dv.PyStr()
					}
				}
				for _, p := range m.comp.GetAll("EXDATE") {
					for _, one := range strings.Split(p.Value, ",") {
						one = strings.TrimSpace(one)
						if one == "" {
							continue
						}
						tmp := &Prop{Name: "EXDATE", Params: p.Params, Value: one}
						if dv, ok := parseDTValue(tmp); ok {
							eo.Exdates = append(eo.Exdates, dv.PyStr())
						}
					}
				}
				for _, al := range m.comp.Children {
					if al.Name != "VALARM" {
						continue
					}
					ao := alarmOut{}
					if p := al.Get("ACTION"); p != nil {
						ao.Action = strings.TrimSpace(unescapeText(p.Value))
					}
					if p := al.Get("TRIGGER"); p != nil {
						raw := strings.TrimSpace(p.Value)
						if d, ok := ParseICSDuration(raw); ok {
							ao.Trigger = pyTimedeltaStr(d)
						} else {
							ao.Trigger = raw
						}
					}
					eo.Alarms = append(eo.Alarms, ao)
				}
			}
			out.Events = append(out.Events, eo)
		}
		out.Total = len(out.Events)
		enc := json.NewEncoder(os.Stdout)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		_ = enc.Encode(out)
		return 0
	case "replace":
		if len(rest) < 3 {
			fmt.Fprintln(os.Stderr, "usage: caldav-mod replace <keyword> <old> <new>")
			return 2
		}
		hit := requireSingle(findTargets(events, rest[0], false), rest[0], "replace")
		oldS, newS := rest[1], rest[2]
		changed := false
		for _, comp := range hit.ical.Walk("VEVENT") {
			for _, pname := range []string{"SUMMARY", "DESCRIPTION"} {
				if p := comp.Get(pname); p != nil {
					v := unescapeText(p.Value)
					if strings.Contains(v, oldS) {
						p.Value = escapeText(strings.ReplaceAll(v, oldS, newS))
						changed = true
					}
				}
			}
			for _, sub := range comp.Children {
				if sub.Name == "VALARM" {
					if p := sub.Get("DESCRIPTION"); p != nil {
						v := unescapeText(p.Value)
						if strings.Contains(v, oldS) {
							p.Value = escapeText(strings.ReplaceAll(v, oldS, newS))
							changed = true
						}
					}
				}
			}
			if changed {
				bumpMeta(comp)
			}
		}
		if !changed {
			fmt.Printf("No occurrence of %s in SUMMARY/DESCRIPTION of %s (%s)\n", pyReprStr(oldS), hit.uid, hit.summary)
			return 0
		}
		if err := saveMeta(c, hit); err != nil {
			fmt.Fprintln(os.Stderr, err.Error())
			return 1
		}
		fmt.Printf("✓ Updated %s: replaced %s -> %s\n", hit.uid, pyReprStr(oldS), pyReprStr(newS))
		fmt.Println("SUCCESS: 1 event(s) updated")
		return 0
	case "rename":
		if len(rest) < 2 {
			fmt.Fprintln(os.Stderr, "usage: caldav-mod rename <target> <new_title>")
			return 2
		}
		hit := requireSingle(findTargets(events, rest[0], false), rest[0], "rename")
		for _, comp := range hit.ical.Walk("VEVENT") {
			comp.Set("SUMMARY", "", escapeText(rest[1]))
			for _, sub := range comp.Children {
				if sub.Name == "VALARM" {
					sub.Set("DESCRIPTION", "", escapeText(rest[1]))
				}
			}
			bumpMeta(comp)
		}
		if err := saveMeta(c, hit); err != nil {
			fmt.Fprintln(os.Stderr, err.Error())
			return 1
		}
		fmt.Printf("✓ Renamed %s -> %s\n", hit.uid, rest[1])
		fmt.Println("SUCCESS: 1 event(s) renamed")
		return 0
	case "description":
		if len(rest) < 2 {
			fmt.Fprintln(os.Stderr, "usage: caldav-mod description <target> <new_desc>")
			return 2
		}
		hit := requireSingle(findTargets(events, rest[0], false), rest[0], "description")
		for _, comp := range hit.ical.Walk("VEVENT") {
			comp.Set("DESCRIPTION", "", escapeText(rest[1]))
			bumpMeta(comp)
		}
		if err := saveMeta(c, hit); err != nil {
			fmt.Fprintln(os.Stderr, err.Error())
			return 1
		}
		fmt.Printf("✓ Updated description for %s (%s)\n", hit.uid, hit.summary)
		fmt.Println("SUCCESS: 1 event(s) updated description")
		return 0
	case "delete":
		if len(rest) < 1 {
			fmt.Fprintln(os.Stderr, "usage: caldav-mod delete <target>")
			return 2
		}
		hit := requireSingle(findTargets(events, rest[0], false), rest[0], "delete")
		if err := c.deleteEvent(hit.ev.Href); err != nil {
			fmt.Fprintln(os.Stderr, err.Error())
			return 1
		}
		fmt.Printf("✓ Deleted %s (%s)\n", hit.uid, hit.summary)
		fmt.Println("SUCCESS: Event deleted")
		return 0
	case "exclude":
		if len(rest) < 2 {
			fmt.Fprintln(os.Stderr, "usage: caldav-mod exclude <target> <YYYY-MM-DD>")
			return 2
		}
		hit := requireSingle(findTargets(events, rest[0], false), rest[0], "exclude")
		targetDate, err := time.Parse("2006-01-02", rest[1])
		if err != nil {
			fmt.Fprintln(os.Stderr, err.Error())
			return 1
		}
		targetDay := time.Date(targetDate.Year(), targetDate.Month(), targetDate.Day(), 0, 0, 0, 0, hkt)
		for _, comp := range hit.ical.Walk("VEVENT") {
			if comp.Get("RRULE") == nil {
				fmt.Printf("SKIP: %s (%s) 不是循环事件，无需 EXDATE\n", hit.uid, hit.summary)
				return 0
			}
			dtstartProp := comp.Get("DTSTART")
			dv, hasDT := parseDTValue(dtstartProp)
			var exVal string
			var exParams string
			var exPyStr string
			if !hasDT || dv.IsDate {
				exVal = targetDay.Format("20060102")
				exPyStr = targetDay.Format("2006-01-02")
				if dtstartProp != nil && strings.Contains(dtstartProp.Params, "VALUE=DATE") {
					exParams = ";VALUE=DATE"
				}
			} else {
				startHKT := dv.HKTWall()
				occHKT := time.Date(targetDay.Year(), targetDay.Month(), targetDay.Day(), startHKT.Hour(), startHKT.Minute(), startHKT.Second(), 0, hkt)
				tzid := ""
				if dtstartProp != nil {
					tzid = paramVal(dtstartProp.Params, "TZID")
				}
				if tzid != "" {
					exVal = occHKT.Format("20060102T150405")
					exParams = ";TZID=\"" + tzid + "\""
					exPyStr = occHKT.Format("2006-01-02 15:04:05")
				} else if dv.IsUTC {
					exVal = occHKT.UTC().Format("20060102T150405Z")
					exPyStr = occHKT.UTC().Format("2006-01-02 15:04:05") + "+00:00"
				} else {
					exVal = occHKT.Format("20060102T150405")
					exPyStr = occHKT.Format("2006-01-02 15:04:05")
				}
			}
			// already excluded?
			for _, p := range comp.GetAll("EXDATE") {
				for _, one := range strings.Split(p.Value, ",") {
					tmp := &Prop{Name: "EXDATE", Params: p.Params, Value: strings.TrimSpace(one)}
					if d, ok := exdateHKTDate(tmp, dtstartProp); ok && d.Equal(targetDay) {
						fmt.Printf("SKIP: %s 已在 %s 的 EXDATE 列表中\n", rest[1], hit.uid)
						return 0
					}
				}
			}
			comp.Props = append(comp.Props, &Prop{Name: "EXDATE", Params: exParams, Value: exVal})
			bumpMeta(comp)
			if err := saveMeta(c, hit); err != nil {
				fmt.Fprintln(os.Stderr, err.Error())
				return 1
			}
			fmt.Printf("✓ EXDATE added for %s (%s): %s\n", hit.uid, hit.summary, exPyStr)
			fmt.Println("SUCCESS: 1 event(s) excluded")
			return 0
		}
		return 0
	case "reschedule":
		if len(rest) < 1 {
			fmt.Fprintln(os.Stderr, "usage: caldav-mod reschedule <target> [--date D] [--time HH:MM] [--duration N]")
			return 2
		}
		target := rest[0]
		var newDate, newTime string
		newDur := -1
		for i := 1; i < len(rest); i++ {
			switch rest[i] {
			case "--date":
				if i+1 < len(rest) {
					i++
					newDate = rest[i]
				}
			case "--time":
				if i+1 < len(rest) {
					i++
					newTime = rest[i]
				}
			case "--duration":
				if i+1 < len(rest) {
					i++
					newDur, _ = strconv.Atoi(rest[i])
				}
			}
		}
		hit := requireSingle(findTargets(events, target, false), target, "reschedule")
		var finalDate, finalHHMM string
		for _, comp := range hit.ical.Walk("VEVENT") {
			sp := comp.Get("DTSTART")
			if sp == nil {
				continue
			}
			sdv, ok := parseDTValue(sp)
			if !ok {
				continue
			}
			dur := 30 * time.Minute
			if ep := comp.Get("DTEND"); ep != nil {
				if ev, ok2 := parseDTValue(ep); ok2 {
					dur = ev.Instant().Sub(sdv.Instant())
				}
			} else if dp := comp.Get("DURATION"); dp != nil {
				if dd, ok2 := ParseICSDuration(strings.TrimSpace(dp.Value)); ok2 {
					dur = dd
				}
			}
			if newDur >= 0 {
				dur = time.Duration(newDur) * time.Minute
			}
			oldHKT := sdv.HKTWall()
			y, mo, d := oldHKT.Year(), oldHKT.Month(), oldHKT.Day()
			hh, mm := oldHKT.Hour(), oldHKT.Minute()
			if sdv.IsDate {
				hh, mm = 9, 0
			}
			if newDate != "" {
				p := strings.Split(newDate, "-")
				y, _ = strconv.Atoi(p[0])
				mv, _ := strconv.Atoi(p[1])
				mo = time.Month(mv)
				d, _ = strconv.Atoi(p[2])
			}
			if newTime != "" {
				p := strings.Split(newTime, ":")
				hh, _ = strconv.Atoi(p[0])
				mm, _ = strconv.Atoi(p[1])
			}
			newStartHKT := time.Date(y, mo, d, hh, mm, 0, 0, hkt)
			newEndHKT := newStartHKT.Add(dur)
			finalDate = newStartHKT.Format("2006-01-02")
			finalHHMM = newStartHKT.Format("15:04")
			isUTC := sdv.IsUTC
			if isUTC {
				sp.Value = formatVal(newStartHKT, true)
			} else if sdv.IsDate {
				sp.Value = newStartHKT.Format("20060102")
			} else {
				sp.Value = newStartHKT.Format("20060102T150405")
			}
			if ep := comp.Get("DTEND"); ep != nil {
				edv, _ := parseDTValue(ep)
				if isUTC {
					ep.Value = formatVal(newEndHKT, true)
				} else if edv.IsDate {
					ep.Value = newEndHKT.Format("20060102")
				} else {
					ep.Value = newEndHKT.Format("20060102T150405")
				}
			} else {
				np := &Prop{Name: "DTEND", Params: sp.Params}
				if isUTC {
					np.Value = formatVal(newEndHKT, true)
				} else if sdv.IsDate {
					np.Value = newEndHKT.Format("20060102")
				} else {
					np.Value = newEndHKT.Format("20060102T150405")
				}
				comp.Props = append(comp.Props, np)
			}
			comp.Get("DTSTART").Value = sp.Value
			bumpMeta(comp)
			break
		}
		if finalDate != "" && finalHHMM != "" {
			if existing, err := eventsForDate(c, finalDate); err == nil {
				tmins := hhmmToMin(finalHHMM)
				var conflicts []string
				for _, ex := range existing {
					if ex.Summary == hit.summary {
						continue
					}
					// uid equality not available in dayEvent; summary guard mirrors python second condition
					diff := tmins - hhmmToMin(ex.HHMM)
					if diff < 0 {
						diff = -diff
					}
					if diff < 15 {
						conflicts = append(conflicts, fmt.Sprintf("%s (%s) [间隔仅 %dm]", ex.HHMM, ex.Summary, diff))
					}
				}
				if len(conflicts) > 0 {
					fmt.Fprintf(os.Stderr, "⚠️ [WARNING] 改期后与 %s 已有事件开始时间间隔不足15分钟: %s\n", finalDate, strings.Join(conflicts, ", "))
				}
			}
		}
		if err := saveMeta(c, hit); err != nil {
			fmt.Fprintln(os.Stderr, err.Error())
			return 1
		}
		durStr := "unchanged"
		if newDur >= 0 {
			durStr = strconv.Itoa(newDur)
		}
		fmt.Printf("✓ Rescheduled %s (%s): %s %s (duration=%s)\n", hit.uid, hit.summary, finalDate, finalHHMM, durStr)
		fmt.Println("SUCCESS: 1 event(s) rescheduled")
		return 0
	default:
		fmt.Fprintf(os.Stderr, "unknown subcommand: %s\n", cmd)
		return 2
	}
}

var _ = sort.Strings

// ---------- caldav-schedule ----------

func runSchedule(args []string) int {
	target := ""
	if len(args) > 0 {
		target = args[0]
	}
	if target == "" {
		target = time.Now().In(hkt).Format("2006-01-02")
	}
	c := newCalClient()
	events, err := eventsForDate(c, target)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error: "+err.Error())
		return 1
	}
	if len(events) == 0 {
		fmt.Printf("=== %s 全天无 CalDAV 日程 ===\n", target)
		return 0
	}
	fmt.Printf("=== %s 全天日程时间轴 (共 %d 项) ===\n", target, len(events))
	for _, e := range events {
		rec := ""
		if e.Recurring {
			rec = " [循环]"
		}
		fmt.Printf("  • %s (%dm)%s %s\n", e.HHMM, e.DurationMin, rec, e.Summary)
	}
	var gaps []string
	for i := 0; i+1 < len(events); i++ {
		curEnd := hhmmToMin(events[i].HHMM) + events[i].DurationMin
		nextStart := hhmmToMin(events[i+1].HHMM)
		diff := nextStart - curEnd
		if diff > 0 {
			gaps = append(gaps, fmt.Sprintf("%s~%s (可用空闲: %dm)", events[i].HHMM, events[i+1].HHMM, diff))
		}
	}
	if len(gaps) > 0 {
		fmt.Println("\n主要空闲间隙:")
		for _, g := range gaps {
			if strings.HasPrefix(g, "") {
			}
		}
		n := len(gaps)
		if n > 5 {
			n = 5
		}
		for _, g := range gaps[:n] {
			fmt.Printf("  - %s\n", g)
		}
	}
	return 0
}
