package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

const calendarMarker = "HolyArrs Event Relay: "

var errUnknownCalendarKind = errors.New("unknown calendar entry kind")

var calendarID = regexp.MustCompile(`^calendar\.[a-z0-9_]+$`)

type release struct {
	Kind, Name, Date, Album  string
	AirDay                   string `json:"air_day"`
	EpisodeName              string `json:"episode_name"`
	TitleID                  int    `json:"title_id"`
	ItemID                   int    `json:"item_id"`
	PartID                   int    `json:"part_id"`
	Season, Episode, Runtime int
	Timed                    bool
}

type releaseCalendar struct {
	Dates *[]release
}

type calendarEvent struct {
	Start       string `json:"dtstart"`
	End         string `json:"dtend"`
	Summary     string `json:"summary"`
	Description string `json:"description"`
}

type calendarTime struct {
	Date     string `json:"date"`
	DateTime string `json:"dateTime"`
}

type savedCalendarEvent struct {
	UID, Summary, Description string
	Start, End                calendarTime
}

func (value calendarTime) normalized() string {
	if value.Date != "" {
		return value.Date
	}
	if parsed, err := time.Parse(time.RFC3339Nano, value.DateTime); err == nil {
		return parsed.UTC().Format(time.RFC3339Nano)
	}
	return ""
}

func makeCalendarEvent(r release) (string, calendarEvent, error) {
	labels := map[string]string{
		"episode": "TV episode", "cinema": "Cinema release", "digital": "Digital release",
		"physical": "Disc release", "album": "Album release",
	}
	label, ok := labels[r.Kind]
	if !ok {
		return "", calendarEvent{}, errUnknownCalendarKind
	}
	name := strings.TrimSpace(r.Name)
	if name == "" {
		return "", calendarEvent{}, fmt.Errorf("calendar entry has no name")
	}
	identity := fmt.Sprintf("%s/%d/%d/%d/%d/%d", r.Kind, r.TitleID, r.ItemID, r.PartID, r.Season, r.Episode)
	if r.TitleID == 0 && r.ItemID == 0 && r.PartID == 0 {
		identity += "/" + name + "/" + r.Album
	}
	key := fmt.Sprintf("%x", sha256.Sum256([]byte(identity)))
	event := calendarEvent{Summary: name, Description: calendarMarker + key + "\n" + label}
	if r.Kind == "episode" {
		event.Summary += fmt.Sprintf(" S%02dE%02d", r.Season, r.Episode)
		if r.EpisodeName != "" {
			event.Summary += " · " + r.EpisodeName
		}
	} else if r.Kind == "album" && r.Album != "" {
		event.Summary += " · " + r.Album
	} else if r.Kind != "album" {
		event.Summary += " · " + label
	}

	if r.Kind == "episode" && r.Timed {
		start, err := time.Parse(time.RFC3339Nano, r.Date)
		if err != nil {
			return "", calendarEvent{}, fmt.Errorf("invalid episode time")
		}
		minutes := r.Runtime
		if minutes <= 0 || minutes > 1440 {
			minutes = 30
		}
		event.Start = start.UTC().Format(time.RFC3339Nano)
		event.End = start.Add(time.Duration(minutes) * time.Minute).UTC().Format(time.RFC3339Nano)
		return key, event, nil
	}
	day := r.Date
	if r.Kind == "episode" && r.AirDay != "" {
		day = r.AirDay
	}
	if len(day) >= 10 {
		day = day[:10]
	}
	start, err := time.Parse(time.DateOnly, day)
	if err != nil {
		return "", calendarEvent{}, fmt.Errorf("invalid release date")
	}
	event.Start = start.Format(time.DateOnly)
	event.End = start.AddDate(0, 0, 1).Format(time.DateOnly)
	return key, event, nil
}

func calendarGet(ctx context.Context, client *http.Client, endpoint, token string, dest any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return fmt.Errorf("invalid calendar API address")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("calendar API connection failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("calendar API returned HTTP %d", resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(dest); err != nil {
		return fmt.Errorf("invalid calendar JSON")
	}
	return nil
}

func calendarSocketURL(haURL string) string {
	if address, ok := strings.CutPrefix(haURL, "https://"); ok {
		return "wss://" + address + "/api/websocket"
	}
	return "ws://" + strings.TrimPrefix(haURL, "http://") + "/api/websocket"
}

func openCalendarSocket(ctx context.Context, haURL, token string) (*websocket.Conn, error) {
	socketURL := calendarSocketURL(haURL)
	dialer := websocket.Dialer{Proxy: pluginProxy, HandshakeTimeout: 10 * time.Second}
	conn, resp, err := dialer.DialContext(ctx, socketURL, nil)
	if err != nil {
		if resp != nil {
			defer resp.Body.Close()
			return nil, fmt.Errorf("Home Assistant WebSocket returned HTTP %d", resp.StatusCode)
		}
		return nil, fmt.Errorf("Home Assistant WebSocket connection failed")
	}
	conn.SetReadLimit(1 << 20)
	deadline := time.Now().Add(10 * time.Second)
	conn.SetReadDeadline(deadline)
	conn.SetWriteDeadline(deadline)
	var reply struct{ Type string }
	if conn.ReadJSON(&reply) != nil || reply.Type != "auth_required" ||
		conn.WriteJSON(map[string]string{"type": "auth", "access_token": token}) != nil ||
		conn.ReadJSON(&reply) != nil || reply.Type != "auth_ok" {
		conn.Close()
		return nil, fmt.Errorf("Home Assistant WebSocket authentication failed")
	}
	return conn, nil
}

type calendarChange struct {
	action, uid string
	event       calendarEvent
}

func calendarSnapshot(rows []release) (map[string]calendarEvent, bool, error) {
	desired := map[string]calendarEvent{}
	complete := true
	for _, row := range rows {
		key, event, err := makeCalendarEvent(row)
		if err == errUnknownCalendarKind {
			fmt.Printf("Calendar sync: skipping unknown release kind %q; deferring deletions for this pass.\n", row.Kind)
			complete = false
			continue
		}
		if err != nil {
			return nil, false, err
		}
		desired[key] = event
	}
	return desired, complete, nil
}

func reconcileCalendar(desired map[string]calendarEvent, saved []savedCalendarEvent, from, through string, allowDeletes bool) []calendarChange {
	var changes []calendarChange
	matched := map[string]bool{}
	for _, old := range saved {
		first, _, _ := strings.Cut(old.Description, "\n")
		key, managed := strings.CutPrefix(first, calendarMarker)
		start := old.Start.normalized()
		if !managed || len(key) != 64 || old.UID == "" || len(start) < 10 {
			continue
		}

		event, wanted := desired[key]
		if wanted && !matched[key] {
			matched[key] = true
			if old.Summary != event.Summary || old.Description != event.Description ||
				start != event.Start || old.End.normalized() != event.End {
				changes = append(changes, calendarChange{"update", old.UID, event})
			}
		} else if day := start[:10]; allowDeletes && day >= from && day <= through {
			changes = append(changes, calendarChange{"delete", old.UID, calendarEvent{}})
		}
	}
	for key, event := range desired {
		if !matched[key] {
			changes = append(changes, calendarChange{"create", "", event})
		}
	}
	return changes
}

func syncCalendar(ctx context.Context, local, ha *http.Client, target, token, haURL, haToken, entity string) error {
	now := time.Now().UTC()
	from := now.Format(time.DateOnly)
	through := now.AddDate(0, 0, 30).Format(time.DateOnly)
	query := url.Values{"from": {from}, "to": {through}}
	var library releaseCalendar
	if err := calendarGet(ctx, local, target+"/api/v1/calendar?"+query.Encode(), token, &library); err != nil {
		return fmt.Errorf("reading HolyArrs: %w", err)
	}
	// A missing or null dates field is ambiguous. Do not reconcile an incomplete snapshot.
	if library.Dates == nil {
		return fmt.Errorf("HolyArrs did not return a calendar dates array")
	}
	desired, complete, err := calendarSnapshot(*library.Dates)
	if err != nil {
		return err
	}
	window := url.Values{
		"start": {now.AddDate(0, 0, -2).Format(time.RFC3339)},
		"end":   {now.AddDate(0, 0, 32).Format(time.RFC3339)},
	}
	var saved []savedCalendarEvent
	if err := calendarGet(ctx, ha, haURL+"/api/calendars/"+entity+"?"+window.Encode(), haToken, &saved); err != nil {
		return fmt.Errorf("reading Home Assistant: %w", err)
	}
	if saved == nil {
		return fmt.Errorf("Home Assistant did not return a calendar event array")
	}
	for _, old := range saved {
		if strings.HasPrefix(old.Description, calendarMarker) &&
			(old.UID == "" || old.Start.normalized() == "" || old.End.normalized() == "") {
			return fmt.Errorf("Home Assistant omitted the ID or dates for a managed calendar event")
		}
	}
	changes := reconcileCalendar(desired, saved, from, through, complete)
	if len(changes) == 0 {
		if !complete {
			return nil
		}
		fmt.Printf("Home Assistant calendar is current (%d HolyArrs entries).\n", len(desired))
		return nil
	}
	conn, err := openCalendarSocket(ctx, haURL, haToken)
	if err != nil {
		return err
	}
	defer conn.Close()
	for i, change := range changes {
		if err := ctx.Err(); err != nil {
			return err
		}
		id := i + 1
		command := map[string]any{"id": id, "type": "calendar/event/" + change.action, "entity_id": entity}
		if change.uid != "" {
			command["uid"] = change.uid
		}
		if change.action != "delete" {
			command["event"] = change.event
		}
		deadline := time.Now().Add(10 * time.Second)
		conn.SetReadDeadline(deadline)
		conn.SetWriteDeadline(deadline)
		var reply struct {
			ID      int
			Success bool
			Error   struct{ Code string }
		}
		if conn.WriteJSON(command) != nil || conn.ReadJSON(&reply) != nil {
			return fmt.Errorf("calendar %s connection interrupted", change.action)
		}
		if reply.ID != id || !reply.Success {
			return fmt.Errorf("calendar %s rejected (%s)", change.action, strconv.Quote(reply.Error.Code))
		}
	}
	fmt.Printf("Home Assistant calendar synced %d HolyArrs entries (%d changes).\n", len(desired), len(changes))
	return nil
}

func calendarLoop(ctx context.Context, ha *http.Client, haURL, haToken, entity string, interval time.Duration) {
	if !calendarID.MatchString(entity) {
		fmt.Println("Calendar sync needs a calendar entity ID such as calendar.holyarrs_releases.")
		return
	}
	target := strings.TrimRight(os.Getenv("HOLYARRS_PLUGIN_TARGET"), "/")
	token := os.Getenv("HOLYARRS_PLUGIN_TOKEN")
	if target == "" || token == "" {
		fmt.Println("Calendar sync needs the approved calendar.read permission.")
		return
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	defer transport.CloseIdleConnections()
	local := &http.Client{Transport: transport, Timeout: 8 * time.Second, CheckRedirect: ha.CheckRedirect}
	for ctx.Err() == nil {
		if err := syncCalendar(ctx, local, ha, target, token, haURL, haToken, entity); err != nil {
			fmt.Printf("Calendar sync: %v\n", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
	}
}
