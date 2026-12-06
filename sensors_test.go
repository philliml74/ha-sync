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

			counts, err := fetchSnapshot(context.Background(), client, "http://holyarrs.test", "test-token", "titles")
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
