package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

type ReconstructionConfig struct {
	Workflow        string  `json:"workflow"`
	ImageDir        string  `json:"imageDir"`
	ProjectDir      string  `json:"projectDir"`
	Quality         string  `json:"quality"`
	Matcher         string  `json:"matcher"`
	GeoFile         string  `json:"geoFile"`
	GCPFile         string  `json:"gcpFile"`
	ODMImage        string  `json:"odmImage"`
	COLMAPPath      string  `json:"colmapPath"`
	DenseEngine     string  `json:"denseEngine,omitempty"`
	OpenMVSPath     string  `json:"openmvsPath,omitempty"`
	MaskDir         string  `json:"maskDir"`
	CameraMode      string  `json:"cameraMode"`
	Dense           bool    `json:"dense"`
	Mesh            bool    `json:"mesh"`
	Texture         bool    `json:"texture"`
	Orthophoto      bool    `json:"orthophoto"`
	DTM             bool    `json:"dtm"`
	COPC            bool    `json:"copc"`
	GPU             bool    `json:"gpu"`
	Threads         int     `json:"threads"`
	Split           int     `json:"split"`
	SplitOverlap    int     `json:"splitOverlap"`
	DEMResolution   float64 `json:"demResolution"`
	OrthoResolution float64 `json:"orthoResolution"`
	RerunFrom       string  `json:"rerunFrom"`
	ImageListPath   string  `json:"-"`
}

type ReconstructionArtifact struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Kind string `json:"kind"`
}

// EngineStatus checks local executables and the Docker daemon. An uncached ODM
// image is pulled by Docker when a job starts.
func EngineStatus(odmImage, colmapPath, openMVSPath string) map[string]string {
	status := make(map[string]string, 3)
	if docker, err := findEngineBinary("docker"); err != nil {
		status["odm"] = "Missing: install the Docker CLI and start Docker"
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		out, err := dockerCommand(ctx, docker, "version", "--format", "{{.Server.Os}}").Output()
		switch {
		case err != nil:
			status["odm"] = "Unavailable: start Docker with its Linux engine"
		case strings.TrimSpace(string(out)) != "linux":
			status["odm"] = "Unavailable: switch Docker to Linux containers"
		default:
			status["odm"] = "Ready: Docker Linux engine (" + odmImageName(odmImage, false) + ")"
			if runtime.GOOS == "darwin" {
				status["odm"] += " (CPU)"
			}
		}
		cancel()
	}
	if colmap, err := findCOLMAP(colmapPath); err != nil {
		status["colmap"] = "Missing: " + err.Error()
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		out, err := colmap.command(ctx, "-h").CombinedOutput()
		if err != nil {
			status["colmap"] = "Unavailable: the COLMAP executable did not respond to -h"
		} else {
			status["colmap"] = "Ready: " + colmap.executable
			switch {
			case runtime.GOOS == "darwin", strings.Contains(string(out), "without CUDA") && !strings.Contains(string(out), "with HIP"):
				status["colmap"] += " (CPU)"
			case strings.Contains(string(out), "with CUDA"):
				status["colmap"] += " (CUDA build)"
			}
		}
		cancel()
	}
	status["openmvs"] = OpenMVSStatus(openMVSPath)
	return status
}

func RunReconstruction(ctx context.Context, cfg ReconstructionConfig, log io.Writer) ([]ReconstructionArtifact, error) {
	cfg, err := prepareReconstruction(cfg)
	if err != nil {
		return nil, err
	}
	if log == nil {
		log = io.Discard
	}
	if err := os.MkdirAll(cfg.ProjectDir, 0755); err != nil {
		return nil, fmt.Errorf("create project directory: %w", err)
	}
	project, err := filepath.EvalSymlinks(cfg.ProjectDir)
	if err != nil {
		return nil, fmt.Errorf("locate project directory: %w", err)
	}
	cfg.ProjectDir = project
	if pathWithin(cfg.ImageDir, cfg.ProjectDir) || (cfg.MaskDir != "" && pathWithin(cfg.MaskDir, cfg.ProjectDir)) {
		return nil, errors.New("select a project directory outside the source image and mask directories")
	}

	if cfg.Workflow == "aerial" {
		return runODM(ctx, cfg, log)
	}
	return runCOLMAP(ctx, cfg, log)
}

func prepareReconstruction(cfg ReconstructionConfig) (ReconstructionConfig, error) {
	if cfg.Workflow != "aerial" && cfg.Workflow != "object" {
		return cfg, errors.New("choose the aerial or object workflow")
	}
	if runtime.GOOS == "darwin" && cfg.GPU {
		return cfg, errors.New("disable GPU acceleration for this macOS job")
	}
	var err error
	if cfg.ImageDir, err = engineInputPath(cfg.ImageDir, true); err != nil {
		return cfg, fmt.Errorf("image directory: %w", err)
	}
	if strings.TrimSpace(cfg.ProjectDir) == "" {
		return cfg, errors.New("select a project directory")
	}
	if cfg.ProjectDir, err = filepath.Abs(cfg.ProjectDir); err != nil {
		return cfg, err
	}
	if pathWithin(cfg.ImageDir, cfg.ProjectDir) {
		return cfg, errors.New("select a project directory outside the source image directory")
	}
	if cfg.Quality == "" {
		cfg.Quality = "standard"
	}
	if cfg.Quality != "draft" && cfg.Quality != "standard" && cfg.Quality != "high" {
		return cfg, errors.New("quality must be draft, standard, or high")
	}
	if cfg.Threads < 0 {
		return cfg, errors.New("thread limit must be zero or a positive integer")
	}
	if cfg.Workflow == "aerial" {
		for _, option := range []struct {
			label string
			path  *string
		}{
			{"photo positions file", &cfg.GeoFile},
			{"ground control file", &cfg.GCPFile},
		} {
			if *option.path != "" {
				if *option.path, err = engineInputPath(*option.path, false); err != nil {
					return cfg, fmt.Errorf("%s: %w", option.label, err)
				}
			}
		}
		if cfg.Split < 0 || cfg.SplitOverlap < 0 {
			return cfg, errors.New("split size and overlap must be non-negative")
		}
		if cfg.Split > 0 && cfg.Mesh {
			return cfg, errors.New("disable split and merge to generate a single aerial mesh; ODM merges clouds and rasters")
		}
		for _, resolution := range []float64{cfg.DEMResolution, cfg.OrthoResolution} {
			if math.IsNaN(resolution) || math.IsInf(resolution, 0) || resolution < 0 {
				return cfg, errors.New("raster resolution must be zero or a positive value in centimeters per pixel")
			}
		}
		return cfg, nil
	}
	if cfg.Matcher == "" {
		cfg.Matcher = "exhaustive"
	}
	if cfg.Matcher != "exhaustive" && cfg.Matcher != "sequential" {
		return cfg, errors.New("matching must be exhaustive or sequential")
	}
	if cfg.CameraMode != "" && cfg.CameraMode != "auto" && cfg.CameraMode != "folder" {
		return cfg, errors.New("camera mode must be auto or folder")
	}
	if cfg.MaskDir != "" {
		if cfg.MaskDir, err = engineInputPath(cfg.MaskDir, true); err != nil {
			return cfg, fmt.Errorf("mask directory: %w", err)
		}
	}
	if cfg.ImageListPath != "" {
		if cfg.ImageListPath, err = engineInputPath(cfg.ImageListPath, false); err != nil {
			return cfg, fmt.Errorf("image list: %w", err)
		}
	}
	if cfg.RerunFrom != "" {
		return cfg, errors.New("object jobs resume from the last completed stage automatically")
	}
	return prepareObjectDenseOptions(cfg, runtime.GOOS)
}

func prepareObjectDenseOptions(cfg ReconstructionConfig, platform string) (ReconstructionConfig, error) {
	if cfg.Mesh && !cfg.Dense {
		return cfg, errors.New("enable dense reconstruction to generate a surface mesh")
	}
	if cfg.Texture && !cfg.Mesh {
		return cfg, errors.New("enable the surface mesh to generate a textured model")
	}
	if cfg.DenseEngine != "" && cfg.DenseEngine != "openmvs" && cfg.DenseEngine != "colmap" {
		return cfg, errors.New("choose OpenMVS CPU or COLMAP GPU for dense reconstruction")
	}
	if !cfg.Dense {
		cfg.DenseEngine, cfg.OpenMVSPath = "", ""
		return cfg, nil
	}
	if platform == "darwin" {
		if cfg.DenseEngine == "colmap" {
			return cfg, errors.New("choose OpenMVS CPU for dense reconstruction on macOS")
		}
		cfg.DenseEngine = "openmvs"
	}
	if cfg.DenseEngine == "openmvs" {
		if cfg.OpenMVSPath != "" && !filepath.IsAbs(cfg.OpenMVSPath) {
			return cfg, errors.New("enter an absolute path to the OpenMVS installation")
		}
		return cfg, nil
	}
	if !cfg.GPU {
		return cfg, errors.New("choose OpenMVS CPU or enable a GPU-capable COLMAP build")
	}
	// Older COLMAP projects have no dense engine field in their checkpoint.
	cfg.DenseEngine, cfg.OpenMVSPath = "", ""
	return cfg, nil
}

func engineInputPath(path string, directory bool) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", errors.New("a path is required")
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	absolute, err = filepath.EvalSymlinks(absolute)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(absolute)
	if err != nil {
		return "", err
	}
	if directory && !info.IsDir() {
		return "", errors.New("select a directory")
	}
	if !directory && !info.Mode().IsRegular() {
		return "", errors.New("select a regular file")
	}
	return absolute, nil
}

func pathWithin(root, child string) bool {
	relative, err := filepath.Rel(root, child)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

func engineCommand(ctx context.Context, log io.Writer, title string, cmd *exec.Cmd) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	fmt.Fprintf(log, "\n[%s]\n", title)
	cmd.Stdout = log
	cmd.Stderr = log
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("%s: %w; see the processing log", title, err)
	}
	return nil
}

func engineExec(ctx context.Context, executable string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, executable, args...)
	hideChildConsole(cmd)
	return cmd
}

func engineArtifact(root string, name, kind string, relative ...string) ReconstructionArtifact {
	path := filepath.Join(root, filepath.Join(relative...))
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return ReconstructionArtifact{}
	}
	return ReconstructionArtifact{Name: name, Kind: kind, Path: path}
}

func appendEngineArtifact(items []ReconstructionArtifact, artifact ReconstructionArtifact) []ReconstructionArtifact {
	if artifact.Path == "" {
		return items
	}
	return append(items, artifact)
}
