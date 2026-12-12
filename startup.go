package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

const startupTaskName = "k3s-tray"

// IsStartupEnabled checks whether either the elevated logon Scheduled Task
// or a Startup folder shortcut exists.
func IsStartupEnabled() bool {
	cmd := exec.Command("schtasks.exe", "/Query", "/TN", startupTaskName)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	if cmd.Run() == nil {
		return true
	}
	_, err := os.Stat(startupShortcutPath())
	return err == nil
}

func startupShortcutPath() string {
	return filepath.Join(os.Getenv("APPDATA"), "Microsoft", "Windows", "Start Menu", "Programs", "Startup", "k3s-tray.lnk")
}

// EnableStartup registers an elevated logon Scheduled Task (so k3s-tray runs
// with Administrator privileges for K3s symlinks without a UAC prompt).
// Falls back to a Startup folder shortcut if schtasks fails.
func EnableStartup(args []string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	exe, _ = filepath.Abs(exe)

	tr := fmt.Sprintf(`"%s"`, exe)
	if len(args) > 0 {
		tr += " " + strings.Join(args, " ")
	}

	cmd := exec.Command("schtasks.exe",
		"/Create", "/F",
		"/TN", startupTaskName,
		"/SC", "ONLOGON",
		"/RL", "HIGHEST",
		"/TR", tr,
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	if err := cmd.Run(); err == nil {
		return nil
	}

	// Fallback: create Startup folder shortcut via PowerShell
	lnk := startupShortcutPath()
	ps := fmt.Sprintf(`$s=(New-Object -COM WScript.Shell).CreateShortcut('%s');$s.TargetPath='%s';$s.Arguments='%s';$s.WorkingDirectory='%s';$s.Save()`,
		strings.ReplaceAll(lnk, "'", "''"),
		strings.ReplaceAll(exe, "'", "''"),
		strings.ReplaceAll(strings.Join(args, " "), "'", "''"),
		strings.ReplaceAll(filepath.Dir(exe), "'", "''"),
	)
	pCmd := exec.Command("powershell.exe", "-NoProfile", "-WindowStyle", "Hidden", "-Command", ps)
	pCmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	return pCmd.Run()
}

// DisableStartup removes both the Scheduled Task and any Startup folder shortcut.
func DisableStartup() {
	cmd := exec.Command("schtasks.exe", "/Delete", "/F", "/TN", startupTaskName)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	_ = cmd.Run()
	_ = os.Remove(startupShortcutPath())
}

func openWithDefaultApp(path string) {
	cmd := exec.Command("cmd.exe", "/C", "start", "", path)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	_ = cmd.Start()
}
