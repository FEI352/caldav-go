package caldav

import (
	"bufio"
	"fmt"
	"strings"
	"time"
	_ "time/tzdata"
)

// ---------- iCalendar model ----------

type Prop struct {
	Name  string // upper-case property name
	Params string // raw params incl leading ';', "" if none
	Value string // raw (escaped) value, unfolded
}

type Comp struct {
	Name     string
	Props    []*Prop
	Children []*Comp
}

func (c *Comp) Get(name string) *Prop {
	for _, p := range c.Props {
		if p.Name == name {
			return p
		}
	}
	return nil
}

func (c *Comp) GetAll(name string) []*Prop {
	var out []*Prop
	for _, p := range c.Props {
		if p.Name == name {
			out = append(out, p)
		}
	}
	return out
}

func (c *Comp) Set(name, params, value string) {
	if p := c.Get(name); p != nil {
		p.Params = params
		p.Value = value
		return
	}
	c.Props = append(c.Props, &Prop{Name: name, Params: params, Value: value})
}

func (c *Comp) Walk(name string) []*Comp {
	var out []*Comp
	var rec func(*Comp)
	rec = func(x *Comp) {
		for _, ch := range x.Children {
			if ch.Name == name {
				out = append(out, ch)
			}
			rec(ch)
		}
	}
	rec(c)
	return out
}

// ParseICS parses an iCalendar stream (LF or CRLF, folded lines).
func ParseICS(s string) (*Comp, error) {
	root := &Comp{Name: "ROOT"}
	stack := []*Comp{root}
	sc := bufio.NewScanner(strings.NewReader(strings.ReplaceAll(s, "\r\n", "\n")))
	sc.Buffer(make([]byte, 0, 1024*1024), 1024*1024)
	var lines []string
	for sc.Scan() {
		ln := sc.Text()
		if (strings.HasPrefix(ln, " ") || strings.HasPrefix(ln, "\t")) && len(lines) > 0 {
			lines[len(lines)-1] += ln[1:]
		} else {
			lines = append(lines, ln)
		}
	}
	for _, ln := range lines {
		if ln == "" {
			continue
		}
		idx := -1
		inQ := false
		for i := 0; i < len(ln); i++ {
			if ln[i] == 34 { // double quote
				inQ = !inQ
			}
			if ln[i] == 58 && !inQ { // colon outside quotes
				idx = i
				break
			}
		}
		if idx < 0 {
			continue
		}
		head, val := ln[:idx], ln[idx+1:]
		parts := strings.SplitN(head, ";", 2)
		name := strings.ToUpper(parts[0])
		params := ""
		if len(parts) == 2 {
			params = ";" + parts[1]
		}
		switch name {
		case "BEGIN":
			nc := &Comp{Name: strings.ToUpper(strings.TrimSpace(val))}
			top := stack[len(stack)-1]
			top.Children = append(top.Children, nc)
			stack = append(stack, nc)
		case "END":
			if len(stack) > 1 {
				stack = stack[:len(stack)-1]
			}
		default:
			top := stack[len(stack)-1]
			top.Props = append(top.Props, &Prop{Name: name, Params: params, Value: val})
		}
	}
	return root, nil
}

func escapeText(s string) string {
	r := strings.NewReplacer("\\", "\\\\", "\n", "\\n", "\r", "", ";", "\\;", ",", "\\,")
	return r.Replace(s)
}

func unescapeText(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			switch s[i] {
			case 'n', 'N':
				b.WriteByte('\n')
			default:
				b.WriteByte(s[i])
			}
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func foldLine(line string) string {
	// RFC 5545: max 75 octets per line; continuation lines start with space.
	var out []string
	cur := ""
	curBytes := 0
	limit := 75
	for _, r := range line {
		rb := len(string(r))
		if curBytes+rb > limit && cur != "" {
			out = append(out, cur)
			cur = " "
			curBytes = 1
			limit = 75
		}
		cur += string(r)
		curBytes += rb
	}
	out = append(out, cur)
	return strings.Join(out, "\r\n")
}

func (c *Comp) serialize(b *strings.Builder) {
	b.WriteString(foldLine("BEGIN:"+c.Name) + "\r\n")
	for _, p := range c.Props {
		b.WriteString(foldLine(p.Name+p.Params+":"+p.Value) + "\r\n")
	}
	for _, ch := range c.Children {
		ch.serialize(b)
	}
	b.WriteString(foldLine("END:"+c.Name) + "\r\n")
}

func SerializeICS(root *Comp) string {
	var b strings.Builder
	for _, ch := range root.Children {
		ch.serialize(&b)
	}
	return b.String()
}

// ---------- date/time values ----------

var hkt = time.FixedZone("HKT", 8*3600)

type dtValue struct {
	IsDate bool
	IsUTC  bool
	TZID   string
	Wall   time.Time // wall-clock components (location = tz or HKT/UTC placeholder)
	Loc    *time.Location
}

func parseDTValue(p *Prop) (dtValue, bool) {
	if p == nil {
		return dtValue{}, false
	}
	v := strings.TrimSpace(p.Value)
	tzid := paramVal(p.Params, "TZID")
	if len(v) == 8 && !strings.Contains(v, "T") {
		t, err := time.Parse("20060102", v)
		if err != nil {
			return dtValue{}, false
		}
		return dtValue{IsDate: true, TZID: tzid, Wall: t}, true
	}
	isUTC := strings.HasSuffix(v, "Z")
	core := strings.TrimSuffix(v, "Z")
	t, err := time.Parse("20060102T150405", core)
	if err != nil {
		// tolerate missing seconds
		t, err = time.Parse("20060102T1504", core)
		if err != nil {
			return dtValue{}, false
		}
	}
	loc := hkt
	if isUTC {
		loc = time.UTC
	} else if tzid != "" {
		if l, err := time.LoadLocation(tzid); err == nil {
			loc = l
		}
	}
	wall := time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), 0, loc)
	dv := dtValue{IsUTC: isUTC, TZID: tzid, Wall: wall, Loc: loc}
	return dv, true
}

func paramVal(params, key string) string {
	for _, seg := range strings.Split(params, ";") {
		if seg == "" {
			continue
		}
		kv := strings.SplitN(seg, "=", 2)
		if len(kv) == 2 && strings.EqualFold(kv[0], key) {
			return strings.Trim(kv[1], "\"")
		}
	}
	return ""
}

// Instant returns the absolute instant (naive treated as HKT instant).
func (d dtValue) Instant() time.Time {
	if d.IsDate {
		return time.Date(d.Wall.Year(), d.Wall.Month(), d.Wall.Day(), 0, 0, 0, 0, hkt)
	}
	return d.Wall
}

// HKTWall returns wall time in HKT frame.
func (d dtValue) HKTWall() time.Time {
	if d.IsDate {
		return time.Date(d.Wall.Year(), d.Wall.Month(), d.Wall.Day(), 9, 0, 0, 0, hkt)
	}
	return d.Wall.In(hkt)
}

// PyStr mirrors Python str(datetime.date/datetime).
func (d dtValue) PyStr() string {
	if d.IsDate {
		return d.Wall.Format("2006-01-02")
	}
	t := d.Wall
	base := t.Format("2006-01-02 15:04:05")
	if d.IsUTC {
		return base + "+00:00"
	}
	if d.TZID != "" {
		_, off := t.Zone()
		return base + fmt.Sprintf("%+03d:%02d", off/3600, abs(off%3600)/60)
	}
	return base
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

func formatDTParam(dt dtValue) string {
	return dt.Wall.Format("20060102T")
}

func dtRaw(p *Prop) (dtValue, bool) { return parseDTValue(p) }

// formatVal formats a time as iCalendar DATE-TIME in its own frame.
func formatVal(t time.Time, isUTC bool) string {
	if isUTC {
		return t.UTC().Format("20060102T150405Z")
	}
	return t.Format("20060102T150405")
}

func formatDateVal(t time.Time) string { return t.Format("20060102") }
