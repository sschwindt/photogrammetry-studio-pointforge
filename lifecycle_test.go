package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestQuitPreservesQueuedWork(t *testing.T) {
	app, err := newApp(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	stopped := false
	const host = "127.0.0.1:8784"
	const token = "test-owner-token"
	routes := app.routes(host, token, http.NotFoundHandler(), func() { stopped = true })
	sendQuit := func(origin string) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(http.MethodPost, "http://"+host+"/api/quit", strings.NewReader("{}"))
		request.Header.Set("X-Pointforge", "1")
		request.Header.Set("Origin", origin)
		request.Header.Set("Authorization", "Bearer "+token)
		response := httptest.NewRecorder()
		routes.ServeHTTP(response, request)
		return response
	}
	app.jobs["example"] = job{ID: "example", Status: "queued"}
	if result := sendQuit("http://" + host); result.Code != http.StatusConflict || stopped {
		t.Fatalf("queued work must block quit: %d %s", result.Code, result.Body)
	}
	app.jobs["example"] = job{ID: "example", Status: "succeeded"}
	if result := sendQuit("https://example.com"); result.Code != http.StatusForbidden || stopped {
		t.Fatalf("nonlocal origin must be rejected: %d %s", result.Code, result.Body)
	}
	if result := sendQuit("http://" + host); result.Code != http.StatusOK || !stopped || !app.stopping {
		t.Fatalf("idle app should quit: %d %s", result.Code, result.Body)
	}
}

func TestLocalAPIRequiresOwnerToken(t *testing.T) {
	app, err := newApp(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const host = "127.0.0.1:8784"
	const token = "a-test-owner-token"
	stopped := false
	ui := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	routes := app.routes(host, token, ui, func() { stopped = true })
	tests := []struct {
		name, method, path, bearer, origin, fetchSite, requestHost string
		want                                                       int
	}{
		{name: "unauthenticated browser handoff", method: "GET", path: "/", fetchSite: "cross-site", want: http.StatusOK},
		{name: "unauthenticated local jobs", method: "GET", path: "/api/jobs", want: http.StatusUnauthorized},
		{name: "unauthenticated local artifact", method: "GET", path: "/api/jobs/example/artifacts/0", want: http.StatusUnauthorized},
		{name: "unauthenticated local execution settings", method: "POST", path: "/api/status", origin: "http://" + host, want: http.StatusUnauthorized},
		{name: "unauthenticated local quit", method: "POST", path: "/api/quit", origin: "http://" + host, want: http.StatusUnauthorized},
		{name: "wrong token", method: "GET", path: "/api/jobs", bearer: "not-the-owner", want: http.StatusUnauthorized},
		{name: "owner jobs", method: "GET", path: "/api/jobs", bearer: token, want: http.StatusOK},
		{name: "forged origin with bearer", method: "GET", path: "/api/jobs", bearer: token, origin: "https://example.com", want: http.StatusForbidden},
		{name: "cross-site with bearer", method: "GET", path: "/api/jobs", bearer: token, fetchSite: "cross-site", want: http.StatusForbidden},
		{name: "forged host with bearer", method: "GET", path: "/api/jobs", bearer: token, requestHost: "other.example:8784", want: http.StatusForbidden},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(test.method, "http://"+host+test.path, nil)
			if test.bearer != "" {
				request.Header.Set("Authorization", "Bearer "+test.bearer)
			}
			if test.origin != "" {
				request.Header.Set("Origin", test.origin)
			}
			if test.fetchSite != "" {
				request.Header.Set("Sec-Fetch-Site", test.fetchSite)
			}
			if test.requestHost != "" {
				request.Host = test.requestHost
			}
			if test.method == http.MethodPost {
				request.Header.Set("X-Pointforge", "1")
			}
			response := httptest.NewRecorder()
			routes.ServeHTTP(response, request)
			if response.Code != test.want {
				t.Fatalf("got %d, want %d: %s", response.Code, test.want, response.Body)
			}
		})
	}
	if stopped || app.stopping {
		t.Fatal("an unauthorized request stopped the app")
	}
}
