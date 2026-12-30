package caldav

// Exported surface for library consumers (dailynote-pipeline-go etc.).
// The CLI entry points live in the same package but keep their original
// unexported names; these wrappers are the stable API.

// Client is the CalDAV HTTP client (formerly unexported calClient).
type Client = calClient

// DayEvent is one event projected onto a single HKT day.
type DayEvent = dayEvent

// NewClient builds a client from the standard pass entries / env overrides.
func NewClient() *Client { return newCalClient() }

// EventsForDate returns the day's events (recurrence expanded, HKT).
func EventsForDate(c *Client, dateStr string) ([]DayEvent, error) {
	return eventsForDate(c, dateStr)
}

// ListEvents returns the raw calendar events (href + ics text).
func ListEvents(c *Client) ([]calEvent, error) { return c.listEvents() }

// RunPush / RunMod / RunSchedule are the CLI subcommand entry points.
func RunPush(args []string) int     { return runPush(args) }
func RunMod(args []string) int      { return runMod(args) }
func RunSchedule(args []string) int { return runSchedule(args) }

// Event is one raw calendar event (href + ics text + parsed root).
type Event = calEvent

// SaveEvent writes an event's ics back to its href (PUT).
func (c *Client) SaveEvent(href, ics string) error { return c.saveEvent(href, ics) }

// DeleteEvent removes the event at href.
func (c *Client) DeleteEvent(href string) error { return c.deleteEvent(href) }

// ListEvents as a method (mirrors the package-level ListEvents helper).
func (c *Client) ListEvents() ([]Event, error) { return c.listEvents() }
