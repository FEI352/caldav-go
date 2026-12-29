package caldav

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/xml"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"
)

type calClient struct {
	base     string
	user     string
	pass     string
	http     *http.Client
	calURL   string
	calFound bool
}

func passFirst(path string) string {
	out, err := exec.Command("pass", "show", path).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func newCalClient() *calClient {
	base := os.Getenv("CALDAV_BASE_URL")
	if base == "" {
		base = "https://ching.icu/dav/cal/"
	}
	user := os.Getenv("CALDAV_USERNAME")
	if user == "" {
		user = "jaupuihing@ching.icu"
	}
	pw := strings.TrimSpace(string(mustPassOutput()))
	tr := &http.Transport{
		TLSClientConfig: &tls.Config{ServerName: hostOf(base)},
		DialContext:     meshFirstDial,
	}
	return &calClient{base: base, user: user, pass: pw, http: &http.Client{Transport: tr, Timeout: 45 * time.Second}}
}

func mustPassOutput() []byte {
	out, err := exec.Command("pass", "show", "assistant/stalwart/jaupuihing@ching.icu").Output()
	if err != nil {
		return nil
	}
	return out
}

func hostOf(u string) string {
	if parsed, err := url.Parse(u); err == nil {
		return parsed.Hostname()
	}
	return ""
}

// meshFirstDial dials 10.144.144.1:443 first for ching.icu (fleet mesh path to
// Softbank.Tokyo), falling back to DNS. TLS ServerName stays ching.icu.
func meshFirstDial(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	if host == "ching.icu" {
		c, err := (&net.Dialer{Timeout: 4 * time.Second}).DialContext(ctx, network, "10.144.144.1:"+port)
		if err == nil {
			return c, nil
		}
	}
	d := &net.Dialer{Timeout: 12 * time.Second}
	return d.DialContext(ctx, network, addr)
}

func (c *calClient) do(method, u string, body []byte, depth string, extra map[string]string) (int, []byte, http.Header, error) {
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, u, rdr)
	if err != nil {
		return 0, nil, nil, err
	}
	req.SetBasicAuth(c.user, c.pass)
	if depth != "" {
		req.Header.Set("Depth", depth)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/xml; charset=utf-8")
	}
	for k, v := range extra {
		req.Header.Set(k, v)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b, resp.Header, nil
}

// --- WebDAV multistatus parsing ---

type davHref struct {
	Href      string `xml:"DAV: href"`
	Propstat  []davPropstat `xml:"DAV: propstat"`
}
type davPropstat struct {
	Status string `xml:"DAV: status"`
	Prop   davProp `xml:",any"`
}
type davProp struct {
	Resourcetype   davResourcetype `xml:"DAV: resourcetype"`
	CurrentUserPrincipal davHrefOnly `xml:"DAV: current-user-principal"`
	CalendarHomeSet davHrefOnly `xml:"urn:ietf:params:xml:ns:caldav calendar-home-set"`
	CalendarData   string `xml:"urn:ietf:params:xml:ns:caldav calendar-data"`
	DisplayName    string `xml:"DAV: displayname"`
}
type davResourcetype struct {
	Collection *string `xml:"DAV: collection"`
	Calendar   *string `xml:"urn:ietf:params:xml:ns:caldav calendar"`
	Principal  *string `xml:"DAV: principal"`
}
type davHrefOnly struct {
	Href string `xml:"DAV: href"`
}
type multistatus struct {
	Responses []davHref `xml:"DAV: response"`
}

func parseMultistatus(b []byte) (*multistatus, error) {
	var ms multistatus
	if err := xml.Unmarshal(b, &ms); err != nil {
		return nil, err
	}
	return &ms, nil
}

func (ms *multistatus) propOf(hrefIdx int) *davProp {
	if hrefIdx < 0 || hrefIdx >= len(ms.Responses) {
		return nil
	}
	for _, ps := range ms.Responses[hrefIdx].Propstat {
		if strings.Contains(ps.Status, "200") && (ps.Prop.Resourcetype.Collection != nil || ps.Prop.Resourcetype.Calendar != nil || ps.Prop.Resourcetype.Principal != nil) {
			return &ps.Prop
		}
	}
	if len(ms.Responses[hrefIdx].Propstat) > 0 {
		return &ms.Responses[hrefIdx].Propstat[0].Prop
	}
	return nil
}

func resolveHref(base, href string) string {
	if href == "" {
		return ""
	}
	if strings.HasPrefix(href, "http://") || strings.HasPrefix(href, "https://") {
		return href
	}
	bu, err := url.Parse(base)
	if err != nil {
		return href
	}
	if strings.HasPrefix(href, "/") {
		return bu.Scheme + "://" + bu.Host + href
	}
	// relative to base dir
	dir := bu.Path
	if !strings.HasSuffix(dir, "/") {
		if i := strings.LastIndex(dir, "/"); i >= 0 {
			dir = dir[:i+1]
		}
	}
	return bu.Scheme + "://" + bu.Host + dir + href
}

const propfindDyn = `<?xml version="1.0" encoding="utf-8" ?>
<D:propfind xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav">
  <D:prop>
    <D:resourcetype/>
    <D:current-user-principal/>
    <C:calendar-home-set/>
    <D:displayname/>
  </D:prop>
</D:propfind>`

func (c *calClient) calendarURL() (string, error) {
	if c.calFound {
		return c.calURL, nil
	}
	// 1) current-user-principal on base
	code, body, _, err := c.do("PROPFIND", c.base, []byte(propfindDyn), "0", nil)
	var principalHref string
	if err == nil && code < 400 {
		if ms, e := parseMultistatus(body); e == nil && len(ms.Responses) > 0 {
			p := ms.propOf(0)
			if p != nil {
				principalHref = p.CurrentUserPrincipal.Href
			}
		}
	}
	homeHref := ""
	if principalHref != "" {
		pu := resolveHref(c.base, principalHref)
		code2, body2, _, err2 := c.do("PROPFIND", pu, []byte(propfindDyn), "0", nil)
		if err2 == nil && code2 < 400 {
			if ms, e := parseMultistatus(body2); e == nil && len(ms.Responses) > 0 {
				p := ms.propOf(0)
				if p != nil {
					homeHref = p.CalendarHomeSet.Href
				}
			}
		}
	}
	candidates := []string{}
	if homeHref != "" {
		candidates = append(candidates, resolveHref(c.base, homeHref))
	}
	candidates = append(candidates, c.base)
	for _, cand := range candidates {
		cal, err := c.firstCalendarChild(cand)
		if err == nil && cal != "" {
			c.calURL, c.calFound = cal, true
			return cal, nil
		}
	}
	// last resort: base itself treated as calendar home/calendar
	c.calURL, c.calFound = c.base, true
	return c.base, nil
}

func (c *calClient) firstCalendarChild(u string) (string, error) {
	code, body, _, err := c.do("PROPFIND", u, []byte(propfindDyn), "1", nil)
	if err != nil {
		return "", err
	}
	if code >= 400 {
		return "", fmt.Errorf("PROPFIND %s: HTTP %d", u, code)
	}
	ms, err := parseMultistatus(body)
	if err != nil {
		return "", err
	}
	for i, resp := range ms.Responses {
		if i == 0 {
			continue // self
		}
		p := ms.propOf(i)
		if p != nil && p.Resourcetype.Calendar != nil {
			return resolveHref(u, resp.Href), nil
		}
	}
	return "", nil
}

type calEvent struct {
	Href string
	Raw  string
	Root *Comp
}

func (c *calClient) listEvents() ([]calEvent, error) {
	cal, err := c.calendarURL()
	if err != nil {
		return nil, err
	}
	reportBody := `<?xml version="1.0" encoding="utf-8" ?>
<C:calendar-query xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav">
  <D:prop><D:getetag/><C:calendar-data/></D:prop>
  <C:filter><C:comp-filter name="VCALENDAR"><C:comp-filter name="VEVENT"/></C:comp-filter></C:filter>
</C:calendar-query>`
	code, body, _, err := c.do("REPORT", cal, []byte(reportBody), "1", map[string]string{"Content-Type": "application/xml; charset=utf-8"})
	if err != nil || code >= 400 {
		// fallback: PROPFIND depth 1 with calendar-data
		pf := `<?xml version="1.0" encoding="utf-8" ?>
<D:propfind xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav">
  <D:prop><D:getetag/><C:calendar-data/></D:prop>
</D:propfind>`
		code, body, _, err = c.do("PROPFIND", cal, []byte(pf), "1", nil)
		if err != nil {
			return nil, err
		}
		if code >= 400 {
			return nil, fmt.Errorf("CalDAV list HTTP %d: %s", code, string(body))
		}
	}
	ms, err := parseMultistatus(body)
	if err != nil {
		return nil, err
	}
	var out []calEvent
	for i, resp := range ms.Responses {
		p := ms.propOf(i)
		if p == nil || strings.TrimSpace(p.CalendarData) == "" {
			continue
		}
		root, perr := ParseICS(p.CalendarData)
		if perr != nil {
			continue
		}
		out = append(out, calEvent{Href: resolveHref(cal, resp.Href), Raw: p.CalendarData, Root: root})
	}
	return out, nil
}

func (c *calClient) saveEvent(href, icalStr string) error {
	u := href
	if u == "" {
		cal, err := c.calendarURL()
		if err != nil {
			return err
		}
		u = cal
		if !strings.HasSuffix(u, "/") {
			u += "/"
		}
		u += "event-" + fmt.Sprint(time.Now().UnixNano()) + ".ics"
	}
	code, body, _, err := c.do("PUT", u, []byte(icalStr), "", map[string]string{"Content-Type": "text/calendar; charset=utf-8"})
	if err != nil {
		return err
	}
	if code < 200 || code >= 300 {
		return fmt.Errorf("PUT HTTP %d: %s", code, string(body))
	}
	return nil
}

func (c *calClient) deleteEvent(href string) error {
	code, body, _, err := c.do("DELETE", href, nil, "", nil)
	if err != nil {
		return err
	}
	if code >= 400 {
		return fmt.Errorf("DELETE HTTP %d: %s", code, string(body))
	}
	return nil
}
