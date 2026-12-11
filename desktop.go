package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const desktopIdentityPath = "/_pointforge/instance"

type desktopInstance struct {
	Host string `json:"host"`
	ID   string `json:"id"`
}

func reopenDesktopInstance(path string) error {
	const busy = "another Pointforge instance has this workspace open"
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("%s: %w", busy, err)
	}
	var instance desktopInstance
	if err := json.Unmarshal(data, &instance); err != nil {
		return fmt.Errorf("%s: %w", busy, err)
	}
	host, _, err := net.SplitHostPort(instance.Host)
	if err != nil || host != "127.0.0.1" || len(instance.ID) != 24 {
		return errors.New(busy)
	}
	url := "http://" + instance.Host
	transport := &http.Transport{}
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Transport: transport, Timeout: time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	response, err := client.Get(url + desktopIdentityPath)
	if err != nil {
		return fmt.Errorf("%s: could not reach its local server", busy)
	}
	defer response.Body.Close()
	token, err := io.ReadAll(io.LimitReader(response.Body, int64(len(instance.ID)+1)))
	if err != nil || response.StatusCode != http.StatusOK || string(token) != instance.ID {
		return fmt.Errorf("%s: could not verify its local server", busy)
	}
	return openTarget(url + "/")
}

func showDesktopStartupError(err error) {
	if runtime.GOOS != "darwin" {
		return
	}
	executable, pathErr := os.Executable()
	if pathErr != nil {
		return
	}
	dir := filepath.Dir(executable)
	contents := filepath.Dir(dir)
	if filepath.Base(dir) != "MacOS" || filepath.Base(contents) != "Contents" || filepath.Ext(filepath.Dir(contents)) != ".app" {
		return
	}
	const script = `on run argv
	display alert "Pointforge could not start" message (item 1 of argv) as critical
end run`
	_ = exec.Command("/usr/bin/osascript", "-e", script, err.Error()).Run()
}

func startDesktopCommand(executable string, args ...string) error {
	cmd := exec.Command(executable, args...)
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() {
		if err := cmd.Wait(); err != nil {
			log.Printf("launch %s: %v", executable, err)
		}
	}()
	return nil
}

func pickPath(ctx context.Context, kind, title string) (string, error) {
	if title == "" {
		title = "Select a " + kind
	}
	switch runtime.GOOS {
	case "windows":
		return windowsPick(ctx, kind, title)
	case "darwin":
		program := `on run argv
	set promptText to item 2 of argv
	try
		if item 1 of argv is "directory" then
			return POSIX path of (choose folder with prompt promptText)
		else
			return POSIX path of (choose file with prompt promptText)
		end if
	on error number -128
		return ""
	end try
end run`
		return runPicker(exec.CommandContext(ctx, "/usr/bin/osascript", "-e", program, kind, title), 0)
	default:
		return linuxPicker(ctx, kind, title)
	}
}

func linuxPicker(ctx context.Context, kind, title string) (string, error) {
	zenityArgs := []string{"--file-selection", "--title=" + title}
	kdialogMode := "--getopenfilename"
	if kind == "directory" {
		zenityArgs = append(zenityArgs, "--directory")
		kdialogMode = "--getexistingdirectory"
	}
	if strings.Contains(strings.ToLower(os.Getenv("XDG_CURRENT_DESKTOP")), "kde") {
		if executable, err := exec.LookPath("kdialog"); err == nil {
			return runPicker(exec.CommandContext(ctx, executable, "--title", title, kdialogMode, ":pointforge"), 1)
		}
	}
	if executable, err := exec.LookPath("zenity"); err == nil {
		return runPicker(exec.CommandContext(ctx, executable, zenityArgs...), 1)
	}
	if executable, err := exec.LookPath("kdialog"); err == nil {
		return runPicker(exec.CommandContext(ctx, executable, "--title", title, kdialogMode, ":pointforge"), 1)
	}
	return "", errors.New("install Zenity or KDialog for the desktop picker, or enter the path directly")
}

func windowsPick(ctx context.Context, kind, title string) (string, error) {
	const script = `
[Console]::OutputEncoding = [System.Text.UTF8Encoding]::new($false)
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Windows.Forms
$owner = New-Object System.Windows.Forms.Form
$owner.TopMost = $true
$owner.ShowInTaskbar = $false
$owner.Opacity = 0
$owner.Show()
$owner.Activate()
try {
	if ($env:POINTFORGE_PICK_KIND -eq 'directory') {
		$dialog = New-Object System.Windows.Forms.FolderBrowserDialog
		$dialog.Description = $env:POINTFORGE_PICK_TITLE
		if ($dialog.ShowDialog($owner) -eq [System.Windows.Forms.DialogResult]::OK) {
			[Console]::Write($dialog.SelectedPath)
		}
	} else {
		$dialog = New-Object System.Windows.Forms.OpenFileDialog
		$dialog.Title = $env:POINTFORGE_PICK_TITLE
		$dialog.CheckFileExists = $true
		if ($dialog.ShowDialog($owner) -eq [System.Windows.Forms.DialogResult]::OK) {
			[Console]::Write($dialog.FileName)
		}
	}
} finally {
	if ($null -ne $dialog) { $dialog.Dispose() }
	$owner.Dispose()
}`
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-STA", "-Command", script)
	cmd.Env = append(os.Environ(), "POINTFORGE_PICK_KIND="+kind, "POINTFORGE_PICK_TITLE="+title)
	hideChildConsole(cmd)
	return runPicker(cmd, 0)
}

func runPicker(cmd *exec.Cmd, canceledExit int) (string, error) {
	output, err := cmd.Output()
	if err == nil {
		return strings.TrimRight(string(output), "\r\n"), nil
	}
	var exit *exec.ExitError
	if canceledExit != 0 && errors.As(err, &exit) && exit.ExitCode() == canceledExit && len(exit.Stderr) == 0 {
		return "", nil
	}
	return "", fmt.Errorf("desktop picker unavailable, enter the path directly: %w", err)
}
