package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/csv"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestODMArgumentsMountImageryReadOnly(t *testing.T) {
	cfg := ReconstructionConfig{
		ImageDir:        `C:\survey, 01\photos`,
		GCPFile:         `C:\survey, 01\gcp.txt`,
		Quality:         "high",
		Threads:         6,
		Split:           400,
		SplitOverlap:    120,
		RerunFrom:       "merge",
		Orthophoto:      true,
		DEMResolution:   2.5,
		OrthoResolution: 2,
		COPC:            true,
	}
	args, err := odmArguments(cfg, "unit-test", `D:\survey jobs\project`)
	if err != nil {
		t.Fatal(err)
	}
	var mounts [][]string
	for index, arg := range args {
		if arg == "--mount" {
			parts, err := csv.NewReader(strings.NewReader(args[index+1])).Read()
			if err != nil {
				t.Fatal(err)
			}
			mounts = append(mounts, parts)
		}
	}
	if len(mounts) != 3 || !slices.Contains(mounts[1], "readonly") || !slices.Contains(mounts[1], "source="+filepath.ToSlash(cfg.ImageDir)) ||
		!slices.Contains(mounts[2], "target=/datasets/project/studio_gcp.txt") {
		t.Fatalf("unexpected mounts %#v", mounts)
	}
	for flag, value := range map[string]string{
		"--split": "400", "--split-overlap": "120", "--rerun-from": "merge",
		"--dem-resolution": "2.5", "--orthophoto-resolution": "2", "--max-concurrency": "6",
	} {
		index := slices.Index(args, flag)
		if index < 0 || args[index+1] != value {
			t.Errorf("%s %s missing from %v", flag, value, args)
		}
	}
	if !slices.Contains(args, "--pc-copc") || !slices.Contains(args, "--dsm") || slices.Contains(args, "--skip-orthophoto") {
		t.Errorf("unexpected deliverable flags in %v", args)
	}
}

func TestLinuxODMOutputsUseHostIdentity(t *testing.T) {
	daemon := odmDockerInfo{OperatingSystem: "Debian GNU/Linux", SecurityOptions: []string{"name=seccomp,profile=builtin"}}
	flags := odmDockerUserFlags(daemon, 1001, 1002, []int{1002, 1003})
	want := []string{"--user", "1001:1002", "--env", "HOME=/tmp", "--workdir", "/datasets/project", "--group-add", "1003"}
	if !slices.Equal(flags, want) {
		t.Fatalf("Docker ownership flags = %v, want %v", flags, want)
	}
	args, err := odmArguments(ReconstructionConfig{ImageDir: "/surveys/photos"}, "unit-test", "/work/project", flags...)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(args[5:5+len(want)], want) || slices.Index(args, odmImageName("", false)) <= slices.Index(args, "--user") {
		t.Fatalf("Docker runtime options must come before the image: %v", args)
	}
}

func TestODMDaemonKeepsExistingUserMapping(t *testing.T) {
	for _, daemon := range []odmDockerInfo{
		{OperatingSystem: "Debian GNU/Linux", SecurityOptions: []string{"name=rootless"}},
		{OperatingSystem: "Debian GNU/Linux", SecurityOptions: []string{"name=userns"}},
		{OperatingSystem: "Docker Desktop"},
	} {
		if flags := odmDockerUserFlags(daemon, 1001, 1002, []int{1002, 1003}); len(flags) != 0 {
			t.Errorf("override for Docker with existing user mapping (%+v): %v", daemon, flags)
		}
	}
}

func TestFinderFindsNativeEngineLocations(t *testing.T) {
	if paths := engineFallbacks("colmap", "darwin", "arm64", ""); !slices.Equal(paths, []string{"/opt/homebrew/bin/colmap", "/usr/local/bin/colmap"}) {
		t.Errorf("Apple Silicon COLMAP paths = %v", paths)
	}
	if paths := engineFallbacks("colmap", "darwin", "amd64", ""); !slices.Equal(paths, []string{"/usr/local/bin/colmap", "/opt/homebrew/bin/colmap"}) {
		t.Errorf("Intel COLMAP paths = %v", paths)
	}
	dockerPaths := engineFallbacks("docker", "darwin", "arm64", t.TempDir())
	if len(dockerPaths) != 5 || !strings.HasSuffix(dockerPaths[0], filepath.Join(".docker", "bin", "docker")) ||
		!slices.Contains(dockerPaths, "/Applications/Docker.app/Contents/Resources/bin/docker") {
		t.Errorf("macOS Docker paths = %v", dockerPaths)
	}
}

func TestCOLMAPSparseArgumentsUseMaskAndImageList(t *testing.T) {
	cfg := ReconstructionConfig{CameraMode: "folder", MaskDir: "mask root", ImageListPath: "only these.txt", Threads: 4}
	for _, options := range []colmapOptionGroups{
		{extract: "SiftExtraction", match: "SiftMatching"},
		{extract: "FeatureExtraction", match: "FeatureMatching"},
	} {
		extract, match := colmapSparseArguments(cfg, options, nil, "database", "2400", "8192", "4")
		for flag, value := range map[string]string{
			"--ImageReader.mask_path": cfg.MaskDir, "--ImageReader.single_camera_per_folder": "1",
			"--image_list_path": cfg.ImageListPath, "--" + options.extract + ".use_gpu": "false",
		} {
			index := slices.Index(extract, flag)
			if index < 0 || extract[index+1] != value {
				t.Errorf("%s %s missing from %v", flag, value, extract)
			}
		}
		index := slices.Index(match, "--"+options.match+".num_threads")
		if index < 0 || match[index+1] != "4" {
			t.Errorf("thread limit missing from %v", match)
		}
	}
}

func TestWriteCOLMAPMaskModelPreservesPoseAndObservations(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "row"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "row", "frame.jpg.png"), []byte("fixture"), 0644); err != nil {
		t.Fatal(err)
	}
	var source, result bytes.Buffer
	if err := binary.Write(&source, binary.LittleEndian, uint64(1)); err != nil {
		t.Fatal(err)
	}
	source.Write(bytes.Repeat([]byte{7}, 64))
	source.WriteString("row/frame.jpg\x00")
	if err := binary.Write(&source, binary.LittleEndian, uint64(1)); err != nil {
		t.Fatal(err)
	}
	source.Write(bytes.Repeat([]byte{3}, 24))
	expected := bytes.Replace(source.Bytes(), []byte("row/frame.jpg\x00"), []byte("row/frame.jpg.png\x00"), 1)
	names, err := writeCOLMAPMaskModel(context.Background(), &source, &result, root)
	if err != nil {
		t.Fatal(err)
	}
	if len(names) != 1 || names[0] != filepath.Join("row", "frame.jpg.png") || !bytes.Equal(result.Bytes(), expected) {
		t.Fatalf("incorrect mask model: %v %v", names, result.Bytes())
	}
}
