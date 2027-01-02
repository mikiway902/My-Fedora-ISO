package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/windows/registry"
)

func installPath() (string, error) {
	dir, err := os.UserCacheDir()
	return filepath.Join(dir, "Programs", "My Fedora", "My Fedora.exe"), err
}

func installLauncher(exe string) error {
	// Pass the path as data, never as part of the PowerShell program.
	const script = `$ErrorActionPreference='Stop'
 $path=Join-Path ([Environment]::GetFolderPath('Programs')) 'My Fedora.lnk'
 $link=(New-Object -ComObject WScript.Shell).CreateShortcut($path)
 $link.TargetPath=$env:MY_FEDORA_EXE
 $link.WorkingDirectory=Split-Path $env:MY_FEDORA_EXE
 $link.Save()`
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script)
	cmd.Env = append(os.Environ(), "MY_FEDORA_EXE="+exe)
	prepareCommand(cmd)
	return cmd.Run()
}
func setStartup(exe string, on bool) error {
	key, _, err := registry.CreateKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Run`, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer key.Close()
	if on {
		return key.SetStringValue("My Fedora", `"`+exe+`" --background`)
	}
	err = key.DeleteValue("My Fedora")
	if err == registry.ErrNotExist {
		return nil
	}
	return err
}
func trayHost() bool { return true }

func prepareCommand(cmd *exec.Cmd)                 { cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true} }
func appImageLauncher(exe, id, title string) error { return os.ErrInvalid }
func (t target) discordShortcut() error            { return os.ErrInvalid }

func systemNotice(message string) {
	// No application-provided text is evaluated as PowerShell.
	const script = `Add-Type -AssemblyName System.Windows.Forms
    $n = New-Object System.Windows.Forms.NotifyIcon
    try {
        $n.Icon = [System.Drawing.SystemIcons]::Information
        $n.Visible = $true
        $n.ShowBalloonTip(5000, 'My Fedora', $env:MY_FEDORA_NOTICE, [System.Windows.Forms.ToolTipIcon]::Info)
        Start-Sleep -Seconds 6
    } finally { $n.Dispose() }`
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script)
	cmd.Env = append(os.Environ(), "MY_FEDORA_NOTICE="+message)
	prepareCommand(cmd)
	_ = cmd.Run()
}
