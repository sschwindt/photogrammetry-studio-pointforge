// Command release cross-compiles Pointforge and packages it for Linux and macOS.
package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

const desktopEntry = `[Desktop Entry]
Type=Application
Name=Pointforge
Comment=Reconstruct point clouds from photographs
Exec=/usr/bin/pointforge
Icon=applications-graphics
Terminal=false
Categories=Science;Geoscience;ImageProcessing;
`

const infoPlist = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleDevelopmentRegion</key><string>en</string>
	<key>CFBundleDisplayName</key><string>Pointforge</string>
	<key>CFBundleExecutable</key><string>pointforge</string>
	<key>CFBundleIdentifier</key><string>org.pointforge.photogrammetry</string>
	<key>CFBundleInfoDictionaryVersion</key><string>6.0</string>
	<key>CFBundleName</key><string>Pointforge</string>
	<key>CFBundlePackageType</key><string>APPL</string>
	<key>CFBundleShortVersionString</key><string>%s</string>
	<key>CFBundleVersion</key><string>%s</string>
	<key>LSUIElement</key><true/>
</dict>
</plist>
`

type member struct {
	name string
	mode int64
	data []byte
}

func main() {
	out := flag.String("out", "bin", "output directory")
	version := flag.String("version", "0.4.0", "version in major.minor.patch format")
	flag.Parse()
	if err := release(*out, *version); err != nil {
		log.Fatal(err)
	}
}

func release(out, version string) error {
	if !regexp.MustCompile(`^[0-9]{1,4}\.[0-9]{1,2}\.[0-9]{1,2}$`).MatchString(version) {
		return fmt.Errorf("invalid release version %q, use major.minor.patch", version)
	}
	license, err := os.ReadFile("LICENSE")
	if err != nil {
		return fmt.Errorf("run release from the Pointforge source directory: %w", err)
	}
	readme, err := os.ReadFile("README.md")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(out, 0755); err != nil {
		return err
	}
	work, err := os.MkdirTemp("", "pointforge-release-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	for _, arch := range []string{"amd64", "arm64"} {
		linux, err := build(work, "linux", arch, version)
		if err != nil {
			return err
		}
		if err := packageLinux(out, arch, version, linux, license, readme); err != nil {
			return err
		}
		mac, err := build(work, "darwin", arch, version)
		if err != nil {
			return err
		}
		if err := packageMac(out, arch, version, mac, license, readme); err != nil {
			return err
		}
	}
	return nil
}

func build(work, goos, arch, version string) ([]byte, error) {
	goName := "go"
	if runtime.GOOS == "windows" {
		goName += ".exe"
	}
	goTool := filepath.Join(runtime.GOROOT(), "bin", goName)
	if _, err := os.Stat(goTool); err != nil {
		goTool = goName
	}
	binary := filepath.Join(work, goos+"-"+arch)
	cmd := exec.Command(goTool, "build", "-buildvcs=false", "-trimpath", "-ldflags=-s -w -X main.version="+version, "-o", binary, ".")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS="+goos, "GOARCH="+arch, "GOAMD64=v1", "GOARM64=v8.0")
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("build %s/%s: %w", goos, arch, err)
	}
	return os.ReadFile(binary)
}

func packageLinux(out, arch, version string, binary, license, readme []byte) error {
	stem := filepath.Join(out, "Pointforge-linux-"+arch)
	portable := []member{
		{"pointforge/", 0755, nil},
		{"pointforge/pointforge", 0755, binary},
		{"pointforge/README.md", 0644, readme},
		{"pointforge/LICENSE", 0644, license},
	}
	if err := writePackage(stem+".tar.gz", func(w io.Writer) error {
		return writeTarGz(w, portable)
	}); err != nil {
		return err
	}

	installed := []member{
		{"./", 0755, nil},
		{"./usr/", 0755, nil},
		{"./usr/bin/", 0755, nil},
		{"./usr/bin/pointforge", 0755, binary},
		{"./usr/share/", 0755, nil},
		{"./usr/share/applications/", 0755, nil},
		{"./usr/share/applications/pointforge.desktop", 0644, []byte(desktopEntry)},
		{"./usr/share/doc/", 0755, nil},
		{"./usr/share/doc/pointforge/", 0755, nil},
		{"./usr/share/doc/pointforge/README.md", 0644, readme},
		{"./usr/share/doc/pointforge/copyright", 0644, license},
	}
	control := fmt.Sprintf(`Package: pointforge
Version: %s
Architecture: %s
Maintainer: Pointforge contributors <pointforge@example.invalid>
Section: science
Priority: optional
Installed-Size: %d
Recommends: xdg-utils, zenity
Description: Local photogrammetry workstation
 Build point clouds and surface products from photographs through a local
 browser interface. OpenDroneMap and COLMAP are configured separately.
`, version, arch, (len(binary)+len(license)+len(readme)+len(desktopEntry)+1023)/1024)
	var controlTar, dataTar bytes.Buffer
	if err := writeTarGz(&controlTar, []member{{"./control", 0644, []byte(control)}}); err != nil {
		return err
	}
	if err := writeTarGz(&dataTar, installed); err != nil {
		return err
	}
	return writePackage(stem+".deb", func(w io.Writer) error {
		return writeDeb(w, controlTar.Bytes(), dataTar.Bytes())
	})
}

func packageMac(out, arch, version string, binary, license, readme []byte) error {
	const contents = "Pointforge.app/Contents/"
	members := []member{
		{contents + "Info.plist", 0644, fmt.Appendf(nil, infoPlist, version, version)},
		{contents + "MacOS/pointforge", 0755, binary},
		{contents + "Resources/README.md", 0644, readme},
		{contents + "Resources/LICENSE", 0644, license},
	}
	path := filepath.Join(out, "Pointforge-macos-"+arch+".zip")
	return writePackage(path, func(w io.Writer) error {
		return writeZip(w, members)
	})
}

func writeTarGz(out io.Writer, members []member) error {
	gz := gzip.NewWriter(out)
	tw := tar.NewWriter(gz)
	for _, item := range members {
		header := &tar.Header{
			Name: item.name, Mode: item.mode, Size: int64(len(item.data)),
			ModTime: time.Unix(0, 0), Format: tar.FormatUSTAR,
		}
		if strings.HasSuffix(item.name, "/") {
			header.Typeflag = tar.TypeDir
		}
		if err := tw.WriteHeader(header); err != nil {
			return err
		}
		if _, err := tw.Write(item.data); err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return gz.Close()
}

func writeDeb(out io.Writer, control, data []byte) error {
	if _, err := io.WriteString(out, "!<arch>\n"); err != nil {
		return err
	}
	for _, item := range []member{
		{"debian-binary", 0644, []byte("2.0\n")},
		{"control.tar.gz", 0644, control},
		{"data.tar.gz", 0644, data},
	} {
		if _, err := fmt.Fprintf(out, "%-16s%-12d%-6d%-6d%-8o%-10d`\n", item.name, 0, 0, 0, item.mode, len(item.data)); err != nil {
			return err
		}
		if _, err := out.Write(item.data); err != nil {
			return err
		}
		if len(item.data)%2 != 0 {
			if _, err := io.WriteString(out, "\n"); err != nil {
				return err
			}
		}
	}
	return nil
}

func writeZip(out io.Writer, members []member) error {
	writer := zip.NewWriter(out)
	for _, item := range members {
		header := &zip.FileHeader{
			Name: item.name, Method: zip.Deflate,
			Modified: time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC),
		}
		header.SetMode(os.FileMode(item.mode))
		entry, err := writer.CreateHeader(header)
		if err != nil {
			return err
		}
		if _, err := entry.Write(item.data); err != nil {
			return err
		}
	}
	return writer.Close()
}

func writePackage(path string, write func(io.Writer) error) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".pointforge-release-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = write(f)
	closeErr := f.Close()
	if err != nil {
		return fmt.Errorf("package %s: %w", path, err)
	}
	if closeErr != nil {
		return closeErr
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	fmt.Println(path)
	return nil
}
