package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestReleaseStatusMessage(t *testing.T) {
	reset := time.Date(2026, 12, 13, 18, 42, 0, 0, time.Local)
	cases := []struct {
		status  int
		headers map[string]string
		want    string
	}{
		{403, map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": fmt.Sprint(reset.Unix())}, "rate limit exceeded; try again after 18:42"},
		{429, map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": fmt.Sprint(reset.Unix())}, "try again after 18:42"},
		{403, map[string]string{"X-RateLimit-Remaining": "12"}, "release API returned status 403"},
		{403, nil, "release API returned status 403"},
		{500, map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": "1"}, "release API returned status 500"},
	}
	for _, tc := range cases {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			for k, v := range tc.headers {
				w.Header().Set(k, v)
			}
			w.WriteHeader(tc.status)
		}))
		_, err := fetchLatestRelease(srv.Client(), srv.URL)
		srv.Close()
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("status %d %v: expected %q, got %v", tc.status, tc.headers, tc.want, err)
		}
	}
}
