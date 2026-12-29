package caldav

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// parseStartFromICS parses a VEVENT's DTSTART the same way eventsForDate does.
func parseStartFromICS(t *testing.T, ics string) time.Time {
	t.Helper()
	root, err := ParseICS(ics)
	if err != nil {
		t.Fatalf("ParseICS: %v", err)
	}
	ve := root.Walk("VEVENT")
	if len(ve) != 1 {
		t.Fatalf("expected 1 VEVENT, got %d", len(ve))
	}
	dv, ok := parseDTValue(ve[0].Get("DTSTART"))
	if !ok {
		t.Fatal("parseDTValue failed")
	}
	return dv.HKTWall()
}

func checkDates(t *testing.T, name string, start time.Time, rule string, candidates []string, wantDates []string) {
	t.Helper()
	wantSet := map[string]bool{}
	for _, w := range wantDates {
		wantSet[w] = true
	}
	var gotDates []string
	var badExtra, badMissing []string
	for _, ds := range candidates {
		d, err := time.Parse("2006-01-02", ds)
		if err != nil {
			t.Fatal(err)
		}
		day := time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, hkt)
		occ := OccurrencesOnDate(start, rule, day)
		if len(occ) > 0 {
			gotDates = append(gotDates, ds)
			for _, o := range occ {
				if o.Format("2006-01-02") != ds {
					t.Errorf("%s: occurrence %s reported on wrong target date %s", name, o.Format("2006-01-02 15:04"), ds)
				}
			}
			if !wantSet[ds] {
				badExtra = append(badExtra, ds)
			}
		} else if wantSet[ds] {
			badMissing = append(badMissing, ds)
		}
	}
	if len(badExtra) > 0 || len(badMissing) > 0 {
		t.Errorf("%s: extra occurrences on %v, missing on %v; matched %v, want subset of %v",
			name, badExtra, badMissing, gotDates, wantDates)
	}
}

func dateRange(t *testing.T, from, to string) []string {
	t.Helper()
	f, err := time.Parse("2006-01-02", from)
	if err != nil {
		t.Fatal(err)
	}
	toT, err := time.Parse("2006-01-02", to)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for d := f; !d.After(toT); d = d.AddDate(0, 0, 1) {
		out = append(out, d.Format("2006-01-02"))
	}
	return out
}

func TestRRuleDailyInterval8FromICS(t *testing.T) {
	// Real server DTSTART (verified via raw ICS): DTSTART;TZID="UTC+08:00":20261227T200000
	start := parseStartFromICS(t, "BEGIN:VCALENDAR\r\nBEGIN:VEVENT\r\nUID:loop8@hermes\r\nDTSTART;TZID=\"UTC+08:00\":20261227T200000\r\nDTEND;TZID=\"UTC+08:00\":20261227T201500\r\nRRULE:FREQ=DAILY;INTERVAL=8\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n")
	if got := start.Format("2006-01-02 15:04 -0700"); got != "2026-12-27 20:00 +0800" {
		t.Fatalf("unexpected start: %s", got)
	}
	// Sweep a window ending before the 6th true occurrence (2027-02-05) so near-miss days are checked.
	cands := dateRange(t, "2026-12-26", "2027-02-04")
	want := []string{"2026-12-27", "2027-01-04", "2027-01-12", "2027-01-20", "2027-01-28"}
	checkDates(t, "DAILY INTERVAL=8", start, "FREQ=DAILY;INTERVAL=8", cands, want)
}

func TestRRuleDailyInterval6CrossMonth(t *testing.T) {
	// Real Loop 6d event starts 2026-10-31 20:30 HKT.
	start := time.Date(2026, 10, 31, 20, 30, 0, 0, hkt)
	cands := dateRange(t, "2026-10-30", "2027-01-31")
	want := []string{
		"2026-10-31", "2026-11-06", "2026-11-12", "2026-11-18", "2026-11-24", "2026-11-30",
		"2026-12-06", "2026-12-12", "2026-12-18", "2026-12-24", "2026-12-30",
		"2027-01-05", "2027-01-11", "2027-01-17", "2027-01-23", "2027-01-29",
	}
	checkDates(t, "DAILY INTERVAL=6", start, "FREQ=DAILY;INTERVAL=6", cands, want)

	// Also verify 20:00 HKT start (the exact case from the bug report: Dec 28 must NOT match).
	start20 := time.Date(2026, 12, 27, 20, 0, 0, 0, hkt)
	dayDec28 := time.Date(2026, 12, 28, 0, 0, 0, 0, hkt)
	if occ := OccurrencesOnDate(start20, "FREQ=DAILY;INTERVAL=6", dayDec28); len(occ) != 0 {
		t.Errorf("INTERVAL=6 wrongly matched 2026-12-28: %v", occ)
	}
}

func TestRRuleWeeklyInterval2(t *testing.T) {
	cands := dateRange(t, "2026-12-20", "2027-02-10")

	// Plain WEEKLY INTERVAL=2 starting Monday 2026-12-21 09:00 -> every 14 days on Monday.
	startMon := time.Date(2026, 12, 21, 9, 0, 0, 0, hkt)
	checkDates(t, "WEEKLY INTERVAL=2 (no BYDAY)", startMon, "FREQ=WEEKLY;INTERVAL=2", cands, []string{
		"2026-12-21", "2027-01-04", "2027-01-18", "2027-02-01",
	})

	// WEEKLY INTERVAL=2 with BYDAY=MO,WE starting Monday 2026-12-21 09:00.
	checkDates(t, "WEEKLY INTERVAL=2 BYDAY=MO,WE", startMon, "FREQ=WEEKLY;INTERVAL=2;BYDAY=MO,WE", cands, []string{
		"2026-12-21", "2026-12-23", "2027-01-04", "2027-01-06", "2027-01-18", "2027-01-20", "2027-02-01", "2027-02-03",
	})

	// Real Loop 14d shape: Saturday 2026-10-24 20:00, WKST default MO.
	startSat := time.Date(2026, 10, 24, 20, 0, 0, 0, hkt)
	checkDates(t, "WEEKLY INTERVAL=2 Sat 20:00", startSat, "FREQ=WEEKLY;INTERVAL=2", dateRange(t, "2026-10-23", "2027-01-31"), []string{
		"2026-10-24", "2026-11-07", "2026-11-21", "2026-12-05", "2026-12-19", "2027-01-02", "2027-01-16", "2027-01-30",
	})
}

func TestRRuleMonthEndLeapYear(t *testing.T) {
	// Starting Jan 31 2028? Use Jan 31 2027 INTERVAL=1 across Feb (28 days in 2027), Mar, leap Feb 2028.
	startJan31 := time.Date(2027, 1, 31, 20, 0, 0, 0, hkt)
	wantDaily1 := dateRange(t, "2027-01-31", "2028-03-05")
	checkDates(t, "DAILY INTERVAL=1 from Jan 31", startJan31, "FREQ=DAILY;INTERVAL=1", wantDaily1, wantDaily1)

	// Cross non-leap Feb (2027-02-28 -> 2027-03-01 is 1 day; INTERVAL=3 from 2027-02-27).
	startFeb27 := time.Date(2027, 2, 27, 23, 30, 0, 0, hkt)
	checkDates(t, "DAILY INTERVAL=3 non-leap Feb", startFeb27, "FREQ=DAILY;INTERVAL=3", dateRange(t, "2027-02-26", "2027-03-10"), []string{
		"2027-02-27", "2027-03-02", "2027-03-05", "2027-03-08",
	})

	// Leap day 2028-02-29 at 20:00, INTERVAL=8: Feb 29 + 8d = Mar 8, +8 = Mar 16...
	startLeap := time.Date(2028, 2, 29, 20, 0, 0, 0, hkt)
	checkDates(t, "DAILY INTERVAL=8 leap day 2028-02-29", startLeap, "FREQ=DAILY;INTERVAL=8", dateRange(t, "2028-02-28", "2028-04-20"), []string{
		"2028-02-29", "2028-03-08", "2028-03-16", "2028-03-24", "2028-04-01", "2028-04-09", "2028-04-17",
	})
	// And starting the day before leap day (2028-02-28): +1d must be Feb 29, +2d Mar 1.
	startFeb28Leap := time.Date(2028, 2, 28, 20, 0, 0, 0, hkt)
	checkDates(t, "DAILY INTERVAL=1 across leap day", startFeb28Leap, "FREQ=DAILY;INTERVAL=1", dateRange(t, "2028-02-28", "2028-03-03"), []string{
		"2028-02-28", "2028-02-29", "2028-03-01", "2028-03-02", "2028-03-03",
	})
}

func TestRRuleUntilAndExdate(t *testing.T) {
	// 1) UNTIL with Z suffix: 20270112T120000Z = 2027-01-12 20:00:00 HKT (inclusive of Jan 12 20:00).
	start := time.Date(2026, 12, 27, 20, 0, 0, 0, hkt)
	cands := dateRange(t, "2026-12-26", "2027-01-25")
	checkDates(t, "DAILY INTERVAL=8 UNTIL=20270112T120000Z", start, "FREQ=DAILY;INTERVAL=8;UNTIL=20270112T120000Z", cands, []string{
		"2026-12-27", "2027-01-04", "2027-01-12",
	})

	// 2) UNTIL date-only inclusive through end of HKT day.
	checkDates(t, "DAILY INTERVAL=8 UNTIL=20270112", start, "FREQ=DAILY;INTERVAL=8;UNTIL=20270112", cands, []string{
		"2026-12-27", "2027-01-04", "2027-01-12",
	})

	// 3) Full eventsForDate pipeline with EXDATE on 2027-01-04 (one of the true occurrences).
	ics := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nBEGIN:VEVENT\r\nUID:loop8-ex@hermes\r\nSUMMARY:Loop 8d EX test\r\n" +
		"DTSTART;TZID=\"UTC+08:00\":20261227T200000\r\nDTEND;TZID=\"UTC+08:00\":20261227T201500\r\n" +
		"RRULE:FREQ=DAILY;INTERVAL=8;UNTIL=20270120T120000Z\r\n" +
		"EXDATE;TZID=\"UTC+08:00\":20270104T200000\r\n" +
		"END:VEVENT\r\nEND:VCALENDAR\r\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		fmt.Fprintf(w, `<?xml version="1.0" encoding="utf-8"?>`+
			`<D:multistatus xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav">`+
			`<D:response><D:href>/cal/loop8-ex.ics</D:href><D:propstat><D:prop>`+
			`<D:getetag>"v1"</D:getetag><C:calendar-data>%s</C:calendar-data>`+
			`</D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response></D:multistatus>`,
			escapeXMLText(ics))
	}))
	defer srv.Close()

	c := &calClient{base: srv.URL + "/", calURL: srv.URL + "/cal/", calFound: true, http: srv.Client(), user: "u", pass: "p"}
	hasSummaryOn := func(ds string) bool {
		evs, err := eventsForDate(c, ds)
		if err != nil {
			t.Fatalf("eventsForDate(%s): %v", ds, err)
		}
		for _, e := range evs {
			if e.Summary == "Loop 8d EX test" {
				if e.HHMM != "20:00" {
					t.Errorf("unexpected HHMM %s on %s", e.HHMM, ds)
				}
				return true
			}
		}
		return false
	}
	wantPresence := map[string]bool{
		"2026-12-27": true,  // occurrence 0
		"2026-12-28": false, // off-by-one day
		"2027-01-04": false, // true occurrence, excluded by EXDATE
		"2027-01-05": false, // wrong day from the bug
		"2027-01-12": true,  // true occurrence, kept
		"2027-01-20": true,  // true occurrence, equals UNTIL (20:00 HKT)
		"2027-01-21": false, // after UNTIL
	}
	for ds, want := range wantPresence {
		if got := hasSummaryOn(ds); got != want {
			t.Errorf("eventsForDate(%s) presence = %v, want %v", ds, got, want)
		}
	}
}

func escapeXMLText(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	return r.Replace(s)
}
