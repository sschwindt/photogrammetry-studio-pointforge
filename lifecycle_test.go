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
	routes := app.routes(host, http.NotFoundHandler(), func() { stopped = true })
	sendQuit := func(origin string) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(http.MethodPost, "http://"+host+"/api/quit", strings.NewReader("{}"))
		request.Header.Set("X-Pointforge", "1")
		request.Header.Set("Origin", origin)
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
