package main

import (
	"context"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestOpenMVSTextureChecksReferencedImages(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "textured.glb")
	manifest := []byte(`{"images":[{"uri":"textured_0.png"},{"bufferView":0}]}`)
	for len(manifest)%4 != 0 {
		manifest = append(manifest, ' ')
	}
	var header [20]byte
	copy(header[:4], "glTF")
	binary.LittleEndian.PutUint32(header[4:8], 2)
	binary.LittleEndian.PutUint32(header[8:12], uint32(len(header)+len(manifest)))
	binary.LittleEndian.PutUint32(header[12:16], uint32(len(manifest)))
	copy(header[16:], "JSON")
	if err := os.WriteFile(path, append(header[:], manifest...), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := openMVSTextureImages(path); err == nil {
		t.Fatal("texture results must include referenced images")
	}
	if err := os.WriteFile(filepath.Join(dir, "textured_0.png"), []byte("texture"), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := openMVSTextureImages(path)
	if err != nil || !slices.Equal(got, []string{"textured_0.png"}) {
		t.Fatalf("texture images = %v, %v", got, err)
	}
}

func TestOpenMVSMasksPreserveCameraGroups(t *testing.T) {
	root := t.TempDir()
	warped := filepath.Join(root, "warped")
	photos := filepath.Join(root, "photos")
	bg := image.NewGray(image.Rect(0, 0, 2, 1))
	bg.SetGray(0, 0, color.Gray{Y: 127})
	bg.SetGray(1, 0, color.Gray{Y: 128})
	names := []string{filepath.Join("front", "core.jpg.png"), filepath.Join("rear", "core.jpg.png")}
	for _, name := range names {
		if err := saveMask(filepath.Join(warped, name), bg); err != nil {
			t.Fatal(err)
		}
		if err := saveMask(filepath.Join(photos, name[:len(name)-4]), bg); err != nil {
			t.Fatal(err)
		}
	}
	paths, err := openMVSMaskPaths(photos, names)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeOpenMVSMasks(context.Background(), warped, paths); err != nil {
		t.Fatal(err)
	}
	for _, group := range []string{"front", "rear"} {
		file, err := os.Open(filepath.Join(photos, group, "core.mask.png"))
		if err != nil {
			t.Fatal(err)
		}
		img, err := png.Decode(file)
		file.Close()
		if err != nil {
			t.Fatal(err)
		}
		for x, want := range []uint8{0, 255} {
			if got := color.GrayModel.Convert(img.At(x, 0)).(color.Gray).Y; got != want {
				t.Fatalf("mask label = %d, want %d", got, want)
			}
		}
	}
}

func TestOpenMVSMasksRejectSidecarCollisions(t *testing.T) {
	root := t.TempDir()
	for _, names := range [][]string{
		{"core.jpg.png", "core.png.png"},
		{"core.jpg.png", "core.mask.png.png"},
	} {
		if _, err := openMVSMaskPaths(root, names); err == nil {
			t.Fatalf("expected a collision for %v", names)
		}
	}
}

func TestOpenMVSSelectsCPUWhenGPUOptionExists(t *testing.T) {
	options := []string{"--archive-type", "2"}
	want := []string{"--archive-type", "2", "--cuda-device", "-2"}
	if got := openMVSCPUArgs(slices.Clone(options), "options: --cuda-device ..."); !slices.Equal(got, want) {
		t.Fatalf("GPU-compatible build args = %v, want %v", got, want)
	}
	if got := openMVSCPUArgs(slices.Clone(options), "options: --working-folder ..."); !slices.Equal(got, options) {
		t.Fatalf("CPU-only build args = %v, want %v", got, options)
	}
}

func TestOpenMVSRegeneratesMissingCheckpointOutput(t *testing.T) {
	run := colmapRun{Context: context.Background(), root: t.TempDir(), log: io.Discard}
	if err := os.WriteFile(filepath.Join(run.root, ".openmvs-import.done"), []byte("complete"), 0600); err != nil {
		t.Fatal(err)
	}
	downstream := filepath.Join(run.root, ".openmvs-dense.done")
	if err := os.WriteFile(downstream, []byte("complete"), 0600); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(run.root, "scene.mvs")
	builds := 0
	build := func() error {
		builds++
		return os.WriteFile(output, []byte("scene"), 0600)
	}
	validate := func() error { return verifyOpenMVSFile(output) }
	for range 2 {
		if err := run.openMVSOutputStage("openmvs-import", []string{output}, validate, build); err != nil {
			t.Fatal(err)
		}
	}
	if builds != 1 {
		t.Fatalf("built output %d times, want one build and one resume", builds)
	}
	if _, err := os.Stat(downstream); !os.IsNotExist(err) {
		t.Fatalf("dependent checkpoint should be cleared, stat returned %v", err)
	}
}
