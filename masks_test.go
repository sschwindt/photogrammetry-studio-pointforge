package main

import (
	"context"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBackgroundGroupExcludesControlFrames(t *testing.T) {
	root := t.TempDir()
	sources := filepath.Join(root, "photos")
	groupDir := filepath.Join(sources, "left")
	jobDir := filepath.Join(root, "job")
	for _, directory := range []string{groupDir, jobDir} {
		if err := os.MkdirAll(directory, 0755); err != nil {
			t.Fatal(err)
		}
	}
	blank := image.NewRGBA(image.Rect(0, 0, 2, 1))
	green := color.RGBA{R: 10, G: 155, B: 13, A: 255}
	blank.Set(0, 0, green)
	blank.Set(1, 0, green)
	if err := saveMask(filepath.Join(groupDir, "background.png"), blank); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"01.png", "02.png", "03.png", "label.png"} {
		frame := image.NewRGBA(blank.Bounds())
		frame.Set(0, 0, green)
		frame.Set(1, 0, color.RGBA{R: 175, G: 121, B: 93, A: 255})
		if err := saveMask(filepath.Join(groupDir, name), frame); err != nil {
			t.Fatal(err)
		}
	}
	cfg := jobConfig{
		ReconstructionConfig: ReconstructionConfig{ImageDir: sources},
		BackgroundGroups: []backgroundGroup{
			{Folder: "left", Reference: "background.png", Tolerance: 25, Exclude: []string{"label.png"}},
		},
	}
	if err := cfg.checkBackgroundGroups(); err != nil {
		t.Fatal(err)
	}
	maskDir, list, err := buildBackgroundMasks(context.Background(), cfg, jobDir, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(list)
	if err != nil {
		t.Fatal(err)
	}
	want := "left/01.png\nleft/02.png\nleft/03.png"
	if got := strings.TrimSpace(string(raw)); got != want {
		t.Fatalf("image list = %q, want %q", got, want)
	}
	f, err := os.Open(filepath.Join(maskDir, "left", "01.png.png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	mask, err := png.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	if background, _, _, _ := mask.At(0, 0).RGBA(); background != 0 {
		t.Fatalf("background pixel not masked: %v", background)
	}
	if foreground, _, _, _ := mask.At(1, 0).RGBA(); foreground != 0xffff {
		t.Fatalf("foreground pixel not preserved: %v", foreground)
	}
}
