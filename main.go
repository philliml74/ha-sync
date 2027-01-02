package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type event struct {
	Type     string       `json:"event"`
	ID       int64        `json:"id"`
	Delivery string       `json:"delivery,omitempty"`
	At       string       `json:"at,omitempty"`
	Test     bool         `json:"test"`
	Payload  eventPayload `json:"payload"`
}

type eventPayload struct {
	Test      bool   `json:"test,omitempty"`
	Moment    string `json:"moment,omitempty"`
	EventKind string `json:"event_kind,omitempty"`
	Subject   string `json:"subject,omitempty"`
}

func pluginProxy(req *http.Request) (*url.URL, error) {
	for _, key := range []string{strings.ToUpper(req.URL.Scheme) + "_PROXY", "ALL_PROXY"} {
		if value := os.Getenv(key); value != "" {
			proxy, err := url.Parse(value)
			if err == nil && proxy.Scheme == "http" && proxy.Hostname() != "" {
				return proxy, nil
			}
			return nil, fmt.Errorf("invalid HolyArrs proxy configuration")
		}
	}
	return nil, fmt.Errorf("HolyArrs proxy unavailable; save the Home Assistant hostname under the plugin’s owner hosts")
}

func endpoint() string {
	raw := strings.TrimRight(strings.TrimSpace(os.Getenv("HOLYARRS_PLUGIN_SETTING_HOME_ASSISTANT_URL")), "/")
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" || parsed.User != nil ||
		parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return ""
	}
	return raw + "/api/events/holyarrs_event"
}

func send(client *http.Client, endpoint, token string, incoming event) {
	body, err := json.Marshal(incoming)
	if err != nil {
		fmt.Println("Could not encode the event.")
		return
	}
	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		fmt.Println("Could not construct the Home Assistant event request.")
		return
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		fmt.Println("Home Assistant event delivery failed. Check the approved website, proxy, and connection.")
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		fmt.Printf("Home Assistant rejected the event: HTTP %d\n", resp.StatusCode)
		return
	}
	fmt.Printf("Home Assistant accepted %s (test=%t, id=%d).\n", incoming.Type, incoming.Test, incoming.ID)
}

func syncInterval(key string, minimum, fallback int) time.Duration {
	raw := strings.TrimSpace(os.Getenv("HOLYARRS_PLUGIN_SETTING_" + key))
	if raw == "" {
		return time.Duration(fallback) * time.Second
	}
	seconds, err := strconv.Atoi(raw)
	if err != nil || seconds < minimum || seconds > 86400 {
		fmt.Printf("%s must be a whole number from %d to 86400; using %d seconds.\n", key, minimum, fallback)
		seconds = fallback
	}
	return time.Duration(seconds) * time.Second
}

func main() {
	target := endpoint()
	token := strings.TrimSpace(os.Getenv("HOLYARRS_PLUGIN_SETTING_HOME_ASSISTANT_TOKEN"))
	live := os.Getenv("HOLYARRS_PLUGIN_SETTING_LIVE_EVENTS") == "true"
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = pluginProxy
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Transport: transport,
		Timeout:   8 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if calendar := strings.TrimSpace(os.Getenv("HOLYARRS_PLUGIN_SETTING_CALENDAR_ENTITY")); calendar != "" {
		if target == "" || token == "" {
			fmt.Println("Calendar sync needs the Home Assistant base URL and token.")
		} else {
			go calendarLoop(ctx, client, strings.TrimSuffix(target, "/api/events/holyarrs_event"), token, calendar, syncInterval("CALENDAR_SYNC_SECONDS", 60, 300))
		}
	}
	if os.Getenv("HOLYARRS_PLUGIN_SETTING_SENSOR_SNAPSHOTS") == "true" {
		if target == "" || token == "" {
			fmt.Println("Sensor snapshots need a valid Home Assistant base URL and token.")
		} else {
			go snapshots(ctx, client, strings.TrimSuffix(target, "/api/events/holyarrs_event"), token, syncInterval("SENSOR_SYNC_SECONDS", 15, 60))
		}
	}
	fmt.Printf("Ready. Live forwarding enabled: %t.\n", live)
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	for scanner.Scan() {
		var incoming event
		if json.Unmarshal(scanner.Bytes(), &incoming) != nil {
			fmt.Println("Could not decode a HolyArrs event. No payload was forwarded.")
			continue
		}
		switch incoming.Type {
		case "library.import", "download.failed", "system.health":
		default:
			continue
		}
		incoming.Test = incoming.Test || incoming.Payload.Test
		if !incoming.Test {
			fmt.Printf("Received HolyArrs live event %s (id=%d).\n", incoming.Type, incoming.ID)
		}
		if !live && !incoming.Test {
			fmt.Println("Skipped live event because live forwarding is disabled.")
			continue
		}
		if target == "" || token == "" {
			fmt.Println("Set the Home Assistant base URL and access token in plugin settings.")
			continue
		}
		send(client, target, token, incoming)
	}
	if scanner.Err() != nil {
		fmt.Println("HolyArrs event input stopped with a read error.")
	}
}
