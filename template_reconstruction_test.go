package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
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

func TestTemplateODMRejectsChangedSourceBeforeRewritingReports(t *testing.T) {
	for _, change := range []string{"replaced", "edited in place"} {
		t.Run(change, func(t *testing.T) {
			ctx := context.Background()
			cfg := exampleTemplatePhotoProject(t)
			inventory, err := inspectWorkflowPhotos(ctx, "rgb", cfg.ImageDir)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := prepareTemplateODM(ctx, cfg, inventory.images, ""); err != nil {
				t.Fatal(err)
			}
			if _, err := prepareTemplateODM(ctx, cfg, inventory.images, ""); err != nil {
				t.Fatalf("unchanged photos should resume: %v", err)
			}
			for _, name := range []string{"image-inventory.json", "image-filenames.csv"} {
				if err := os.WriteFile(filepath.Join(cfg.ProjectDir, name), []byte("previous report"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			original := filepath.Join(cfg.ImageDir, "b.jpg")
			info, err := os.Stat(original)
			if err != nil {
				t.Fatal(err)
			}
			changed := original
			if change == "replaced" {
				changed = filepath.Join(cfg.ImageDir, "replacement.tmp")
			}
			if err := os.WriteFile(changed, []byte("replacement!!!"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(changed, info.ModTime(), info.ModTime()); err != nil {
				t.Fatal(err)
			}
			if changed != original {
				if err := os.Rename(changed, original); err != nil {
					t.Fatal(err)
				}
			}
			updated, err := os.Stat(original)
			if err != nil || updated.Size() != info.Size() || !updated.ModTime().Equal(info.ModTime()) {
				t.Fatalf("fixture must keep size and modification time: %+v, %v", updated, err)
			}
			artifacts, err := runTemplateWorkflow(ctx, job{Directory: cfg.ProjectDir, Config: jobConfig{
				ReconstructionConfig: cfg, Template: &workflowOptions{Kind: "rgb", Input: "photos"},
			}}, io.Discard)
			if len(artifacts) != 0 || err == nil || !strings.Contains(err.Error(), "source photos changed") {
				t.Fatalf("changed source photo should stop the retry before publishing reports: %v, %v", artifacts, err)
			}
			for _, name := range []string{"image-inventory.json", "image-filenames.csv"} {
				body, err := os.ReadFile(filepath.Join(cfg.ProjectDir, name))
				if err != nil || string(body) != "previous report" {
					t.Fatalf("%s changed: %q, %v", name, body, err)
				}
			}
		})
	}
}

func TestTemplateODMLegacyCacheRequiresNewJob(t *testing.T) {
	ctx := context.Background()
	cfg := exampleTemplatePhotoProject(t)
	inventory, err := inspectWorkflowPhotos(ctx, "rgb", cfg.ImageDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(cfg.ProjectDir, "odm"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := writeTemplateODMManifest(ctx, cfg.ProjectDir, inventory.images); err != nil {
		t.Fatal(err)
	}
	if _, err := prepareTemplateODM(ctx, cfg, inventory.images, ""); err == nil || !strings.Contains(err.Error(), "predates photo verification") {
		t.Fatalf("cannot associate today's source photos with a legacy ODM cache: %v", err)
	}
}

func exampleTemplatePhotoProject(t *testing.T) ReconstructionConfig {
	t.Helper()
	root, project := t.TempDir(), t.TempDir()
	modified := time.Date(2024, 6, 14, 8, 0, 0, 0, time.UTC)
	for _, name := range []string{"a.jpg", "b.jpg", "c.jpg"} {
		path := filepath.Join(root, name)
		if err := os.WriteFile(path, []byte("original photo"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, modified, modified); err != nil {
			t.Fatal(err)
		}
	}
	return ReconstructionConfig{Workflow: "aerial", ImageDir: root, ProjectDir: project}
}
