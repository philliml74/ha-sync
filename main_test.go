package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// Exercise the actual main entry point in a subprocess with synthetic settings
// and no HolyArrs token or target, so no network requests are possible.
func TestSensorStartupLog(t *testing.T) {
	if os.Getenv("HA_SYNC_TEST_STARTUP") == "1" {
		main()
		return
	}
	const warning = "Sensor snapshots need a valid Home Assistant base URL and token."
	for _, test := range []struct {
		name, enabled, url, token string
		wantWarning               bool
	}{
		{"disabled", "false", "", "", false},
		{"enabled without URL", "true", "", "fake-token", true},
		{"enabled without scheme", "true", "ha.lan:8123", "fake-token", true},
		{"enabled without token", "true", "http://ha.lan:8123", "", true},
		{"enabled with valid settings", "true", "https://ha.lan", "fake-token", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^TestSensorStartupLog$")
			cmd.Env = []string{
				"HA_SYNC_TEST_STARTUP=1",
				"HOLYARRS_PLUGIN_SETTING_SENSOR_SNAPSHOTS=" + test.enabled,
				"HOLYARRS_PLUGIN_SETTING_HOME_ASSISTANT_URL=" + test.url,
				"HOLYARRS_PLUGIN_SETTING_HOME_ASSISTANT_TOKEN=" + test.token,
			}
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("startup failed: %v; output %s", err, out)
			}
			if strings.Contains(string(out), warning) != test.wantWarning {
				t.Fatalf("warning present = %t; want %t; output %s", strings.Contains(string(out), warning), test.wantWarning, out)
			}
			if !strings.Contains(string(out), "Ready. Live forwarding enabled: false.") {
				t.Fatalf("startup readiness missing: %s", out)
			}
			if strings.Contains(string(out), "fake-token") {
				t.Fatal("startup printed the token")
			}
		})
	}
}
