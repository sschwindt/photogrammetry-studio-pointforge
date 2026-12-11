package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

type jobConfig struct {
	ReconstructionConfig
	Name             string            `json:"name"`
	ProjectRoot      string            `json:"projectRoot"`
	BackgroundGroups []backgroundGroup `json:"backgroundGroups,omitempty"`
	Template         *workflowOptions  `json:"template,omitempty"`
}

type jobArtifact struct {
	ReconstructionArtifact
	Size int64 `json:"size"`
}

type job struct {
	ID           string              `json:"id"`
	Name         string              `json:"name"`
	Status       string              `json:"status"`
	Config       jobConfig           `json:"config"`
	Directory    string              `json:"directory"`
	CreatedAt    time.Time           `json:"createdAt"`
	StartedAt    *time.Time          `json:"startedAt,omitempty"`
	FinishedAt   *time.Time          `json:"finishedAt,omitempty"`
	Error        string              `json:"error,omitempty"`
	Artifacts    []jobArtifact       `json:"artifacts"`
	Measurements []MeasurementResult `json:"measurements"`
}

type application struct {
	workspace        string
	mu               sync.Mutex
	jobs             map[string]job
	wake             chan struct{}
	active           string
	cancel           context.CancelFunc
	stopping         bool
	probeMu          sync.Mutex
	probedAt         time.Time
	engines          map[string]string
	picker           chan struct{}
	measure          chan struct{}
	artifactReaders  map[string]int
	registryWarnings []string
}

func newApp(workspace string) (*application, error) {
	workspace, err := filepath.Abs(workspace)
	if err != nil {
		return nil, err
	}
	index := filepath.Join(workspace, "registry")
	if err := os.MkdirAll(index, 0700); err != nil {
		return nil, fmt.Errorf("create app workspace: %w", err)
	}
	dirents, err := os.ReadDir(index)
	if err != nil {
		return nil, err
	}
	app := &application{
		workspace: workspace, jobs: make(map[string]job), wake: make(chan struct{}, 1),
		picker: make(chan struct{}, 1), measure: make(chan struct{}, 1),
		artifactReaders: make(map[string]int),
	}
	for _, entry := range dirents {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		path := filepath.Join(index, entry.Name())
		raw, err := os.ReadFile(path)
		if err != nil {
			app.registryWarnings = append(app.registryWarnings, fmt.Sprintf("Could not read %s: %v", path, err))
			continue
		}
		var saved job
		if err := json.Unmarshal(raw, &saved); err != nil {
			app.registryWarnings = append(app.registryWarnings, fmt.Sprintf("Could not decode %s: %v", path, err))
			continue
		}
		if saved.ID+".json" != entry.Name() || !filepath.IsAbs(saved.Directory) {
			app.registryWarnings = append(app.registryWarnings, "Invalid project record "+path)
			continue
		}
		restore := false
		if saved.Status == "queued" || saved.Status == "running" || saved.Status == "canceling" {
			previous := len(saved.Artifacts)
			saved.Artifacts = measurementArtifacts(saved)
			restore = len(saved.Artifacts) != previous
		}
		if saved.Status == "running" || saved.Status == "canceling" {
			now := time.Now()
			saved.Status = "interrupted"
			saved.Error = "Pointforge closed during processing. Resume the job to use available checkpoints."
			saved.FinishedAt = &now
			restore = true
		}
		if restore {
			if err := app.persist(saved); err != nil {
				app.registryWarnings = append(app.registryWarnings, fmt.Sprintf("Could not save recovered project %s: %v", path, err))
			}
		}
		app.jobs[saved.ID] = saved
	}
	return app, nil
}

func (a *application) persist(j job) error {
	return writeJSONFile(filepath.Join(a.workspace, "registry", j.ID+".json"), j)
}

func writeJSONFile(path string, value any) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".pointforge-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	encoder := json.NewEncoder(file)
	encoder.SetIndent("", "  ")
	err = encoder.Encode(value)
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(file.Name(), path)
}

func (a *application) list() []job {
	a.mu.Lock()
	defer a.mu.Unlock()
	result := make([]job, 0, len(a.jobs))
	for _, j := range a.jobs {
		result = append(result, j)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].CreatedAt.After(result[j].CreatedAt) })
	return result
}

func (a *application) lookup(id string) (job, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	j, ok := a.jobs[id]
	return j, ok
}

func (a *application) create(cfg jobConfig) (job, error) {
	cfg.Name = strings.TrimSpace(cfg.Name)
	if cfg.Template != nil {
		if err := cfg.configureWorkflow(); err != nil {
			return job{}, err
		}
	}
	if cfg.Name == "" || len(cfg.Name) > 160 {
		return job{}, errors.New("enter a project name of up to 160 bytes")
	}
	if cfg.Workflow != "aerial" && cfg.Workflow != "object" {
		return job{}, errors.New("choose aerial survey or close-range reconstruction")
	}
	var err error
	cloudOnly := cfg.Template != nil && cfg.Template.Input == "pointCloud"
	if !cloudOnly {
		cfg.ImageDir, err = existingPath(cfg.ImageDir, true)
		if err != nil {
			return job{}, fmt.Errorf("image directory: %w", err)
		}
	}
	if cfg.Quality == "" {
		cfg.Quality = "standard"
	}
	if cfg.Matcher == "" {
		cfg.Matcher = "exhaustive"
	}
	if cfg.ProjectRoot == "" {
		cfg.ProjectRoot = filepath.Join(a.workspace, "projects")
	}
	if !filepath.IsAbs(cfg.ProjectRoot) {
		return job{}, errors.New("project location must be an absolute local path")
	}
	cfg.ProjectRoot = filepath.Clean(cfg.ProjectRoot)
	if !cloudOnly && pathWithin(cfg.ImageDir, resolvePath(cfg.ProjectRoot)) {
		return job{}, errors.New("select a project location outside the source image directory")
	}
	for _, item := range []struct {
		label string
		path  *string
		dir   bool
	}{{"camera locations", &cfg.GeoFile, false}, {"ground control points", &cfg.GCPFile, false}, {"mask directory", &cfg.MaskDir, true}} {
		if *item.path != "" {
			*item.path, err = existingPath(*item.path, item.dir)
			if err != nil {
				return job{}, fmt.Errorf("%s: %w", item.label, err)
			}
		}
	}
	if len(cfg.BackgroundGroups) > 0 {
		if cfg.Workflow != "object" || cfg.MaskDir != "" {
			return job{}, errors.New("use background groups with close-range jobs and leave the external mask folder empty")
		}
		if err := cfg.checkBackgroundGroups(); err != nil {
			return job{}, err
		}
	}
	id, err := randomID()
	if err != nil {
		return job{}, err
	}
	cfg.ProjectDir = filepath.Join(cfg.ProjectRoot, projectSlug(cfg.Name)+"-"+id[:8])
	if !cloudOnly {
		if cfg.ReconstructionConfig, err = prepareReconstruction(cfg.ReconstructionConfig); err != nil {
			return job{}, err
		}
	}
	if cfg.Workflow == "object" && cfg.DenseEngine == "openmvs" {
		if _, err := findOpenMVS(cfg.OpenMVSPath, cfg.Mesh, cfg.Texture); err != nil {
			return job{}, fmt.Errorf("OpenMVS is required for this job: %w", err)
		}
	}
	if err := os.MkdirAll(cfg.ProjectRoot, 0755); err != nil {
		return job{}, fmt.Errorf("create project location: %w", err)
	}
	if err := os.Mkdir(cfg.ProjectDir, 0755); err != nil {
		return job{}, fmt.Errorf("create project folder: %w", err)
	}
	j := job{
		ID: id, Name: cfg.Name, Status: "queued", Config: cfg, Directory: cfg.ProjectDir,
		CreatedAt: time.Now(), Artifacts: []jobArtifact{}, Measurements: []MeasurementResult{},
	}
	a.mu.Lock()
	if a.stopping {
		err = errors.New("Pointforge is shutting down")
	} else if err = a.persist(j); err == nil {
		a.jobs[id] = j
	}
	a.mu.Unlock()
	if err != nil {
		_ = os.Remove(cfg.ProjectDir)
		return job{}, fmt.Errorf("create project record: %w", err)
	}
	a.notifyWorker()
	return j, nil
}

func randomID() (string, error) {
	var b [12]byte
	_, err := rand.Read(b[:])
	return hex.EncodeToString(b[:]), err
}

func projectSlug(name string) string {
	var result strings.Builder
	for _, r := range strings.ToLower(name) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			result.WriteRune(r)
		case result.Len() > 0:
			if !strings.HasSuffix(result.String(), "-") {
				result.WriteByte('-')
			}
		}
		if result.Len() >= 48 {
			break
		}
	}
	value := strings.Trim(result.String(), "-")
	if value == "" {
		return "project"
	}
	return value
}

func existingPath(path string, dir bool) (string, error) {
	if !filepath.IsAbs(path) {
		return "", errors.New("an absolute local path is required")
	}
	return engineInputPath(path, dir)
}

// Resolve any existing ancestors so new paths cannot bypass directory checks via symlinks.
func resolvePath(path string) string {
	for probe := path; ; probe = filepath.Dir(probe) {
		if resolved, err := filepath.EvalSymlinks(probe); err == nil {
			if relative, err := filepath.Rel(probe, path); err == nil {
				return filepath.Join(resolved, relative)
			}
		}
		if filepath.Dir(probe) == probe {
			return path
		}
	}
}

func (a *application) notifyWorker() {
	select {
	case a.wake <- struct{}{}:
	default:
	}
}

func (a *application) work(ctx context.Context) {
	for ctx.Err() == nil {
		j, runCtx, ok := a.claim(ctx)
		if !ok {
			select {
			case <-ctx.Done():
				return
			case <-a.wake:
			}
			continue
		}
		artifacts, err := processJob(runCtx, j)
		a.finish(j.ID, artifacts, err, ctx.Err() != nil)
	}
}

func (a *application) claim(ctx context.Context) (job, context.Context, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	var next job
	for _, j := range a.jobs {
		if j.Status == "queued" && (next.ID == "" || j.CreatedAt.Before(next.CreatedAt)) {
			next = j
		}
	}
	if next.ID == "" {
		return job{}, nil, false
	}
	now := time.Now()
	next.StartedAt = &now
	next.Status = "running"
	if err := a.persist(next); err != nil {
		next.Status, next.Error, next.FinishedAt = "failed", err.Error(), &now
		a.jobs[next.ID] = next
		a.notifyWorker()
		return job{}, nil, false
	}
	runCtx, cancel := context.WithCancel(ctx)
	a.jobs[next.ID] = next
	a.active, a.cancel = next.ID, cancel
	return next, runCtx, true
}

func processJob(ctx context.Context, j job) ([]jobArtifact, error) {
	file, err := os.OpenFile(filepath.Join(j.Directory, "processing.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	fmt.Fprintf(file, "\n[%s] %s job %s\n", time.Now().Format(time.RFC3339), j.Config.Workflow, j.ID)
	if j.Config.Template != nil {
		artifacts, err := runTemplateWorkflow(ctx, j, file)
		if err != nil {
			fmt.Fprintln(file, err)
		}
		return usableArtifacts(j.Directory, artifacts), err
	}
	cfg := j.Config.ReconstructionConfig
	cfg.ProjectDir = j.Directory
	if len(j.Config.BackgroundGroups) > 0 {
		cfg.MaskDir, cfg.ImageListPath, err = buildBackgroundMasks(ctx, j.Config, j.Directory, file)
		if err != nil {
			fmt.Fprintln(file, err)
			return nil, err
		}
	}
	artifacts, err := RunReconstruction(ctx, cfg, file)
	if cfg.MaskDir != "" && len(j.Config.BackgroundGroups) > 0 {
		artifacts = append(artifacts, ReconstructionArtifact{Name: "Background masks", Path: cfg.MaskDir, Kind: "directory"})
	}
	if err != nil {
		fmt.Fprintln(file, err)
	}
	return usableArtifacts(j.Directory, artifacts), err
}

func usableArtifacts(directory string, items []ReconstructionArtifact) []jobArtifact {
	artifacts := make([]jobArtifact, 0, len(items))
	for _, item := range items {
		if path, err := trustedArtifact(directory, item.Path); err == nil {
			info, err := os.Stat(path)
			if err != nil {
				continue
			}
			size := int64(0)
			if !info.IsDir() {
				size = info.Size()
			}
			artifacts = append(artifacts, jobArtifact{ReconstructionArtifact: item, Size: size})
		}
	}
	return artifacts
}

func trustedArtifact(directory, path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	if !pathWithin(resolvePath(directory), resolved) {
		return "", errors.New("artifact path points outside the job folder")
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", err
	}
	if !info.IsDir() && !info.Mode().IsRegular() {
		return "", errors.New("unsupported artifact file type")
	}
	return resolved, nil
}

// acquirePublishedArtifacts coordinates reads of project files with in-place engine reruns.
func (a *application) acquirePublishedArtifacts(id string) (job, func(), error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	j := a.jobs[id]
	switch j.Status {
	case "queued", "running", "canceling":
		return job{}, nil, errors.New("project files are available after processing stops")
	}
	if a.stopping {
		return job{}, nil, errors.New("Pointforge is shutting down")
	}
	a.artifactReaders[id]++
	return j, func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.artifactReaders[id]--
		if a.artifactReaders[id] == 0 {
			delete(a.artifactReaders, id)
		}
	}, nil
}

func measurementArtifacts(j job) []jobArtifact {
	measurements := filepath.Join(j.Directory, "measurements")
	artifacts := make([]jobArtifact, 0)
	for _, artifact := range j.Artifacts {
		if pathWithin(measurements, artifact.Path) {
			artifacts = append(artifacts, artifact)
		}
	}
	return artifacts
}

func (a *application) finish(id string, artifacts []jobArtifact, runErr error, stopping bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.cancel()
	a.active, a.cancel = "", nil
	j := a.jobs[id]
	now := time.Now()
	j.FinishedAt = &now
	switch {
	case j.Status == "canceling":
		j.Status, j.Error = "canceled", ""
	case stopping && runErr != nil:
		j.Status = "interrupted"
		j.Error = "Pointforge closed during processing."
	case runErr != nil:
		j.Status, j.Error = "failed", runErr.Error()
		j.Artifacts = mergeArtifacts(j.Artifacts, artifacts)
	default:
		j.Status = "succeeded"
		j.Artifacts = mergeArtifacts(j.Artifacts, artifacts)
	}
	if err := a.persist(j); err != nil {
		log.Printf("save job %s: %v", id, err)
		j.Error = strings.TrimSpace(j.Error + " Could not save the latest project state: " + err.Error())
	}
	a.jobs[id] = j
}

func mergeArtifacts(old, updates []jobArtifact) []jobArtifact {
	result := append([]jobArtifact{}, old...)
	for _, newItem := range updates {
		index := -1
		for i, oldItem := range result {
			if oldItem.Path == newItem.Path {
				index = i
				break
			}
		}
		if index >= 0 {
			result[index] = newItem
		} else {
			result = append(result, newItem)
		}
	}
	return result
}

func (a *application) cancelJob(id string) (job, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	j := a.jobs[id]
	switch j.Status {
	case "queued":
		now := time.Now()
		j.Status, j.FinishedAt = "canceled", &now
	case "running":
		j.Status = "canceling"
		a.cancel()
		if err := a.persist(j); err != nil {
			log.Printf("save cancellation for job %s: %v", id, err)
			j.Error = "Cancellation requested. Could not save the latest project state: " + err.Error()
		}
		a.jobs[id] = j
		return j, nil
	case "canceling":
		return j, nil
	default:
		return job{}, errors.New("only queued and running jobs can be canceled")
	}
	if err := a.persist(j); err != nil {
		return job{}, err
	}
	a.jobs[id] = j
	return j, nil
}

func (a *application) resume(id, rerunFrom string) (job, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.stopping {
		return job{}, errors.New("Pointforge is shutting down")
	}
	j := a.jobs[id]
	switch j.Status {
	case "interrupted", "failed", "canceled":
	case "succeeded":
		if rerunFrom == "" || j.Config.Workflow != "aerial" {
			return job{}, errors.New("completed jobs can only rerun an aerial processing stage")
		}
	default:
		return job{}, errors.New("this job is already scheduled")
	}
	if rerunFrom != "" && (j.Config.Workflow != "aerial" || j.Config.Template != nil && j.Config.Template.Input == "pointCloud") {
		return job{}, errors.New("stage selection is available for aerial jobs")
	}
	if rerunFrom != "" && !slices.Contains(odmRerunStages, rerunFrom) {
		return job{}, errors.New("select a valid OpenDroneMap restart stage")
	}
	if a.artifactReaders[id] > 0 {
		return job{}, errors.New("let the project file download, preview or measurement finish before resuming")
	}
	j.Config.RerunFrom = rerunFrom
	j.Artifacts = measurementArtifacts(j)
	j.Status, j.Error, j.FinishedAt, j.StartedAt = "queued", "", nil, nil
	if err := a.persist(j); err != nil {
		return job{}, err
	}
	a.jobs[id] = j
	a.notifyWorker()
	return j, nil
}

func (a *application) stopWhenIdle() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.stopping {
		return nil
	}
	for _, j := range a.jobs {
		switch j.Status {
		case "queued", "running", "canceling":
			return errors.New("let all reconstruction jobs finish or cancel them before quitting")
		}
	}
	if len(a.artifactReaders) != 0 {
		return errors.New("let the project file operation finish before quitting")
	}
	select {
	case a.measure <- struct{}{}:
		// Hold this slot until shutdown so no new measurement or preview starts.
	default:
		return errors.New("let the measurement or preview finish before quitting")
	}
	a.stopping = true
	return nil
}

func logTail(dir string, out io.Writer) error {
	file, err := os.Open(filepath.Join(dir, "processing.log"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	const limit int64 = 96 << 10
	if info.Size() > limit {
		fmt.Fprintln(out, "Showing the most recent log entries.")
	}
	_, err = io.Copy(out, io.NewSectionReader(file, max(0, info.Size()-limit), limit))
	return err
}
