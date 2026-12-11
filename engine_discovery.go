package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

func findEngineBinary(name string) (string, error) {
	binary, err := exec.LookPath(name)
	if err == nil {
		return binary, nil
	}
	home, _ := os.UserHomeDir()
	for _, path := range engineFallbacks(name, runtime.GOOS, runtime.GOARCH, home) {
		if binary, fallbackErr := exec.LookPath(path); fallbackErr == nil {
			return binary, nil
		}
	}
	return "", err
}

func engineFallbacks(name, system, architecture, home string) []string {
	switch system {
	case "darwin":
		var paths []string
		if name == "docker" && filepath.IsAbs(home) {
			paths = append(paths, filepath.Join(home, ".docker", "bin", "docker"))
		}
		if architecture == "arm64" {
			paths = append(paths, "/opt/homebrew/bin/"+name, "/usr/local/bin/"+name)
		} else {
			paths = append(paths, "/usr/local/bin/"+name, "/opt/homebrew/bin/"+name)
		}
		if name == "docker" {
			paths = append(paths, "/Applications/Docker.app/Contents/Resources/bin/docker")
			if filepath.IsAbs(home) {
				paths = append(paths, filepath.Join(home, "Applications", "Docker.app", "Contents", "Resources", "bin", "docker"))
			}
		}
		return paths
	case "linux":
		var paths []string
		if filepath.IsAbs(home) {
			paths = append(paths, filepath.Join(home, ".local", "bin", name), filepath.Join(home, "bin", name))
		}
		return append(paths, "/usr/local/bin/"+name, "/usr/bin/"+name)
	default:
		return nil
	}
}
