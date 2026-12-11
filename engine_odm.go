package main

import (
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

var odmRerunStages = []string{
	"dataset", "split", "merge", "opensfm", "openmvs", "odm_filterpoints", "odm_meshing",
	"mvs_texturing", "odm_georeferencing", "odm_dem", "odm_orthophoto", "odm_report", "odm_postprocess",
}

func odmImageName(name string, gpu bool) string {
	if name = strings.TrimSpace(name); name != "" {
		return name
	}
	if gpu {
		return "opendronemap/odm:gpu"
	}
	return "opendronemap/odm:latest"
}

func odmBind(source, destination string, readOnly bool) string {
	fields := []string{"type=bind", "source=" + filepath.ToSlash(source), "target=" + destination}
	if readOnly {
		fields = append(fields, "readonly")
	}
	var result strings.Builder
	writer := csv.NewWriter(&result)
	_ = writer.Write(fields)
	writer.Flush()
	return strings.TrimSuffix(result.String(), "\n")
}

func odmArguments(cfg ReconstructionConfig, runName, output string, dockerOptions ...string) ([]string, error) {
	return odmArgumentsForInput(cfg, runName, output, nil, dockerOptions...)
}

func odmArgumentsForInput(cfg ReconstructionConfig, runName, output string, input *templateODMInput, dockerOptions ...string) ([]string, error) {
	image := odmImageName(cfg.ODMImage, cfg.GPU)
	if strings.HasPrefix(image, "-") || strings.ContainsAny(image, " \r\n\t") {
		return nil, errors.New("invalid OpenDroneMap Docker image name")
	}
	if cfg.RerunFrom != "" && !slices.Contains(odmRerunStages, cfg.RerunFrom) {
		return nil, fmt.Errorf("unknown OpenDroneMap processing stage %q", cfg.RerunFrom)
	}
	const target = "/datasets/project"
	args := append([]string{"run", "--rm", "--init", "--name", runName}, dockerOptions...)
	args = append(args, "--mount", odmBind(output, target, false))
	if input == nil {
		args = append(args, "--mount", odmBind(cfg.ImageDir, target+"/images", true))
	} else {
		args = append(args,
			"--mount", odmBind(cfg.ImageDir, templateODMImageRoot, true),
			"--mount", odmBind(input.manifest, templateODMManifest, true),
			"--mount", "type=tmpfs,target="+target+"/images,tmpfs-mode=1777",
			"--entrypoint", "/bin/bash",
		)
	}
	var controlArgs []string
	if cfg.GeoFile != "" {
		args = append(args, "--mount", odmBind(cfg.GeoFile, target+"/studio_geo.txt", true))
		controlArgs = append(controlArgs, "--geo", target+"/studio_geo.txt")
	}
	if cfg.GCPFile != "" {
		args = append(args, "--mount", odmBind(cfg.GCPFile, target+"/studio_gcp.txt", true))
		controlArgs = append(controlArgs, "--gcp", target+"/studio_gcp.txt")
	}
	if cfg.GPU {
		args = append(args, "--gpus", "all")
	}
	args = append(args, image)
	if input != nil {
		args = append(args, "-c", templateODMEntrypoint, "pointforge-odm", "-c", templateODMStageImages)
	}
	args = append(args, "--project-path", "/datasets", "project")
	if input == nil {
		args = append(args, "--dsm")
	}
	args = append(args, "--cog")
	args = append(args, controlArgs...)
	if cfg.GPU {
		args = append(args, "--feature-type", "sift")
	} else {
		args = append(args, "--no-gpu")
	}
	if input != nil {
		args = append(args, "--matcher-neighbors", "0")
		if input.radiometric != "" {
			args = append(args, "--radiometric-calibration", input.radiometric, "--primary-band", "auto")
		}
	}
	switch cfg.Quality {
	case "draft":
		args = append(args, "--feature-quality", "medium", "--pc-quality", "low")
	case "high":
		args = append(args, "--feature-quality", "high", "--pc-quality", "high")
	default:
		args = append(args, "--feature-quality", "high", "--pc-quality", "medium")
	}
	if cfg.Mesh {
		args = append(args, "--gltf")
	} else {
		args = append(args, "--skip-3dmodel")
	}
	if !cfg.Orthophoto {
		args = append(args, "--skip-orthophoto")
	}
	if cfg.DTM {
		args = append(args, "--dtm")
	}
	if cfg.COPC {
		args = append(args, "--pc-copc")
	}
	if cfg.Threads > 0 {
		args = append(args, "--max-concurrency", strconv.Itoa(cfg.Threads))
	}
	if cfg.Split > 0 {
		args = append(args, "--split", strconv.Itoa(cfg.Split))
	}
	if cfg.Split > 0 && cfg.SplitOverlap > 0 {
		args = append(args, "--split-overlap", strconv.Itoa(cfg.SplitOverlap))
	}
	if cfg.DEMResolution > 0 {
		args = append(args, "--dem-resolution", strconv.FormatFloat(cfg.DEMResolution, 'f', -1, 64))
	}
	if cfg.Orthophoto && cfg.OrthoResolution > 0 {
		args = append(args, "--orthophoto-resolution", strconv.FormatFloat(cfg.OrthoResolution, 'f', -1, 64))
	}
	if cfg.RerunFrom != "" {
		args = append(args, "--rerun-from", cfg.RerunFrom)
	}
	return args, nil
}

func runODM(ctx context.Context, cfg ReconstructionConfig, log io.Writer) ([]ReconstructionArtifact, error) {
	return runODMWithInput(ctx, cfg, nil, log)
}

func runODMWithInput(ctx context.Context, cfg ReconstructionConfig, input *templateODMInput, log io.Writer) ([]ReconstructionArtifact, error) {
	docker, err := findEngineBinary("docker")
	if err != nil {
		return nil, errors.New("install and start Docker to run OpenDroneMap")
	}
	var dockerOptions []string
	if runtime.GOOS == "linux" {
		dockerOptions, err = linuxDockerOptions(ctx, docker)
		if err != nil {
			return nil, err
		}
	}
	output := filepath.Join(cfg.ProjectDir, "odm")
	// Reuse the container name on retries so a prior process can never keep
	// writing into the same project while a resumed job starts.
	identifier := sha256.Sum256([]byte(cfg.ProjectDir))
	runName := fmt.Sprintf("pointforge-%x", identifier[:12])
	args, err := odmArgumentsForInput(cfg, runName, output, input, dockerOptions...)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(output, "images"), 0755); err != nil {
		return nil, fmt.Errorf("create ODM work directory: %w", err)
	}
	count := 0
	if input == nil {
		count, err = countODMImages(ctx, cfg.ImageDir)
		if err != nil {
			return nil, err
		}
	} else {
		count = input.imageCount
		fmt.Fprintln(log, "Staging the selected photo inventory inside Docker using links to the read-only source folder.")
	}
	fmt.Fprintf(log, "OpenDroneMap will read %d input photographs from %s\n", count, cfg.ImageDir)
	fmt.Fprintf(log, "Docker container: %s\n", runName)
	runErr := engineCommand(ctx, log, "OpenDroneMap reconstruction", dockerCommand(ctx, docker, args...))
	if ctx.Err() != nil {
		// Killing the Docker client alone does not stop a running container.
		stopCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		stop := dockerCommand(stopCtx, docker, "stop", "--timeout", "8", runName)
		stop.WaitDelay = 2 * time.Second
		if output, err := stop.CombinedOutput(); err != nil && !strings.Contains(string(output), "No such container") {
			fmt.Fprintf(log, "Docker could not confirm that %s stopped: %s %v\n", runName, strings.TrimSpace(string(output)), err)
		}
	}
	if runErr != nil {
		return nil, runErr
	}
	artifacts, err := odmArtifactsForInput(output, cfg, input != nil)
	if input != nil && err == nil && engineArtifact(output, "", "", "odm_georeferencing", "proj.txt").Path == "" {
		fmt.Fprintln(log, "No surveyed coordinate reference system was found. The point cloud is in local model coordinates.")
	}
	return artifacts, err
}

type odmDockerInfo struct {
	OperatingSystem string
	SecurityOptions []string
}

func dockerCommand(ctx context.Context, docker string, args ...string) *exec.Cmd {
	cmd := engineExec(ctx, docker, args...)
	if runtime.GOOS != "darwin" {
		return cmd
	}
	// Apps opened from Finder may have a system-only PATH. Docker looks up
	// docker-credential-* as separate executables when it pulls an image.
	home, _ := os.UserHomeDir()
	path := filepath.SplitList(os.Getenv("PATH"))
	path = append(path, filepath.Dir(docker))
	for _, binary := range engineFallbacks("docker", runtime.GOOS, runtime.GOARCH, home) {
		path = append(path, filepath.Dir(binary))
	}
	cmd.Env = append(os.Environ(), "PATH="+strings.Join(path, string(os.PathListSeparator)))
	return cmd
}

func linuxDockerOptions(ctx context.Context, docker string) ([]string, error) {
	probe, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := engineExec(probe, docker, "info", "--format", `{"OperatingSystem":{{json .OperatingSystem}},"SecurityOptions":{{json .SecurityOptions}}}`)
	cmd.WaitDelay = 2 * time.Second
	output, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("could not query the Docker daemon for this user; check docker info: %w", err)
	}
	var daemon odmDockerInfo
	if err := json.Unmarshal(output, &daemon); err != nil {
		return nil, fmt.Errorf("read Docker daemon ownership settings: %w", err)
	}
	groups, _ := os.Getgroups()
	return odmDockerUserFlags(daemon, os.Geteuid(), os.Getegid(), groups), nil
}

func odmDockerUserFlags(daemon odmDockerInfo, uid, gid int, groups []int) []string {
	// Desktop shares files through its VM. Rootless and userns-remap use
	// subordinate identities, so applying host IDs inside them may deny access.
	if strings.HasPrefix(strings.ToLower(daemon.OperatingSystem), "docker desktop") {
		return nil
	}
	for _, option := range daemon.SecurityOptions {
		name, _, _ := strings.Cut(option, ",")
		if name == "name=rootless" || name == "name=userns" {
			return nil
		}
	}
	flags := []string{"--user", fmt.Sprintf("%d:%d", uid, gid), "--env", "HOME=/tmp", "--workdir", "/datasets/project"}
	for _, group := range groups {
		if group != gid {
			flags = append(flags, "--group-add", strconv.Itoa(group))
		}
	}
	return flags
}

func countODMImages(ctx context.Context, root string) (int, error) {
	dir, err := os.Open(root)
	if err != nil {
		return 0, err
	}
	defer dir.Close()
	count := 0
	for {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		entries, err := dir.ReadDir(256)
		for _, entry := range entries {
			name := strings.ToLower(entry.Name())
			extension := filepath.Ext(name)
			if !entry.Type().IsRegular() || strings.HasSuffix(strings.TrimSuffix(name, extension), "_mask") {
				continue
			}
			switch extension {
			case ".jpg", ".jpeg", ".tif", ".tiff", ".dng", ".png":
				count++
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return 0, err
		}
	}
	if count < 3 {
		return 0, errors.New("place at least three supported photographs directly in the aerial image directory")
	}
	return count, nil
}

func odmArtifacts(root string, cfg ReconstructionConfig) ([]ReconstructionArtifact, error) {
	return odmArtifactsForInput(root, cfg, false)
}

func odmArtifactsForInput(root string, cfg ReconstructionConfig, templateJob bool) ([]ReconstructionArtifact, error) {
	projection := engineArtifact(root, "Survey coordinate system", "report", "odm_georeferencing", "proj.txt")
	cloudLabel := "Georeferenced point cloud"
	if projection.Path == "" {
		cloudLabel = "Local-coordinate point cloud"
	}
	cloud := engineArtifact(root, cloudLabel, "point-cloud", "odm_georeferencing", "odm_georeferenced_model.laz")
	dsm := engineArtifact(root, "Digital surface model", "raster", "odm_dem", "dsm.tif")
	artifacts := appendEngineArtifact(nil, cloud)
	artifacts = appendEngineArtifact(artifacts, dsm)
	missing := make([]string, 0)
	if cloud.Path == "" {
		missing = append(missing, "aerial point cloud")
	}
	if dsm.Path == "" && !templateJob {
		missing = append(missing, "digital surface model")
	}
	outputs := []struct {
		requested bool
		name      string
		kind      string
		dir       string
		file      string
	}{
		{cfg.COPC, "Cloud-optimized point cloud", "point-cloud", "odm_georeferencing", "odm_georeferenced_model.copc.laz"},
		{cfg.Orthophoto, "Orthophoto", "raster", "odm_orthophoto", "odm_orthophoto.tif"},
		{cfg.DTM, "Digital terrain model", "raster", "odm_dem", "dtm.tif"},
		{cfg.Mesh, "Aerial surface mesh", "mesh", "odm_meshing", "odm_mesh.ply"},
	}
	for _, output := range outputs {
		if output.requested {
			artifact := engineArtifact(root, output.name, output.kind, output.dir, output.file)
			if artifact.Path == "" {
				missing = append(missing, output.name)
			}
			artifacts = appendEngineArtifact(artifacts, artifact)
		}
	}
	if cfg.Mesh {
		artifacts = appendEngineArtifact(artifacts, engineArtifact(root, "Textured aerial model", "texture", "odm_texturing", "odm_textured_model_geo.glb"))
	}
	artifacts = appendEngineArtifact(artifacts, engineArtifact(root, "Reconstruction quality report", "report", "odm_report", "report.pdf"))
	artifacts = appendEngineArtifact(artifacts, projection)
	if len(missing) > 0 {
		return artifacts, fmt.Errorf("OpenDroneMap finished without producing %s; verify image geotags or ground control and review the log", strings.Join(missing, ", "))
	}
	if projection.Path == "" && (cfg.GeoFile != "" || cfg.GCPFile != "") {
		return artifacts, errors.New("OpenDroneMap did not produce a surveyed CRS from the supplied photo locations or ground control")
	}
	if projection.Path == "" && !templateJob {
		return artifacts, errors.New("OpenDroneMap generated local-coordinate outputs without a surveyed CRS; supply GPS geotags, photo positions, or ground control for georeferenced products")
	}
	return artifacts, nil
}
