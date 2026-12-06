package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestCalendarSnapshotSkipsUnknownKinds(t *testing.T) {
	const day = "2026-12-06"
	known := []release{
		{Kind: "album", Name: "Existing album", Date: day, TitleID: 1},
		{Kind: "digital", Name: "New movie", Date: day, TitleID: 2},
	}
	_, existing, err := makeCalendarEvent(known[0])
	if err != nil {
		t.Fatal(err)
	}
	saved := []savedCalendarEvent{
		{UID: "existing", Summary: "Old summary", Description: existing.Description, Start: calendarTime{Date: day}},
		{UID: "stale", Description: calendarMarker + strings.Repeat("f", 64), Start: calendarTime{Date: day}},
		{UID: "manual", Summary: "Manual entry", Start: calendarTime{Date: day}},
	}

	for _, test := range []struct {
		name     string
		rows     []release
		complete bool
	}{
		{"unknown kind", append([]release{{Kind: "future-kind"}}, known...), false},
		{"complete snapshot", known, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			desired, complete, err := calendarSnapshot(test.rows)
			if err != nil || complete != test.complete || len(desired) != 2 {
				t.Fatalf("snapshot has %d events, complete=%t, err=%v", len(desired), complete, err)
			}
			changes := reconcileCalendar(desired, saved, day, day, complete)
			var created, updated, deleted bool
			for _, change := range changes {
				switch {
				case change.action == "create" && change.event.Summary == "New movie · Digital release":
					created = true
				case change.action == "update" && change.uid == "existing":
					updated = true
				case change.action == "delete" && change.uid == "stale":
					deleted = true
				default:
					t.Fatalf("unexpected change: %+v", change)
				}
			}
			if !created || !updated || deleted != test.complete {
				t.Fatalf("unexpected calendar changes: %+v", changes)
			}
		})
	}
}

func TestSyncCalendarWithUnknownRelease(t *testing.T) {
	day := time.Now().UTC().Format(time.DateOnly)
	movie := release{Kind: "digital", Name: "Known movie", Date: day, TitleID: 3}
	_, event, err := makeCalendarEvent(movie)
	if err != nil {
		t.Fatal(err)
	}

	type calendarCommand struct {
		ID        int
		Type, UID string
	}
	commands := make(chan calendarCommand, 10)
	upgrader := websocket.Upgrader{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/calendar":
			rows := []release{movie, {Kind: "album", Name: "New album", Date: day}}
			if r.Header.Get("Authorization") == "Bearer partial" {
				rows = append(rows, release{Kind: "future-kind"})
			}
			json.NewEncoder(w).Encode(releaseCalendar{Dates: &rows})
		case "/api/calendars/calendar.holyarrs":
			json.NewEncoder(w).Encode([]savedCalendarEvent{
				{UID: "movie", Summary: "Old title", Description: event.Description, Start: calendarTime{Date: event.Start}, End: calendarTime{Date: event.End}},
				{UID: "stale", Description: calendarMarker + strings.Repeat("f", 64), Start: calendarTime{Date: event.Start}, End: calendarTime{Date: event.End}},
				{UID: "manual", Summary: "Manual entry", Start: calendarTime{Date: event.Start}, End: calendarTime{Date: event.End}},
			})
		case "/api/websocket":
			conn, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				t.Error(err)
				return
			}
			defer conn.Close()
			var auth map[string]string
			if conn.WriteJSON(map[string]string{"type": "auth_required"}) != nil ||
				conn.ReadJSON(&auth) != nil || auth["access_token"] != "ha-token" ||
				conn.WriteJSON(map[string]string{"type": "auth_ok"}) != nil {
				t.Error("mock Home Assistant authentication failed")
				return
			}
			for {
				var command calendarCommand
				if conn.ReadJSON(&command) != nil {
					return
				}
				commands <- command
				if conn.WriteJSON(map[string]any{"id": command.ID, "success": true}) != nil {
					return
				}
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect || r.Host != strings.TrimPrefix(server.URL, "http://") {
			http.Error(w, "unexpected proxy target", http.StatusBadRequest)
			return
		}
		upstream, err := net.DialTimeout("tcp", r.Host, 5*time.Second)
		if err != nil {
			http.Error(w, "upstream unavailable", http.StatusBadGateway)
			return
		}
		defer upstream.Close()
		client, buffered, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer client.Close()
		if _, err := buffered.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
			t.Error(err)
			return
		}
		if err := buffered.Flush(); err != nil {
			t.Error(err)
			return
		}
		go func() {
			io.Copy(upstream, buffered)
			upstream.Close()
		}()
		io.Copy(client, upstream)
	}))
	defer proxy.Close()
	t.Setenv("HTTP_PROXY", proxy.URL)

	for _, pass := range []struct {
		token string
		want  []string
	}{
		{"partial", []string{"calendar/event/update:movie", "calendar/event/create:"}},
		{"complete", []string{"calendar/event/update:movie", "calendar/event/delete:stale", "calendar/event/create:"}},
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := syncCalendar(ctx, server.Client(), server.Client(), server.URL, pass.token, server.URL, "ha-token", "calendar.holyarrs")
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for len(commands) > 0 {
			command := <-commands
			got = append(got, command.Type+":"+command.UID)
		}
		if !slices.Equal(got, pass.want) {
			t.Fatalf("%s snapshot commands = %v; want %v", pass.token, got, pass.want)
		}
	}
}
