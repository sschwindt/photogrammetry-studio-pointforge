package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const desktopIdentityPath = "/_pointforge/instance"
const desktopTokenSize = 32

type desktopInstance struct {
	Host  string `json:"host"`
	Token string `json:"token"`
}

func desktopSessionPaths(workspace string) (record, handoff string, err error) {
	config, err := os.UserConfigDir()
	if err != nil {
		return "", "", err
	}
	if err := os.MkdirAll(config, 0700); err != nil {
		return "", "", err
	}
	dir := filepath.Join(config, "Pointforge.desktop-sessions")
	if err := ensurePrivateSessionDir(dir); err != nil {
		return "", "", err
	}
	key := sha256.Sum256([]byte(workspace))
	return filepath.Join(dir, hex.EncodeToString(key[:])+".json"), filepath.Join(dir, hex.EncodeToString(key[:])+".html"), nil
}

func newDesktopInstance(host string) (desktopInstance, error) {
	var token [desktopTokenSize]byte
	if _, err := rand.Read(token[:]); err != nil {
		return desktopInstance{}, err
	}
	return desktopInstance{Host: host, Token: hex.EncodeToString(token[:])}, nil
}

func (instance desktopInstance) launchURL() string {
	return "http://" + instance.Host + "/#pointforge-token=" + instance.Token
}

func (instance desktopInstance) writeBrowserHandoff(path string) error {
	url := html.EscapeString(instance.launchURL())
	page := `<!doctype html><meta charset="utf-8"><meta name="referrer" content="no-referrer">` +
		`<meta http-equiv="refresh" content="0;url=` + url + `"><title>Open Pointforge</title>` +
		`<p><a rel="noreferrer" href="` + url + `">Open Pointforge</a></p>`
	file, err := os.CreateTemp(filepath.Dir(path), ".launch-*.html")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.WriteString(page)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

func (instance desktopInstance) proof(challenge string) string {
	mac := hmac.New(sha256.New, []byte(instance.Token))
	_, _ = mac.Write([]byte(challenge))
	return hex.EncodeToString(mac.Sum(nil))
}

func (instance desktopInstance) serveIdentity(w http.ResponseWriter, r *http.Request) {
	challenge := r.URL.Query().Get("challenge")
	decoded, err := hex.DecodeString(challenge)
	if err != nil || len(decoded) != 12 {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = fmt.Fprint(w, instance.proof(challenge))
}

func reopenDesktopInstance(path, handoff string) error {
	const busy = "another Pointforge instance has this workspace open"
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("%s: %w", busy, err)
	}
	var instance desktopInstance
	if err := json.Unmarshal(data, &instance); err != nil {
		return fmt.Errorf("%s: %w", busy, err)
	}
	if !instance.valid() {
		return errors.New(busy)
	}
	if err := instance.verify(); err != nil {
		return fmt.Errorf("%s: %w", busy, err)
	}
	return openTarget(handoff)
}

func (instance desktopInstance) valid() bool {
	host, port, err := net.SplitHostPort(instance.Host)
	portNumber, portErr := strconv.ParseUint(port, 10, 16)
	decoded, tokenErr := hex.DecodeString(instance.Token)
	return err == nil && host == "127.0.0.1" && portErr == nil && portNumber > 0 && tokenErr == nil && len(decoded) == desktopTokenSize
}

func (instance desktopInstance) verify() error {
	challenge, err := randomID()
	if err != nil {
		return err
	}
	transport := &http.Transport{}
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Transport: transport, Timeout: time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	response, err := client.Get("http://" + instance.Host + desktopIdentityPath + "?challenge=" + challenge)
	if err != nil {
		return errors.New("could not reach its local server")
	}
	defer response.Body.Close()
	proof, err := io.ReadAll(io.LimitReader(response.Body, sha256.Size*2+1))
	if err != nil || response.StatusCode != http.StatusOK || !hmac.Equal(proof, []byte(instance.proof(challenge))) {
		return errors.New("could not verify its local server")
	}
	return nil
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
