package main

import (
	"strings"
	"testing"
	"time"
)

func TestICSRoundTrip(t *testing.T) {
	raw := "BEGIN:VCALENDAR\r\nBEGIN:VEVENT\r\nUID:abc@hermes\r\nSUMMARY:测试\\,标题\r\nDTSTART;TZID=Asia/Shanghai:20261222T090000\r\nDTEND;TZID=Asia/Shanghai:20261222T093000\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
	root, err := ParseICS(raw)
	if err != nil {
		t.Fatal(err)
	}
	ve := root.Walk("VEVENT")
	if len(ve) != 1 {
		t.Fatalf("vevents=%d", len(ve))
	}
	if got := unescapeText(ve[0].Get("SUMMARY").Value); got != "测试,标题" {
		t.Fatalf("summary=%q", got)
	}
	out := SerializeICS(root)
	if !strings.Contains(out, "UID:abc@hermes") {
		t.Fatalf("missing uid in %q", out)
	}
}

func TestFold(t *testing.T) {
	long := strings.Repeat("测", 60)
	f := foldLine("SUMMARY:" + long)
	for _, ln := range strings.Split(f, "\r\n") {
		if len(ln) > 76 {
			t.Fatalf("folded line too long (%d): %q", len(ln), ln)
		}
	}
}

func occDates(rule string, start time.Time, dates []string) []string {
	var got []string
	for _, ds := range dates {
		d, _ := time.Parse("2006-01-02", ds)
		day := time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, hkt)
		if occ := OccurrencesOnDate(start, rule, day); len(occ) > 0 {
			got = append(got, ds)
		}
	}
	return got
}

func TestRRuleDailyCount(t *testing.T) {
	start := time.Date(2026, 12, 20, 9, 0, 0, 0, hkt)
	got := occDates("FREQ=DAILY;COUNT=3", start, []string{"2026-12-20", "2026-12-21", "2026-12-22", "2026-12-23"})
	if strings.Join(got, ",") != "2026-12-20,2026-12-21,2026-12-22" {
		t.Fatalf("got %v", got)
	}
}

func TestRRuleWeeklyByDay(t *testing.T) {
	start := time.Date(2026, 12, 21, 9, 0, 0, 0, hkt) // Monday
	got := occDates("FREQ=WEEKLY;BYDAY=MO,WE", start, []string{"2026-12-22", "2026-12-23", "2026-12-28"})
	if strings.Join(got, ",") != "2026-12-23,2026-12-28" {
		t.Fatalf("got %v", got)
	}
}

func TestRRuleMonthlyByMonthDay(t *testing.T) {
	start := time.Date(2026, 10, 9, 9, 0, 0, 0, hkt)
	got := occDates("FREQ=MONTHLY;BYMONTHDAY=9", start, []string{"2026-11-09", "2026-11-10", "2026-12-09"})
	if strings.Join(got, ",") != "2026-11-09,2026-12-09" {
		t.Fatalf("got %v", got)
	}
}

func TestRRuleMonthlyOrdinalByDay(t *testing.T) {
	start := time.Date(2026, 12, 1, 9, 0, 0, 0, hkt)
	// second Tuesday of Dec 2026 = Dec 8
	got := occDates("FREQ=MONTHLY;BYDAY=2TU", start, []string{"2026-12-08", "2026-12-15"})
	if strings.Join(got, ",") != "2026-12-08" {
		t.Fatalf("got %v", got)
	}
}

func TestRRuleUntil(t *testing.T) {
	start := time.Date(2026, 12, 20, 9, 0, 0, 0, hkt)
	got := occDates("FREQ=DAILY;UNTIL=20261221T010000Z", start, []string{"2026-12-20", "2026-12-21", "2026-12-22"})
	// UNTIL 2026-12-21T01:00Z = 09:00 HKT Dec 21 -> Dec 20 & 21 match
	if strings.Join(got, ",") != "2026-12-20,2026-12-21" {
		t.Fatalf("got %v", got)
	}
}

func TestFindTargetsPrecedence(t *testing.T) {
	mk := func(uid, summary string) calEvent {
		root, _ := ParseICS("BEGIN:VCALENDAR\r\nBEGIN:VEVENT\r\nUID:" + uid + "\r\nSUMMARY:" + summary + "\r\nDTSTART:20261222T090000Z\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n")
		return calEvent{Root: root}
	}
	events := []calEvent{mk("a@hermes", "学车练车"), mk("b@hermes", "学车")}
	hits := findTargets(events, "b@hermes", false)
	if len(hits) != 1 || hits[0].uid != "b@hermes" {
		t.Fatalf("uid precedence failed: %+v", hits)
	}
	hits = findTargets(events, "学车", false)
	if len(hits) != 1 || hits[0].uid != "b@hermes" {
		t.Fatalf("exact summary precedence failed: %+v", hits)
	}
	hits = findTargets(events, "学车练", false)
	if len(hits) != 1 || hits[0].uid != "a@hermes" {
		t.Fatalf("substring failed: %+v", hits)
	}
}

func TestPyTimedelta(t *testing.T) {
	if got := pyTimedeltaStr(0); got != "0:00:00" {
		t.Fatal(got)
	}
	if got := pyTimedeltaStr(24 * time.Hour); got != "1 day, 0:00:00" {
		t.Fatal(got)
	}
}

func TestCanonicalRRule(t *testing.T) {
	got := canonicalRRule("BYDAY=MO;FREQ=WEEKLY;INTERVAL=2")
	if got != "FREQ=WEEKLY;INTERVAL=2;BYDAY=MO" {
		t.Fatal(got)
	}
}
