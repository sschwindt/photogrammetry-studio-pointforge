package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestWorkspaceLockExcludesSecondOwner(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".pointforge.lock")
	first, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := os.OpenFile(path, os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if owned, err := tryWorkspaceLock(first); err != nil || !owned {
		t.Fatalf("first process lock = %v, %v", owned, err)
	}
	if owned, err := tryWorkspaceLock(second); err != nil || owned {
		t.Fatalf("second process lock = %v, %v", owned, err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if owned, err := tryWorkspaceLock(second); err != nil || !owned {
		t.Fatalf("second process lock after close = %v, %v", owned, err)
	}
}

func TestDesktopIdentityDoesNotSendLaunchToken(t *testing.T) {
	instance, err := newDesktopInstance("")
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+desktopIdentityPath, func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.String(), instance.Token) || r.Header.Get("Authorization") != "" {
			t.Error("instance verification sent the launch token")
		}
		instance.serveIdentity(w, r)
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	instance.Host = strings.TrimPrefix(server.URL, "http://")
	if !instance.valid() {
		t.Fatal("generated instance is invalid")
	}
	if err := instance.verify(); err != nil {
		t.Fatal(err)
	}
	wrongInstance, err := newDesktopInstance(instance.Host)
	if err != nil {
		t.Fatal(err)
	}
	if err := wrongInstance.verify(); err == nil {
		t.Fatal("verified a server with a different token")
	}
	request := httptest.NewRequest(http.MethodGet, desktopIdentityPath, nil)
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)
	if response.Code != http.StatusNotFound || strings.Contains(response.Body.String(), instance.Token) {
		t.Fatalf("identity route exposed credentials: %d", response.Code)
	}
}

func TestDesktopLaunchFilesAreOutsideWorkspace(t *testing.T) {
	config := t.TempDir()
	switch runtime.GOOS {
	case "windows":
		t.Setenv("AppData", config)
	case "darwin":
		t.Setenv("HOME", config)
	default:
		t.Setenv("XDG_CONFIG_HOME", config)
	}
	workspace := t.TempDir()
	record, handoff, err := desktopSessionPaths(workspace)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(record, config+string(filepath.Separator)) || filepath.Dir(record) != filepath.Dir(handoff) {
		t.Fatal("runtime credentials must be stored in the user's private configuration")
	}
	if sameRecord, sameHandoff, err := desktopSessionPaths(workspace); err != nil || record != sameRecord || handoff != sameHandoff {
		t.Fatal("an instance relaunch must reuse the private paths for its workspace")
	}
	instance, err := newDesktopInstance("127.0.0.1:8784")
	if err != nil {
		t.Fatal(err)
	}
	if err := instance.writeBrowserHandoff(handoff); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(handoff)
	if err != nil || !strings.Contains(string(data), instance.launchURL()) {
		t.Fatalf("private launch link was not created: %v", err)
	}
	if runtime.GOOS != "windows" {
		for _, path := range []string{filepath.Dir(handoff), handoff} {
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if info.Mode().Perm()&0077 != 0 {
				t.Fatalf("private path %s has permissions %s", path, info.Mode())
			}
		}
	}
}
