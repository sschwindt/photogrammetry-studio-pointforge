package main

import (
	"bytes"
	"context"
	"image"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestRerunWithdrawsEngineArtifactsUntilTheyArePublished(t *testing.T) {
	root := t.TempDir()
	app, err := newApp(root)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "project")
	cloud := filepath.Join(dir, "odm", "cloud.laz")
	report := filepath.Join(dir, "measurements", "report.json")
	j := job{ID: "test", Status: "succeeded", Directory: dir, Config: jobConfig{
		ReconstructionConfig: ReconstructionConfig{Workflow: "aerial"},
	}, Artifacts: []jobArtifact{
		{ReconstructionArtifact: ReconstructionArtifact{Path: cloud}},
		{ReconstructionArtifact: ReconstructionArtifact{Path: report}},
	}}
	app.jobs[j.ID] = j
	_, release, err := app.acquirePublishedArtifacts(j.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.resume(j.ID, "odm_orthophoto"); err == nil {
		t.Fatal("resumed while a reader held an artifact")
	}
	release()
	queued, err := app.resume(j.ID, "odm_orthophoto")
	if err != nil {
		t.Fatal(err)
	}
	if len(queued.Artifacts) != 1 || queued.Artifacts[0].Path != report {
		t.Fatalf("queued artifacts = %+v, expected only the measurement report", queued.Artifacts)
	}
	reloaded, err := newApp(root)
	if err != nil {
		t.Fatal(err)
	}
	saved, _ := reloaded.lookup(j.ID)
	if !slices.Equal(saved.Artifacts, queued.Artifacts) {
		t.Fatalf("persisted artifacts = %+v, want %+v", saved.Artifacts, queued.Artifacts)
	}
	for _, status := range []string{"queued", "running", "canceling"} {
		queued.Status = status
		app.jobs[j.ID] = queued
		request := httptest.NewRequest(http.MethodGet, "/", nil)
		request.SetPathValue("id", j.ID)
		response := httptest.NewRecorder()
		app.withPublishedArtifacts(func(http.ResponseWriter, *http.Request, job) {
			t.Fatal("handler could access files during processing")
		})(response, request)
		if response.Code != http.StatusConflict {
			t.Fatalf("request during %s got %d", status, response.Code)
		}
	}
	_, app.cancel = context.WithCancel(context.Background())
	app.finish(j.ID, j.Artifacts[:1], nil, false)
	finished, _ := app.lookup(j.ID)
	if finished.Status != "canceled" || !slices.Equal(finished.Artifacts, queued.Artifacts) {
		t.Fatalf("canceled job published its engine output: %+v", finished)
	}
}

func TestCancelSignalsActiveWorkerWhenRegistryCannotWrite(t *testing.T) {
	root := t.TempDir()
	app, err := newApp(root)
	if err != nil {
		t.Fatal(err)
	}
	app.jobs["test"] = job{ID: "test", Status: "queued"}
	_, ctx, ok := app.claim(context.Background())
	if !ok {
		t.Fatal("failed to start fixture job")
	}
	registry := filepath.Join(root, "registry")
	if err := os.Rename(registry, filepath.Join(root, "registry-original")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(registry, []byte("registry path is unavailable"), 0600); err != nil {
		t.Fatal(err)
	}
	current, err := app.cancelJob("test")
	if err != nil || current.Status != "canceling" || ctx.Err() != context.Canceled {
		t.Fatalf("cancel returned %s, %v; worker context = %v", current.Status, err, ctx.Err())
	}
	app.finish("test", nil, ctx.Err(), false)
	if err := app.stopWhenIdle(); err != nil {
		t.Fatalf("quit after worker cancellation: %v", err)
	}
}

func TestRegistryLoadsHealthyProjectsAlongsideDamagedRecords(t *testing.T) {
	root := t.TempDir()
	registry := filepath.Join(root, "registry")
	if err := os.Mkdir(registry, 0700); err != nil {
		t.Fatal(err)
	}
	corrupt := filepath.Join(registry, "broken.json")
	data := []byte(`{"id":`)
	if err := os.WriteFile(corrupt, data, 0600); err != nil {
		t.Fatal(err)
	}
	healthy := job{ID: "healthy", Status: "running", Directory: filepath.Join(root, "project")}
	healthy.Artifacts = []jobArtifact{{ReconstructionArtifact: ReconstructionArtifact{
		Path: filepath.Join(healthy.Directory, "odm", "cloud.laz"),
	}}}
	if err := writeJSONFile(filepath.Join(registry, healthy.ID+".json"), healthy); err != nil {
		t.Fatal(err)
	}
	app, err := newApp(root)
	if err != nil {
		t.Fatal(err)
	}
	recovered, ok := app.lookup(healthy.ID)
	if !ok || recovered.Status != "interrupted" || len(recovered.Artifacts) != 0 {
		t.Fatalf("healthy project was not safely recovered: %+v", recovered)
	}
	if len(app.registryWarnings) != 1 || !strings.Contains(app.registryWarnings[0], "broken.json") {
		t.Fatalf("registry warnings = %v", app.registryWarnings)
	}
	if raw, err := os.ReadFile(corrupt); err != nil || !slices.Equal(raw, data) {
		t.Fatalf("bad record changed: %q, %v", raw, err)
	}
}

func TestNativePLYCheckpointsRequireCompletePayloads(t *testing.T) {
	run := colmapRun{Context: context.Background(), root: t.TempDir(), log: io.Discard}
	mesh := filepath.Join(run.root, "surface.ply")
	vertexHeader := "ply\nformat binary_little_endian 1.0\nelement vertex 3\nproperty float x\nproperty float y\nproperty float z\n"
	if err := os.WriteFile(mesh, []byte(vertexHeader+"end_header\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := verifyPLYOutput(run.Context, mesh, "vertex"); err == nil {
		t.Fatal("accepted a point cloud with a complete header and no vertices")
	}
	faceHeader := vertexHeader + "element face 1\nproperty list uchar int vertex_indices\nend_header\n"
	for _, data := range [][]byte{
		[]byte(vertexHeader),
		[]byte(vertexHeader + "end_header\n"),
		append([]byte(faceHeader), make([]byte, 36)...),
		append(append([]byte(faceHeader), make([]byte, 36)...), 3, 0, 0, 0, 0),
	} {
		if err := os.WriteFile(mesh, data, 0600); err != nil {
			t.Fatal(err)
		}
		if err := verifyPLYOutput(run.Context, mesh, "face"); err == nil {
			t.Fatalf("accepted truncated data of length %d", len(data))
		}
	}
	for _, marker := range []string{".mesh.done", ".texture.done"} {
		if err := os.WriteFile(filepath.Join(run.root, marker), []byte("complete"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	valid := append(append([]byte(faceHeader), make([]byte, 36)...), 3, 0, 0, 0, 0, 1, 0, 0, 0, 2, 0, 0, 0)
	builds := 0
	for range 2 {
		err := run.plyStage("mesh", mesh, "face", []string{"texture"}, func() error {
			builds++
			return os.WriteFile(mesh, valid, 0600)
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(run.root, ".texture.done")); builds != 1 || !os.IsNotExist(err) {
		t.Fatalf("builds = %d, dependent checkpoint stat = %v", builds, err)
	}
	ascii := strings.Replace(faceHeader, "binary_little_endian", "ascii", 1) + "0 0 0\n1 0 0\n0 1 0\n3 0 1 2\n"
	if err := os.WriteFile(mesh, []byte(ascii), 0600); err != nil {
		t.Fatal(err)
	}
	if err := verifyPLYOutput(run.Context, mesh, "face"); err != nil {
		t.Fatal(err)
	}
}

func TestTemplatePhotoFallbackChecksEntireContent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "photo.tif")
	pixels := bytes.Repeat([]byte{123}, 40*1024)
	stamp := templatePhotoStamp{Size: int64(len(pixels))}
	hash := func() templatePhotoStamp {
		t.Helper()
		if err := os.WriteFile(path, pixels, 0600); err != nil {
			t.Fatal(err)
		}
		file, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		result, err := hashTemplatePhoto(file, stamp)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	before := hash()
	pixels[7123]++
	if after := hash(); before.Content == "" || after.Content == before.Content {
		t.Fatal("the fallback did not detect a change inside the file")
	}
}

func TestCalibratedMaskCheckpointRebuildsMissingOrCorruptMasks(t *testing.T) {
	run := colmapRun{Context: context.Background(), root: t.TempDir(), log: io.Discard}
	photo, mask := filepath.Join(run.root, "photo.png"), filepath.Join(run.root, "photo.mask.png")
	content := image.NewGray(image.Rect(0, 0, 9, 5))
	if err := saveMask(photo, content); err != nil {
		t.Fatal(err)
	}
	paths := []calibratedMask{{name: "photo.png", photo: photo, path: mask}}
	builds := 0
	build := func() error {
		builds++
		return saveMask(mask, content)
	}
	for _, damaged := range []func() error{
		func() error { return nil },
		func() error { return os.Remove(mask) },
		func() error {
			raw, err := os.ReadFile(mask)
			if err != nil {
				return err
			}
			return os.WriteFile(mask, raw[:len(raw)-12], 0600)
		},
		func() error { return saveMask(mask, image.NewGray(image.Rect(0, 0, 1, 1))) },
	} {
		if err := damaged(); err != nil {
			t.Fatal(err)
		}
		dependent := filepath.Join(run.root, ".dense.done")
		if err := os.WriteFile(dependent, []byte("complete"), 0600); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if err := run.calibratedMaskStage("mask", []string{"dense"}, paths, build); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := os.Stat(dependent); !os.IsNotExist(err) {
			t.Fatalf("stale dense checkpoint was kept: %v", err)
		}
	}
	if builds != 4 {
		t.Fatalf("built masks %d times, want one build per damaged cache", builds)
	}
}
