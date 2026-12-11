package main

import (
	"context"
	"embed"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"
)

//go:embed web/*
var frontend embed.FS

const defaultODMImage = "opendronemap/odm:latest"

var version = "0.4.0"

func main() {
	configDir, err := os.UserConfigDir()
	if err != nil {
		configDir = "."
	}
	workspace := flag.String("workspace", filepath.Join(configDir, "Pointforge"), "job registry and default project location")
	port := flag.Int("port", 8784, "loopback HTTP port, or 0 for an automatic port")
	noBrowser := flag.Bool("no-browser", false, "start without opening the default browser")
	reportVersion := flag.Bool("version", false, "print the Pointforge version and platform")
	args := os.Args[1:]
	if runtime.GOOS == "darwin" {
		args = slices.DeleteFunc(args, func(arg string) bool { return strings.HasPrefix(arg, "-psn_") })
	}
	_ = flag.CommandLine.Parse(args)
	if *reportVersion {
		fmt.Printf("Pointforge %s (%s/%s)\n", version, runtime.GOOS, runtime.GOARCH)
		return
	}
	if err := runApp(*workspace, *port, *noBrowser); err != nil {
		showDesktopStartupError(err)
		log.Fatal(err)
	}
}

func runApp(workspace string, port int, noBrowser bool) error {
	workspace, err := filepath.Abs(workspace)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(workspace, 0700); err != nil {
		return fmt.Errorf("create app workspace: %w", err)
	}
	lock, err := os.OpenFile(filepath.Join(workspace, ".pointforge.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return fmt.Errorf("open workspace lock: %w", err)
	}
	defer lock.Close()
	owned, err := tryWorkspaceLock(lock)
	if err != nil {
		return fmt.Errorf("lock workspace: %w", err)
	}
	instancePath := filepath.Join(workspace, ".pointforge-instance.json")
	if !owned {
		if noBrowser {
			return errors.New("another Pointforge instance has this workspace open")
		}
		return reopenDesktopInstance(instancePath)
	}

	listener, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return fmt.Errorf("start local Pointforge server: %w", err)
	}
	defer listener.Close()
	app, err := newApp(workspace)
	if err != nil {
		return err
	}
	ui, err := fs.Sub(frontend, "web")
	if err != nil {
		return err
	}
	host := listener.Addr().String()
	id, err := randomID()
	if err != nil {
		return err
	}
	instance := desktopInstance{Host: host, ID: id}
	if err := writeJSONFile(instancePath, instance); err != nil {
		return fmt.Errorf("save desktop instance: %w", err)
	}
	defer os.Remove(instancePath)
	staticUI := http.NewServeMux()
	staticUI.Handle("/", http.FileServer(http.FS(ui)))
	staticUI.HandleFunc("GET "+desktopIdentityPath, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprint(w, instance.ID)
	})
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	server := &http.Server{
		Handler:           app.routes(host, staticUI, stop),
		BaseContext:       func(net.Listener) context.Context { return ctx },
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       45 * time.Second,
		MaxHeaderBytes:    32 << 10,
	}
	workerDone := make(chan struct{})
	shutdownDone := make(chan struct{})
	go func() {
		defer close(workerDone)
		app.work(ctx)
	}()
	defer func() {
		stop()
		<-shutdownDone
		<-workerDone
	}()
	go func() {
		defer close(shutdownDone)
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdown); err != nil {
			_ = server.Close()
		}
	}()

	url := "http://" + host + "/"
	fmt.Printf("Pointforge is running at %s\nKeep Pointforge running while jobs run. Press Ctrl+C to exit from this terminal.\n", url)
	if !noBrowser {
		if err := openTarget(url); err != nil {
			log.Printf("Open %s in your browser: %v", url, err)
		}
	}
	err = server.Serve(listener)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func openTarget(target string) error {
	var executable string
	var args []string
	switch runtime.GOOS {
	case "windows":
		executable = "rundll32.exe"
		args = []string{"url.dll,FileProtocolHandler", target}
		if filepath.IsAbs(target) {
			executable = "explorer.exe"
			args = []string{target}
		}
	case "darwin":
		executable, args = "/usr/bin/open", []string{target}
	default:
		executable, args = "xdg-open", []string{target}
	}
	return startDesktopCommand(executable, args...)
}
