package main

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInspectMultispectralCaptureGroups(t *testing.T) {
	root := t.TempDir()
	put := func(dir, file, label string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(root, dir), 0700); err != nil {
			t.Fatal(err)
		}
		var data []byte
		if strings.EqualFold(filepath.Ext(file), ".tiff") || strings.EqualFold(filepath.Ext(file), ".tif") {
			data = exampleSpectralTIFF(label)
		}
		if err := os.WriteFile(filepath.Join(root, dir, file), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	labels := map[string]string{"G": "Green", "R": "Red", "RE": "Red Edge", "NIR": "NIR"}
	for _, directory := range []string{"flight a", "flight b", "incomplete", "ambiguous", "bad-label", "no-xmp", "inconsistent"} {
		for _, band := range multispectralBands {
			if directory != "incomplete" || band != "RE" {
				label := labels[band]
				if band == "G" {
					switch directory {
					case "bad-label":
						label = "Red"
					case "no-xmp":
						label = ""
					case "inconsistent":
						label = "G"
					}
				}
				put(directory, "CAP_MS_"+band+".TIFF", label)
			}
		}
	}
	put("ambiguous", "CAP_MS_G.tif", "Green")
	put("flight b", "CAP.jpg", "")
	got, err := inspectWorkflowPhotos(context.Background(), "multispectral", root)
	if err != nil {
		t.Fatal(err)
	}
	if got.CaptureCount != 2 || got.PhotoCount != 8 || got.SkippedCount != 5 || got.IgnoredFiles != 1 || got.RenamedFiles != 8 {
		t.Fatalf("unexpected capture inventory: %+v", got)
	}
	for _, warning := range []string{"expected G", "missing embedded TIFF XMP", `other captures use "Green"`} {
		if !strings.Contains(strings.Join(got.Warnings, "\n"), warning) {
			t.Errorf("missing warning %q in %v", warning, got.Warnings)
		}
	}
	for i := 0; i < len(got.images); i += 4 {
		prefix := strings.TrimSuffix(got.images[i].Name, "_MS_G.tif")
		for j, band := range multispectralBands {
			if want := prefix + "_MS_" + band + ".tif"; got.images[i+j].Name != want {
				t.Fatalf("band %s name = %s, want %s", band, got.images[i+j].Name, want)
			}
		}
	}
	if got.images[0].Name == got.images[4].Name || !strings.Contains(got.images[0].Relative, "/") {
		t.Fatalf("duplicate flight filenames should be staged separately: %v", got.images)
	}
}

func TestInspectRGBUsesEarliestEXIFTimestamp(t *testing.T) {
	dir := t.TempDir()
	writeExample := func(name, timestamp string) {
		t.Helper()
		tiff := make([]byte, 46)
		copy(tiff, "II")
		order := binary.LittleEndian
		order.PutUint16(tiff[2:], 42)
		order.PutUint32(tiff[4:], 8)
		order.PutUint16(tiff[8:], 1)
		order.PutUint16(tiff[10:], 0x9003)
		order.PutUint16(tiff[12:], 2)
		order.PutUint32(tiff[14:], 20)
		order.PutUint32(tiff[18:], 26)
		copy(tiff[26:], timestamp)
		data := append([]byte{0xff, 0xd8, 0xff, 0xe1, 0, byte(2 + 6 + len(tiff))}, []byte("Exif\x00\x00")...)
		data = append(data, tiff...)
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeExample("a.JPG", "2024:06:14 10:11:12")
	writeExample("b.jpeg", "2024:06:14 09:11:12")
	writeExample("ignored.tif", "2000:06:14 09:11:12")
	inventory, err := inspectWorkflowPhotos(context.Background(), "rgb", dir)
	if err != nil {
		t.Fatal(err)
	}
	if inventory.CaptureStamp != "20240614_091112" || inventory.PhotoCount != 2 || inventory.IgnoredFiles != 1 {
		t.Fatalf("RGB inventory = %+v", inventory)
	}
}

func TestCloudTemplateCreatesJobWithoutImages(t *testing.T) {
	workspace := t.TempDir()
	source := filepath.Join(workspace, "capture.laz")
	if err := os.WriteFile(source, nil, 0600); err != nil {
		t.Fatal(err)
	}
	app, err := newApp(filepath.Join(workspace, "app"))
	if err != nil {
		t.Fatal(err)
	}
	minimum := 2.0
	record, err := app.create(jobConfig{Template: &workflowOptions{
		Kind: "rgb", Input: "pointCloud", CloudPath: source, MinConfidence: &minimum,
	}})
	if err != nil {
		t.Fatal(err)
	}
	if record.Status != "queued" || record.Name != "RGB_EXPORT" || record.Config.ImageDir != "" ||
		record.Config.Template.ConfidenceDimension != "Confidence" {
		t.Fatalf("cloud template record: %+v", record)
	}
}
