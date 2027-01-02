package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

const titleSnapshotPath = "titles?brief"

type metric struct {
	id, name, icon string
}

var sensorEndpoints = []struct {
	path    string
	metrics []metric
}{
	{titleSnapshotPath, []metric{{"library_titles", "Library titles", "bookshelf"}, {"movies", "Movies", "movie"}, {"shows", "TV shows", "television"}, {"albums", "Albums", "album"}, {"missing_albums", "Missing albums", "album"}}},
	{"downloads/view?limit=100", []metric{{"recent_downloads", "Recent downloads", "history"}, {"downloading", "Downloading", "download"}}},
	{"health/checks", []metric{{"health_issues", "Health issues", "heart-pulse"}}},
	{"needs-decision", []metric{{"needs_decision", "Needs a decision", "help-circle-outline"}}},
	{"home", []metric{
		{"library_on_disk", "Library items on disk", "harddisk"},
		{"library_missing", "Missing library items", "file-alert-outline"},
		{"library_downloading", "Library items on the way", "tray-arrow-down"},
		{"missing_movies", "Missing movies", "movie-off-outline"},
		{"missing_episodes", "Missing TV episodes", "television-off"},
	}},
}

func countRows(data json.RawMessage, field string, matches ...string) ([]int, error) {
	var rows []map[string]string
	var objects []map[string]json.RawMessage
	if err := json.Unmarshal(data, &objects); err != nil {
		return nil, err
	}
	for _, object := range objects {
		row := make(map[string]string)
		for _, key := range []string{field, "state"} {
			var value string
			if raw, ok := object[key]; ok {
				if err := json.Unmarshal(raw, &value); err != nil {
					return nil, err
				}
			}
			row[key] = value
		}
		rows = append(rows, row)
	}
	counts := make([]int, 1+len(matches))
	counts[0] = len(rows)
	for _, row := range rows {
		for i, match := range matches {
			if row[field] == match {
				counts[i+1]++
			}
		}
	}
	if field == "confirmed" {
		counts[0] = 0
		for _, row := range rows {
			state := row[field]
			if state == "" {
				state = row["state"]
			}
			if state == "warning" || state == "error" {
				counts[0]++
			} else if state != "ok" {
				return nil, fmt.Errorf("invalid check state")
			}
		}
	}
	return counts, nil
}

// A negative count represents an unavailable media kind.
func snapshotCounts(path string, body map[string]json.RawMessage) ([]int, error) {
	switch path {
	case titleSnapshotPath:
		return countRows(body["titles"], "kind", "movie", "show")
	case "downloads/view?limit=100":
		return countRows(body["downloads"], "phase", "downloading")
	case "health/checks":
		return countRows(body["checks"], "confirmed")
	case "needs-decision":
		var count *int
		if err := json.Unmarshal(body["count"], &count); err != nil || count == nil || *count < 0 {
			return nil, fmt.Errorf("invalid decision count")
		}
		return []int{*count}, nil
	case "home":
		var library map[string]map[string]int
		if err := json.Unmarshal(body["library"], &library); err != nil || library == nil {
			return nil, fmt.Errorf("invalid Home summary")
		}
		counts := []int{0, 0, 0, -1, -1}
		for kind, data := range library {
			for i, key := range []string{"on_disk", "missing", "downloading"} {
				value, ok := data[key]
				if !ok || value < 0 {
					return nil, fmt.Errorf("invalid Home count")
				}
				counts[i] += value
			}
			switch kind {
			case "movie":
				counts[3] = data["missing"]
			case "show":
				counts[4] = data["missing"]
			}
		}
		return counts, nil
	}
	return nil, fmt.Errorf("unknown sensor endpoint")
}

func fetchSnapshotBody(ctx context.Context, client *http.Client, target, token, path string) (map[string]json.RawMessage, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target+"/api/v1/"+path, nil)
	if err != nil {
		return nil, fmt.Errorf("invalid HolyArrs API address")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("connection failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var body map[string]json.RawMessage
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&body); err != nil {
		return nil, fmt.Errorf("invalid JSON response")
	}
	return body, nil
}

func fetchSnapshot(ctx context.Context, client *http.Client, target, token, path string) ([]int, error) {
	body, err := fetchSnapshotBody(ctx, client, target, token, path)
	if err != nil {
		return nil, err
	}
	counts, err := snapshotCounts(path, body)
	if err != nil || path != titleSnapshotPath {
		return counts, err
	}

	albums, missing, err := countAlbums(ctx, client, target, token, body["titles"])
	if err != nil {
		fmt.Printf("HolyArrs sensor snapshot albums: %v\n", err)
		albums, missing = -1, -1
	}
	return append(counts, albums, missing), nil
}

func countAlbums(ctx context.Context, client *http.Client, target, token string, data json.RawMessage) (int, int, error) {
	var titles []struct {
		Kind string          `json:"kind"`
		ID   json.RawMessage `json:"id"`
	}
	if err := json.Unmarshal(data, &titles); err != nil || titles == nil {
		return 0, 0, fmt.Errorf("invalid title list")
	}
	total, missing := 0, 0
	for _, title := range titles {
		if title.Kind != "artist" {
			continue
		}
		var id int64
		if err := json.Unmarshal(title.ID, &id); err != nil || id <= 0 {
			return 0, 0, fmt.Errorf("invalid artist title ID")
		}
		path := fmt.Sprintf("titles/%d/albums", id)
		body, err := fetchSnapshotBody(ctx, client, target, token, path)
		if err != nil {
			return 0, 0, fmt.Errorf("%s: %w", path, err)
		}
		var albums []struct {
			Type     string `json:"type"`
			Included bool   `json:"included"`
			Missing  *int   `json:"missing"`
		}
		if err := json.Unmarshal(body["albums"], &albums); err != nil || albums == nil {
			return 0, 0, fmt.Errorf("%s: invalid album list", path)
		}
		for _, album := range albums {
			if album.Type != "album" || !album.Included {
				continue
			}
			if album.Missing == nil || *album.Missing < 0 {
				return 0, 0, fmt.Errorf("%s: invalid missing track count", path)
			}
			total++
			if *album.Missing > 0 {
				missing++
			}
		}
	}
	return total, missing, nil
}

func publishMetric(ctx context.Context, client *http.Client, target, token string, sensor metric, count int) error {
	state := "unavailable"
	if count >= 0 {
		state = strconv.Itoa(count)
	}
	body, err := json.Marshal(map[string]any{
		"state":      state,
		"attributes": map[string]string{"friendly_name": "HolyArrs Push " + sensor.name, "icon": "mdi:" + sensor.icon, "state_class": "measurement"},
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target+"/api/states/sensor.holyarrs_push_"+sensor.id, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("invalid Home Assistant API address")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("connection failed")
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, 8192))
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}

func snapshots(ctx context.Context, client *http.Client, haURL, haToken string, interval time.Duration) {
	target := strings.TrimRight(os.Getenv("HOLYARRS_PLUGIN_TARGET"), "/")
	token := os.Getenv("HOLYARRS_PLUGIN_TOKEN")
	if target == "" || token == "" {
		fmt.Println("Sensor snapshots need the approved HolyArrs read permissions.")
		return
	}

	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	defer transport.CloseIdleConnections()
	local := &http.Client{Transport: transport, Timeout: 8 * time.Second, CheckRedirect: client.CheckRedirect}
	for ctx.Err() == nil {
		published, expected := 0, 0
		for _, group := range sensorEndpoints {
			expected += len(group.metrics)
			counts, err := fetchSnapshot(ctx, local, target, token, group.path)
			if err != nil {
				fmt.Printf("HolyArrs sensor snapshot %s: %v\n", group.path, err)
			}
			for i, sensor := range group.metrics {
				if ctx.Err() != nil {
					return
				}
				count := -1
				if err == nil {
					count = counts[i]
				}
				if err := publishMetric(ctx, client, haURL, haToken, sensor, count); err != nil {
					fmt.Printf("Could not publish %s: %v\n", sensor.id, err)
				} else {
					published++
				}
			}
		}
		fmt.Printf("Home Assistant sensor snapshot published %d of %d states.\n", published, expected)
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
	}
}
