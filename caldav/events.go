package caldav

import (
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ---------- shared event metadata / matching ----------

type evMeta struct {
	ev        calEvent
	comp      *Comp
	ical      *Comp
	uid       string
	summary   string
	desc      string
	dtstartStr string
	rruleStr  string
}

func metaOf(e calEvent) evMeta {
	m := evMeta{ev: e, ical: e.Root}
	vevents := e.Root.Walk("VEVENT")
	if len(vevents) == 0 {
		return m
	}
	comp := vevents[0]
	m.comp = comp
	if p := comp.Get("UID"); p != nil {
		m.uid = strings.TrimSpace(unescapeText(p.Value))
	}
	if p := comp.Get("SUMMARY"); p != nil {
		m.summary = strings.TrimSpace(unescapeText(p.Value))
	}
	if p := comp.Get("DESCRIPTION"); p != nil {
		m.desc = unescapeText(p.Value)
	}
	if p := comp.Get("DTSTART"); p != nil {
		if dv, ok := parseDTValue(p); ok {
			m.dtstartStr = dv.PyStr()
		} else {
			m.dtstartStr = strings.TrimSpace(p.Value)
		}
	}
	if p := comp.Get("RRULE"); p != nil {
		m.rruleStr = strings.TrimSpace(p.Value)
	}
	return m
}

func findTargets(events []calEvent, target string, allowBody bool) []evMeta {
	kw := strings.ToLower(strings.TrimSpace(target))
	var metas []evMeta
	for _, e := range events {
		metas = append(metas, metaOf(e))
	}
	var exactUID []evMeta
	for _, m := range metas {
		if m.uid != "" && strings.EqualFold(m.uid, kw) {
			exactUID = append(exactUID, m)
		}
	}
	if len(exactUID) > 0 {
		return exactUID
	}
	var exactSum []evMeta
	for _, m := range metas {
		if m.summary != "" && strings.EqualFold(m.summary, kw) {
			exactSum = append(exactSum, m)
		}
	}
	if len(exactSum) > 0 {
		return exactSum
	}
	var sub []evMeta
	for _, m := range metas {
		if kw != "" && strings.Contains(strings.ToLower(m.summary), kw) {
			sub = append(sub, m)
		}
	}
	if len(sub) > 0 || !allowBody {
		return sub
	}
	var body []evMeta
	for _, m := range metas {
		if kw != "" && (strings.Contains(strings.ToLower(m.uid), kw) ||
			strings.Contains(strings.ToLower(m.desc), kw) ||
			strings.Contains(strings.ToLower(m.dtstartStr), kw) ||
			strings.Contains(strings.ToLower(m.rruleStr), kw)) {
			body = append(body, m)
		}
	}
	return body
}

func pyReprStr(s string) string {
	quote := byte('\'')
	if strings.ContainsRune(s, '\'') && !strings.ContainsRune(s, '"') {
		quote = '"'
	}
	var b strings.Builder
	b.WriteByte(quote)
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case rune(quote):
			b.WriteByte('\\')
			b.WriteByte(quote)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&b, `\x%02x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte(quote)
	return b.String()
}

// requireSingle mirrors _require_single_target: prints refusal to stderr, exit 2.
func requireSingle(hits []evMeta, target, label string) *evMeta {
	if len(hits) == 0 {
		fmt.Printf("No event matching %s found\n", pyReprStr(target))
		os.Exit(0)
	}
	if len(hits) > 1 {
		fmt.Fprintf(os.Stderr, "❌ REFUSED (%s): 关键词 %s 命中了 %d 条日程，为防误操作已拒绝执行。请改用精确 UID 重试：\n", label, pyReprStr(target), len(hits))
		for _, m := range hits {
			rs := ""
			if m.rruleStr != "" {
				rs = fmt.Sprintf(" [RRULE: %s]", m.rruleStr)
			}
			fmt.Fprintf(os.Stderr, "  • %s | %s | %s%s\n", m.uid, m.dtstartStr, m.summary, rs)
		}
		os.Exit(2)
	}
	return &hits[0]
}

func bumpMeta(comp *Comp) {
	now := time.Now().UTC().Format("20060102T150405Z")
	if p := comp.Get("DTSTAMP"); p != nil {
		p.Value = now
	} else {
		comp.Props = append(comp.Props, &Prop{Name: "DTSTAMP", Value: now})
	}
	seq := 1
	if p := comp.Get("SEQUENCE"); p != nil {
		if n, err := strconv.Atoi(strings.TrimSpace(p.Value)); err == nil {
			seq = n + 1
		}
		p.Value = strconv.Itoa(seq)
	} else {
		comp.Props = append(comp.Props, &Prop{Name: "SEQUENCE", Value: "1"})
	}
}

func saveMeta(c *calClient, m *evMeta) error {
	s := SerializeICS(m.ical)
	return c.saveEvent(m.ev.Href, s)
}

// ---------- events-for-date (schedule/push warnings) ----------

type dayEvent struct {
	Summary     string
	HHMM        string
	DurationMin int
	Recurring   bool
}

func exdateHKTDate(p *Prop, dtstart *Prop) (time.Time, bool) {
	dv, ok := parseDTValue(p)
	if !ok {
		return time.Time{}, false
	}
	if dv.IsDate {
		return time.Date(dv.Wall.Year(), dv.Wall.Month(), dv.Wall.Day(), 0, 0, 0, 0, hkt), true
	}
	if dv.TZID != "" || dv.IsUTC {
		h := dv.Wall.In(hkt)
		return time.Date(h.Year(), h.Month(), h.Day(), 0, 0, 0, 0, hkt), true
	}
	// naive: attach dtstart tz if aware (python logic)
	if dtstart != nil {
		if sdv, ok2 := parseDTValue(dtstart); ok2 && (sdv.IsUTC || sdv.TZID != "") {
			h := dv.Wall.In(hkt)
			return time.Date(h.Year(), h.Month(), h.Day(), 0, 0, 0, 0, hkt), true
		}
	}
	return time.Date(dv.Wall.Year(), dv.Wall.Month(), dv.Wall.Day(), 0, 0, 0, 0, hkt), true
}

func eventsForDate(c *calClient, targetDateStr string) ([]dayEvent, error) {
	events, err := c.listEvents()
	if err != nil {
		return nil, err
	}
	target, err := time.Parse("2006-01-02", targetDateStr)
	if err != nil {
		return nil, err
	}
	targetDay := time.Date(target.Year(), target.Month(), target.Day(), 0, 0, 0, 0, hkt)
	var out []dayEvent
	for _, e := range events {
		m := metaOf(e)
		if m.comp == nil {
			continue
		}
		comp := m.comp
		dtstartProp := comp.Get("DTSTART")
		if dtstartProp == nil {
			continue
		}
		dv, ok := parseDTValue(dtstartProp)
		if !ok {
			continue
		}
		startHKT := dv.HKTWall()
		var occs []time.Time
		if rp := comp.Get("RRULE"); rp != nil {
			occs = OccurrencesOnDate(startHKT, strings.TrimSpace(rp.Value), targetDay)
		} else {
			d0 := time.Date(startHKT.Year(), startHKT.Month(), startHKT.Day(), 0, 0, 0, 0, hkt)
			if d0.Equal(targetDay) {
				// naive wall occurrence (python uses dtstart_naive)
				occs = []time.Time{time.Date(startHKT.Year(), startHKT.Month(), startHKT.Day(), startHKT.Hour(), startHKT.Minute(), startHKT.Second(), 0, hkt)}
			}
		}
		// EXDATE
		excluded := false
		for _, p := range comp.GetAll("EXDATE") {
			for _, one := range strings.Split(p.Value, ",") {
				one = strings.TrimSpace(one)
				if one == "" {
					continue
				}
				tmp := &Prop{Name: "EXDATE", Params: p.Params, Value: one}
				if d, ok2 := exdateHKTDate(tmp, dtstartProp); ok2 && d.Equal(targetDay) {
					excluded = true
				}
				// also handle comma-joined datetime lists inside one prop value
				_ = one
			}
			// python iterates dts list; comma values above already split.
		}
		if excluded || len(occs) == 0 {
			continue
		}
		duration := 30
		if ep := comp.Get("DTEND"); ep != nil {
			if ev, ok2 := parseDTValue(ep); ok2 {
				diff := int(ev.Instant().Sub(dv.Instant()).Minutes())
				if diff > 0 {
					duration = diff
				}
			}
		} else if dp := comp.Get("DURATION"); dp != nil {
			if dd, ok2 := ParseICSDuration(strings.TrimSpace(dp.Value)); ok2 {
				duration = int(dd.Minutes())
			}
		}
		isAllDay := dv.IsDate
		for _, occ := range occs {
			hhmm := occ.Format("15:04")
			if isAllDay {
				hhmm = "09:00"
			}
			out = append(out, dayEvent{Summary: m.summary, HHMM: hhmm, DurationMin: duration, Recurring: comp.Get("RRULE") != nil})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].HHMM < out[j].HHMM })
	return out, nil
}

func hhmmToMin(s string) int {
	parts := strings.Split(s, ":")
	if len(parts) != 2 {
		return 0
	}
	h, _ := strconv.Atoi(parts[0])
	m, _ := strconv.Atoi(parts[1])
	return h*60 + m
}

func gapWarnings(existing []dayEvent, dateStr, startTime, summary string, upsert bool, batch bool) {
	tmins := hhmmToMin(startTime)
	var conflicts []string
	for _, ex := range existing {
		if upsert && strings.TrimSpace(ex.Summary) == strings.TrimSpace(summary) {
			continue
		}
		diff := tmins - hhmmToMin(ex.HHMM)
		if diff < 0 {
			diff = -diff
		}
		if diff < 15 {
			conflicts = append(conflicts, fmt.Sprintf("%s (%s) [间隔仅 %dm]", ex.HHMM, ex.Summary, diff))
		}
	}
	if len(conflicts) == 0 {
		return
	}
	if batch {
		fmt.Fprintf(os.Stderr, "⚠️ [WARNING] [%s %s] %s 与同日日程间隔不足15分钟: %s\n", dateStr, startTime, summary, strings.Join(conflicts, ", "))
	} else {
		fmt.Fprintf(os.Stderr, "⚠️ [WARNING] 与已有事件开始时间间隔不足15分钟: %s\n", strings.Join(conflicts, ", "))
	}
}

// ---------- reconcile delegation (dailynote-owned python scripts) ----------

func caldavPython() string {
	p := "/root/.dsh/tools/caldav/venv/bin/python3"
	if _, err := os.Stat(p); err == nil {
		return p
	}
	return "python3"
}

func runReconcile(dateStr string, syncNote bool) int {
	args1 := []string{"/root/.dsh/tools/caldav/reconcile_caldav_done.py"}
	if dateStr != "" {
		args1 = append(args1, dateStr)
	}
	cmd := exec.Command(caldavPython(), args1...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin
	if err := cmd.Run(); err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			return ee.ExitCode()
		}
		fmt.Fprintln(os.Stderr, err.Error())
		return 1
	}
	if syncNote {
		args2 := []string{"/root/.dsh/tools/caldav/sync_caldav_to_dailynote.py"}
		if dateStr != "" {
			args2 = append(args2, dateStr)
		}
		cmd2 := exec.Command(caldavPython(), args2...)
		cmd2.Stdout = os.Stdout
		cmd2.Stderr = os.Stderr
		cmd2.Stdin = os.Stdin
		if err := cmd2.Run(); err != nil {
			if ee, ok := err.(*exec.ExitError); ok {
				return ee.ExitCode()
			}
			fmt.Fprintln(os.Stderr, err.Error())
			return 1
		}
	}
	return 0
}
