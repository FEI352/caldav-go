# caldav-go

Go multicall CalDAV client. One binary dispatched by argv[0]:
`caldav-push` (create/batch/upsert), `caldav-mod`
(search/delete/modify/exclude), `caldav-schedule` (day timeline).
Installed at `/usr/local/bin/caldav-go` with the three names as
symlinks in `/usr/local/bin/`.

## Calendar discovery contract

Server `https://ching.icu/dav/cal/` (Stalwart on Softbank.Tokyo,
mesh-first dial 10.144.144.1:443, TLS ServerName stays ching.icu;
credentials from pass entry `assistant/stalwart/jaupuihing@ching.icu`,
overridable via `CALDAV_BASE_URL` / `CALDAV_USERNAME`).

Discovery: PROPFIND base -> current-user-principal -> PROPFIND
principal -> calendar-home-set -> first calendar child of the home
collection. Stalwart emits `calendar` and `calendar-home-set`
elements in the CalDAV namespace (`urn:ietf:params:xml:ns:caldav`,
any prefix); Go xml tags must use that namespace URL, not `DAV:`.
An earlier build used `DAV:` tags, discovery silently fell back
to the base collection, PUTs to the base returned 404 while
`saveEvent` ignored the status and reported success — creates
were lost and reads came back empty. Fixed 2026-12-22: correct
namespace tags plus PUT status checking (see
`TestParseMultistatusCalendarResourcetype`,
`TestParseMultistatusCalendarHomeSet`, `TestSaveEventHTTPStatus`).

## Build and test

On Chromebook (never build on NY/HK):
`go test ./... && go build -o caldav-go .`
Then install over `/usr/local/bin/caldav-go` (back up first).

## Rollback

Previous binary: `/usr/local/bin/caldav-go.bak-20261222102955`;
Python originals are kept next to the symlinks as
`caldav-*.bak-*` files.

ICS line parsing splits name/params from the value at the first
colon outside double quotes. Servers may emit quoted TZID values
containing colons (`TZID="UTC+08:00"`); splitting at the first
colon regardless of quotes garbled DTSTART and silently broke
reschedule for such events (fixed 2026-12-22, regression test
`TestParseICSQuotedTZIDColon`).

Emitters quote TZID values containing colons
(`TZID="UTC+08:00"`). Unquoted `TZID=UTC+08:00` is malformed
iCalendar segment syntax: readers that split a content line at
the first colon outside quotes misread the DTSTART value, which
made created events invisible in day-schedule expansion even
though the server stored them correctly.
