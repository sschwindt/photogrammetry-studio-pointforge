package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestDebianPackageInstallPaths(t *testing.T) {
	dir := t.TempDir()
	if err := packageLinux(dir, "arm64", "0.2.0", []byte("binary"), []byte("license"), []byte("readme")); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "Pointforge-linux-arm64.deb"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(data, []byte("!<arch>\n")) {
		t.Fatal("invalid ar archive signature")
	}
	archive := bytes.NewReader(data[8:])
	readAr := func(name string) []byte {
		t.Helper()
		var header [60]byte
		if _, err := io.ReadFull(archive, header[:]); err != nil {
			t.Fatal(err)
		}
		if got := strings.TrimSpace(string(header[:16])); got != name {
			t.Fatalf("member = %q, want %q", got, name)
		}
		size, err := strconv.Atoi(strings.TrimSpace(string(header[48:58])))
		if err != nil || size > archive.Len() || size < 0 {
			t.Fatalf("invalid member size for %s", name)
		}
		member := make([]byte, size)
		if _, err := io.ReadFull(archive, member); err != nil {
			t.Fatal(err)
		}
		if size%2 != 0 {
			if pad, _ := archive.ReadByte(); pad != '\n' {
				t.Fatal("missing ar padding")
			}
		}
		return member
	}
	tarReader := func(data []byte) *tar.Reader {
		t.Helper()
		gz, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = gz.Close() })
		return tar.NewReader(gz)
	}
	if got := string(readAr("debian-binary")); got != "2.0\n" {
		t.Fatalf("Debian archive version = %q", got)
	}
	control := tarReader(readAr("control.tar.gz"))
	header, err := control.Next()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(control)
	if err != nil {
		t.Fatal(err)
	}
	if header.Name != "./control" || !bytes.Contains(raw, []byte("Architecture: arm64\n")) {
		t.Fatalf("invalid Debian control file %q", header.Name)
	}
	files := tarReader(readAr("data.tar.gz"))
	for _, path := range []struct {
		name string
		mode int64
		kind byte
	}{
		{"./usr/bin/pointforge", 0755, tar.TypeReg},
		{"./usr/share/applications/pointforge.desktop", 0644, tar.TypeReg},
		{"./usr/share/doc/pointforge/", 0755, tar.TypeDir},
	} {
		for {
			entry, err := files.Next()
			if err != nil {
				t.Fatalf("find %s: %v", path.name, err)
			}
			if entry.Name == path.name {
				if entry.Mode != path.mode || entry.Typeflag != path.kind {
					t.Fatalf("invalid Debian install mode or entry type for %s", path.name)
				}
				break
			}
		}
	}
}

func TestMacBundleExecutable(t *testing.T) {
	dir := t.TempDir()
	if err := packageMac(dir, "arm64", "0.2.0", []byte("binary"), []byte("license"), []byte("readme")); err != nil {
		t.Fatal(err)
	}
	archive, err := zip.OpenReader(filepath.Join(dir, "Pointforge-macos-arm64.zip"))
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	info, err := archive.Open("Pointforge.app/Contents/Info.plist")
	if err != nil {
		t.Fatal(err)
	}
	defer info.Close()
	raw, err := io.ReadAll(info)
	if err != nil || !bytes.Contains(raw, []byte("<key>CFBundleExecutable</key><string>pointforge</string>")) {
		t.Fatalf("application executable is missing from Info.plist: %v", err)
	}
	for _, entry := range archive.File {
		if entry.Name == "Pointforge.app/Contents/MacOS/pointforge" && entry.Mode().Perm() == 0755 {
			return
		}
	}
	t.Fatal("the macOS application has no executable launch entry")
}
