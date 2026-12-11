package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestFindOpenMVSUsesOneToolkit(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "bin", "OpenMVS")
	if runtime.GOOS == "windows" {
		bin = filepath.Join(root, "vc17", "x64", "Release")
	}
	if err := os.MkdirAll(bin, 0755); err != nil {
		t.Fatal(err)
	}
	addTool := func(tool string) string {
		t.Helper()
		path := filepath.Join(bin, openMVSExecutableName(tool))
		if err := os.WriteFile(path, []byte("discovery fixture"), 0755); err != nil {
			t.Fatal(err)
		}
		return path
	}
	addTool("InterfaceCOLMAP")
	densify := addTool("DensifyPointCloud")
	kit, err := findOpenMVS(root, false, false)
	if err != nil || kit.directory != bin || kit.paths["DensifyPointCloud"] != densify {
		t.Fatalf("find toolkit for dense cloud: %v, %v", kit, err)
	}
	if _, err := findOpenMVS(root, true, false); err == nil || !strings.Contains(err.Error(), "ReconstructMesh") {
		t.Fatalf("mesh generation must require its tool: %v", err)
	}
	addTool("ReconstructMesh")
	if _, err := findOpenMVS(densify, true, false); err != nil {
		t.Fatalf("select toolkit by its executable: %v", err)
	}
	if _, err := findOpenMVS(densify, true, true); err == nil || !strings.Contains(err.Error(), "TextureMesh") {
		t.Fatalf("texture generation must require its tool: %v", err)
	}
	addTool("TextureMesh")
	if _, err := findOpenMVS(densify, true, true); err != nil {
		t.Fatalf("find full toolkit: %v", err)
	}
}

func TestOpenMVSNativeStatus(t *testing.T) {
	path := os.Getenv("POINTFORGE_TEST_OPENMVS")
	if path == "" {
		t.Skip("set POINTFORGE_TEST_OPENMVS to an installed OpenMVS toolkit")
	}
	status := OpenMVSStatus(path)
	if !strings.HasPrefix(status, "Ready:") || strings.Contains(status, "mesh unavailable") {
		t.Fatal(status)
	}
	t.Log(status)
}
