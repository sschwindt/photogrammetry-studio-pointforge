package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestTemplateODMManifestPreservesRelativeNames(t *testing.T) {
	dir := t.TempDir()
	files := []templateInputImage{
		{Relative: "flight one/IMG_1.JPG", Name: "IMG_1.JPG"},
		{Relative: filepath.Join("flight's second", "IMG_2.JPG"), Name: "IMG_2.JPG"},
	}
	path, err := writeTemplateODMManifest(context.Background(), dir, files)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Split(string(payload), "\x00"); !slices.Equal(got, []string{
		"flight one/IMG_1.JPG", "IMG_1.JPG", "flight's second/IMG_2.JPG", "IMG_2.JPG", "",
	}) {
		t.Fatalf("unexpected container manifest: %q", got)
	}
	if _, err := writeTemplateODMManifest(context.Background(), dir, files); err != nil {
		t.Fatalf("identical inventory should be resumable: %v", err)
	}
	files[0].Name = "another.JPG"
	if _, err := writeTemplateODMManifest(context.Background(), dir, files); err == nil {
		t.Fatal("job must not silently reuse a different photo inventory")
	}
}

func TestTemplateODMRemapsReferences(t *testing.T) {
	dir := t.TempDir()
	cfg := ReconstructionConfig{
		ProjectDir: dir, GeoFile: filepath.Join(dir, "geo.txt"), GCPFile: filepath.Join(dir, "gcp.txt"),
	}
	if err := os.WriteFile(cfg.GeoFile, []byte("\uFEFFEPSG:4326\n# Original camera names\nflight-a/PHOTO_MS_G.TIF 8.7 48.8 208\nunique.JPG 8.8 48.7\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg.GCPFile, []byte("EPSG:25832\n550000 5400000 250 780 1154 flight-b\\PHOTO_MS_G.TIF target-1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	files := []templateInputImage{
		{Relative: "flight-a/PHOTO_MS_G.TIF", Name: "first_MS_G.tif"},
		{Relative: "flight-b/PHOTO_MS_G.TIF", Name: "second_MS_G.tif"},
		{Relative: "flight-b/unique.JPG", Name: "unique.JPG"},
	}
	mapped, err := remapTemplateODMControls(context.Background(), cfg, files)
	if err != nil {
		t.Fatal(err)
	}
	for output, expected := range map[string]string{
		mapped.GeoFile: "EPSG:4326\nfirst_MS_G.tif 8.7 48.8 208\nunique.JPG 8.8 48.7\n",
		mapped.GCPFile: "EPSG:25832\n550000 5400000 250 780 1154 second_MS_G.tif target-1\n",
	} {
		body, err := os.ReadFile(output)
		if err != nil || string(body) != expected {
			t.Errorf("reference copy = %q, %v; want %q", body, err, expected)
		}
	}
	if _, err := newTemplatePhotoNames(files).resolve("PHOTO_MS_G.TIF"); err == nil {
		t.Fatal("duplicate basenames must require a directory qualifier")
	}
}

func TestTemplateODMManifestRejectsInvalidMappings(t *testing.T) {
	for _, files := range [][]templateInputImage{
		{{Relative: filepath.Join("..", "IMG.JPG"), Name: "IMG.JPG"}},
		{{Relative: "IMG.JPG", Name: filepath.Join("folder", "IMG.JPG")}},
		{{Relative: "one.jpg", Name: "One.jpg"}, {Relative: "two.jpg", Name: "one.JPG"}},
	} {
		if _, err := writeTemplateODMManifest(context.Background(), t.TempDir(), files); err == nil {
			t.Errorf("expected invalid mapping to fail: %v", files)
		}
	}
}

func TestTemplateODMUsesStagedImagesAndCalibration(t *testing.T) {
	source := t.TempDir()
	project := t.TempDir()
	manifest := filepath.Join(project, "inputs.list")
	cfg := ReconstructionConfig{
		ImageDir: source, Quality: "high", Orthophoto: true, ODMImage: "opendronemap/odm:3.6.2",
	}
	input := &templateODMInput{manifest: manifest, imageCount: 12, radiometric: "camera+sun"}
	args, err := odmArgumentsForInput(cfg, "test-odm", project, input)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		odmBind(source, "/pointforge-input", true), odmBind(manifest, "/pointforge-inputs.list", true),
		"type=tmpfs,target=/datasets/project/images,tmpfs-mode=1777", "--entrypoint",
		"camera+sun", "--primary-band", "--feature-quality", "--pc-quality",
	} {
		if !slices.Contains(args, want) {
			t.Errorf("missing argument %q", want)
		}
	}
	if slices.Contains(args, odmBind(source, "/datasets/project/images", true)) ||
		slices.Contains(args, "--skip-orthophoto") || slices.Contains(args, "--dsm") {
		t.Fatal("template must use filtered staging and produce the requested orthophoto without a separate DSM")
	}
}

func TestTemplateODMRequiresCRSWhenReferenceSupplied(t *testing.T) {
	root := t.TempDir()
	output := filepath.Join(root, "odm_georeferencing", "odm_georeferenced_model.laz")
	if err := os.MkdirAll(filepath.Dir(output), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(output, []byte("example point cloud"), 0600); err != nil {
		t.Fatal(err)
	}
	artifacts, err := odmArtifactsForInput(root, ReconstructionConfig{}, true)
	if err != nil || len(artifacts) != 1 || artifacts[0].Name != "Local-coordinate point cloud" {
		t.Fatalf("local template artifacts = %v, %v", artifacts, err)
	}
	if _, err := odmArtifactsForInput(root, ReconstructionConfig{GCPFile: "control.txt"}, true); err == nil {
		t.Fatal("missing CRS was silently accepted despite supplied ground control")
	}
}
