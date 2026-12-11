package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

var openMVSTools = [...]string{"InterfaceCOLMAP", "DensifyPointCloud", "ReconstructMesh", "TextureMesh"}
var openMVSVersionPattern = regexp.MustCompile(`\bOpenMVS\s+\S+\s+(v[0-9]+\.[0-9]+\.[0-9]+)\b`)

type openMVSBinary struct {
	directory string
	paths     map[string]string
}

func findOpenMVS(requested string, mesh, texture bool) (openMVSBinary, error) {
	requested = strings.TrimSpace(requested)
	var candidates []string
	if requested == "" {
		if binary, err := findEngineBinary("DensifyPointCloud"); err == nil {
			candidates = append(candidates, openMVSBinaryDirectories(binary)...)
		}
		home, _ := os.UserHomeDir()
		for _, path := range engineFallbacks("DensifyPointCloud", runtime.GOOS, runtime.GOARCH, home) {
			candidates = append(candidates, filepath.Dir(path))
		}
	} else {
		if !filepath.IsAbs(requested) {
			return openMVSBinary{}, errors.New("select an absolute path to the OpenMVS toolkit")
		}
		info, err := os.Stat(requested)
		if err != nil {
			return openMVSBinary{}, fmt.Errorf("cannot locate the OpenMVS toolkit: %w", err)
		}
		if info.IsDir() {
			candidates = append(candidates,
				requested,
				filepath.Join(requested, "bin"),
				filepath.Join(requested, "bin", "OpenMVS"),
				filepath.Join(requested, "Contents", "MacOS"),
				filepath.Join(requested, "vc17", "x64", "Release"),
			)
		} else {
			if !info.Mode().IsRegular() || !isOpenMVSToolName(filepath.Base(requested)) {
				return openMVSBinary{}, errors.New("select the OpenMVS toolkit folder or one of its native command-line executables")
			}
			candidates = append(candidates, openMVSBinaryDirectories(requested)...)
		}
	}

	required := openMVSTools[:2]
	if mesh || texture {
		required = openMVSTools[:3]
	}
	if texture {
		required = openMVSTools[:]
	}
	bestMissing := append([]string(nil), required...)
	seen := make(map[string]bool)
	for _, directory := range candidates {
		if seen[directory] {
			continue
		}
		seen[directory] = true
		paths := make(map[string]string, len(openMVSTools))
		for _, tool := range openMVSTools {
			executable := filepath.Join(directory, openMVSExecutableName(tool))
			if path, err := exec.LookPath(executable); err == nil {
				paths[tool] = path
			}
		}
		var missing []string
		for _, tool := range required {
			if paths[tool] == "" {
				missing = append(missing, tool)
			}
		}
		if len(missing) == 0 {
			return openMVSBinary{directory: directory, paths: paths}, nil
		}
		if len(missing) < len(bestMissing) {
			bestMissing = missing
		}
	}
	return openMVSBinary{}, fmt.Errorf("select the OpenMVS toolkit folder containing %s", strings.Join(bestMissing, ", "))
}

func openMVSBinaryDirectories(executable string) []string {
	directory := filepath.Dir(executable)
	dirs := []string{directory}
	if actual, err := filepath.EvalSymlinks(executable); err == nil && filepath.Dir(actual) != directory {
		dirs = append(dirs, filepath.Dir(actual))
	}
	return dirs
}

func openMVSExecutableName(tool string) string {
	if runtime.GOOS == "windows" {
		return tool + ".exe"
	}
	return tool
}

func isOpenMVSToolName(name string) bool {
	for _, tool := range openMVSTools {
		if strings.EqualFold(name, openMVSExecutableName(tool)) {
			return true
		}
	}
	return false
}

func (kit openMVSBinary) command(ctx context.Context, tool string, args ...string) *exec.Cmd {
	cmd := engineExec(ctx, kit.paths[tool], args...)
	if runtime.GOOS == "windows" {
		path := append([]string{kit.directory}, filepath.SplitList(os.Getenv("PATH"))...)
		cmd.Env = append(os.Environ(), "PATH="+strings.Join(path, string(os.PathListSeparator)))
	}
	return cmd
}

func (kit openMVSBinary) help(ctx context.Context, tool string) (string, error) {
	dir, err := os.MkdirTemp("", "pointforge-openmvs-probe-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	cmd := kit.command(ctx, tool, "--help", "--working-folder", dir)
	cmd.Dir = dir
	cmd.WaitDelay = time.Second
	output, runErr := cmd.CombinedOutput()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	// Official Windows tools log to files rather than stdout. All platforms
	// return exit status 1 from --help because an input scene was omitted.
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), tool+"-") && strings.HasSuffix(entry.Name(), ".log") {
			data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
			if err != nil {
				return "", err
			}
			output = append(output, data...)
		}
	}
	report := string(output)
	if strings.Contains(report, "Available options:") && strings.Contains(report, "--input-file") {
		return report, nil
	}
	if runErr != nil {
		return "", fmt.Errorf("%s could not start: %w", tool, runErr)
	}
	return "", fmt.Errorf("%s did not advertise its OpenMVS options", tool)
}

func OpenMVSStatus(requested string) string {
	kit, err := findOpenMVS(requested, false, false)
	if err != nil {
		return "Missing: " + err.Error()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	var version string
	for _, tool := range openMVSTools[:2] {
		info, err := kit.help(ctx, tool)
		if err != nil {
			return "Unavailable: " + err.Error()
		}
		matches := openMVSVersionPattern.FindStringSubmatch(info)
		if len(matches) > 1 {
			version = " " + matches[1]
		}
	}
	capabilities := []string{"CPU dense"}
	for _, optional := range []struct{ tool, name string }{{"ReconstructMesh", "mesh"}, {"TextureMesh", "texture"}} {
		if kit.paths[optional.tool] != "" {
			if _, err := kit.help(ctx, optional.tool); err == nil {
				capabilities = append(capabilities, optional.name)
				continue
			}
		}
		capabilities = append(capabilities, optional.name+" unavailable")
	}
	return "Ready: OpenMVS" + version + " (" + strings.Join(capabilities, ", ") + ") in " + kit.directory
}
