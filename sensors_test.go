package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
)

type snapshotTransport func(*http.Request) (*http.Response, error)

func (transport snapshotTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return transport(req)
}

func TestAlbumsSnapshot(t *testing.T) {
	for _, test := range []struct {
		name        string
		artist      string
		albumReply  int
		wantAlbums  int
		wantMissing int
		wantCalls   int
	}{
		{"no current artists", "", http.StatusOK, 0, 0, 0},
		{"one missing album", `,{"kind":"artist","id":86}`, http.StatusOK, 2, 1, 1},
		{"album request failed", `,{"kind":"artist","id":86}`, http.StatusForbidden, -1, -1, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			albumCalls := 0
			client := &http.Client{Transport: snapshotTransport(func(r *http.Request) (*http.Response, error) {
				var body string
				status := http.StatusOK
				switch r.URL.Path {
				case "/api/v1/titles":
					if r.URL.RawQuery != "brief" {
						t.Fatalf("titles query = %q; want brief", r.URL.RawQuery)
					}
					body = fmt.Sprintf(`{"titles":[{"kind":"movie","id":1}%s]}`, test.artist)
				case "/api/v1/titles/86/albums":
					albumCalls++
					status = test.albumReply
					body = `{"albums":[
						{"type":"album","included":true,"missing":18},
						{"type":"album","included":true,"missing":0,"state":"missing"},
						{"type":"album","included":false,"missing":4},
						{"type":"single","included":true,"missing":1}
					]}`
				default:
					t.Fatalf("unexpected request: %s", r.URL.Path)
				}
				return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
			})}

			counts, err := fetchSnapshot(context.Background(), client, "http://holyarrs.test", "test-token", titleSnapshotPath)
			want := []int{1 + test.wantCalls, 1, 0, test.wantAlbums, test.wantMissing}
			if err != nil || !slices.Equal(counts, want) {
				t.Fatalf("snapshot = %v, %v; want %v", counts, err, want)
			}
			if albumCalls != test.wantCalls {
				t.Fatalf("album requests = %d; want %d", albumCalls, test.wantCalls)
			}
		})
	}
}

// A realistic full title list can exceed the 16 MiB response cap while the
// lightweight response retains the fields used by every library sensor.
func TestLargeLibraryBriefSnapshot(t *testing.T) {
	const titles = 50000
	var brief strings.Builder
	brief.WriteString(`{"titles":[`)
	for i := 1; i <= titles; i++ {
		if i > 1 {
			brief.WriteByte(',')
		}
		kind := "movie"
		if i%2 == 0 {
			kind = "show"
		}
		fmt.Fprintf(&brief, `{"kind":%q,"id":%d}`, kind, i)
	}
	brief.WriteString(`]}`)
	compact := brief.String()
	full := strings.ReplaceAll(compact, `"id":`, `"description":"`+strings.Repeat("x", 400)+`","id":`)
	if len(full) <= 16<<20 || len(compact) >= 16<<20 {
		t.Fatal("fixture does not exercise the response cap")
	}
	calls := 0
	client := &http.Client{Transport: snapshotTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Path != "/api/v1/titles" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		body := full
		if r.URL.RawQuery == "brief" {
			body = compact
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	counts, err := fetchSnapshot(context.Background(), client, "http://holyarrs.test", "test-token", sensorEndpoints[0].path)
	want := []int{titles, titles / 2, titles / 2, 0, 0}
	if err != nil || !slices.Equal(counts, want) || calls != 1 {
		t.Fatalf("snapshot = %v, %v; calls = %d; want %v, nil, 1", counts, err, calls, want)
	}
}

func TestBriefTitlesFailure(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusInternalServerError} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			calls := 0
			client := &http.Client{Transport: snapshotTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.URL.Path != "/api/v1/titles" || r.URL.RawQuery != "brief" {
					t.Fatalf("unexpected request: %s", r.URL)
				}
				return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
			})}
			counts, err := fetchSnapshot(context.Background(), client, "http://holyarrs.test", "test-token", titleSnapshotPath)
			if err == nil || counts != nil || calls != 1 {
				t.Fatalf("counts = %v, error = %v, calls = %d; want nil, error, 1", counts, err, calls)
			}
		})
	}
}
