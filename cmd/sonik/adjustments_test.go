package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Irithell/sonik/internal/config"
)

func TestRunUpdateCheck(t *testing.T) {
	setBuildUpdateVars(t, "", "")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"tag_name":"v0.5.0"}`)
	}))
	defer srv.Close()
	prevURL, prevVersion := latestReleaseURL, version
	t.Cleanup(func() { latestReleaseURL, version = prevURL, prevVersion })
	latestReleaseURL = srv.URL

	cases := []struct {
		current   string
		available bool
		reason    string
	}{
		{"v0.4.0", true, ""},
		{"v0.5.0", false, "up_to_date"},
		{"dev", false, "dev_build"},
	}
	for _, tc := range cases {
		version = tc.current
		var err error
		out := captureStdout(t, func() { cfg := config.Default(); err = runUpdateCLI(&cfg, []string{"--check"}) })
		if err != nil {
			t.Fatalf("%s: unexpected error %v", tc.current, err)
		}
		var resp struct {
			OK   bool           `json:"ok"`
			Data map[string]any `json:"data"`
		}
		if err := json.Unmarshal([]byte(out), &resp); err != nil {
			t.Fatalf("%s: bad JSON %q: %v", tc.current, out, err)
		}
		reason, _ := resp.Data["reason"].(string)
		if !resp.OK || resp.Data["update_available"] != tc.available || reason != tc.reason || resp.Data["latest_version"] != "v0.5.0" {
			t.Fatalf("%s: unexpected response %s", tc.current, out)
		}
	}
}

func TestReleaseStatusMessage(t *testing.T) {
	reset := time.Date(2026, 12, 13, 18, 42, 0, 0, time.Local)
	cases := []struct {
		status  int
		headers map[string]string
		want    string
	}{
		{403, map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": fmt.Sprint(reset.Unix())}, "rate limit exceeded; try again after 18:42 " + reset.Format("MST")},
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

func TestHoistLeadingFlags(t *testing.T) {
	cases := []struct{ in, want []string }{
		{[]string{"list"}, []string{"list"}},
		{[]string{"--pretty", "list"}, []string{"list", "--pretty"}},
		{[]string{"--store", "a.json", "--pretty", "analyze", "--top-k", "3", "x.ogg"}, []string{"analyze", "--store", "a.json", "--pretty", "--top-k", "3", "x.ogg"}},
		{[]string{"--store=a.json", "list", "--pretty"}, []string{"list", "--store=a.json", "--pretty"}},
		{[]string{"--pretty"}, []string{"--pretty"}},
		{[]string{"--bogus", "list"}, []string{"--bogus", "list"}},
		{[]string{"-h"}, []string{"-h"}},
		{[]string{"--version"}, []string{"--version"}},
		{[]string{"-", "x"}, []string{"-", "x"}},
	}
	for _, tc := range cases {
		if got := hoistLeadingFlags(tc.in); !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("%v: expected %v, got %v", tc.in, tc.want, got)
		}
	}
}
