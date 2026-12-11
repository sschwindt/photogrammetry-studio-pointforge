package main

import (
	"os"
	"path/filepath"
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
