package companion

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf16"
)

// firewallRule is the inbound rule that lets TVs reach this program: on
// any network profile, as Windows 11 takes a new network for a public
// one, but only from the local subnet (#336). Windows asks about a
// program the first time it listens only if no rule names it, and the
// rule it then adds covers private networks alone; a dismissed prompt
// leaves block rules, which win over any allow rule.
const firewallRule = "MyDouyin 客厅伴侣"

// FirewallAllowed reports whether Windows Firewall lets TVs reach this
// program: firewallRule is there, and no inbound block rule names it.
// It needs no administrator rights.
func FirewallAllowed(ctx context.Context) (bool, error) {
	exe, err := os.Executable()
	if err != nil {
		return false, err
	}
	out, err := runPowerShell(ctx, fmt.Sprintf(`$exe = %s
$rules = @(Get-NetFirewallApplicationFilter -Program $exe -ErrorAction SilentlyContinue | Get-NetFirewallRule | Where-Object { $_.Direction -eq 'Inbound' -and $_.Enabled -eq 'True' })
if ($rules | Where-Object { $_.Action -eq 'Block' }) { 'blocked' }
elseif ($rules | Where-Object { $_.Action -eq 'Allow' -and $_.DisplayName -eq %s }) { 'allowed' }
else { 'missing' }`, psQuote(exe), psQuote(firewallRule)))
	if err != nil {
		return false, err
	}
	switch out {
	case "allowed":
		return true, nil
	case "blocked", "missing":
		return false, nil
	}
	return false, fmt.Errorf("companion: firewall check: %s", out)
}

// errFirewallDeclined is a UAC prompt the user said no to.
var errFirewallDeclined = errors.New("没有获得管理员授权")

// AllowFirewall adds firewallRule for this program, and removes the
// inbound block rules that name it, from a PowerShell run as
// administrator: Windows shows its UAC prompt for it.
func AllowFirewall(ctx context.Context) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	admin := fmt.Sprintf(`$ErrorActionPreference = 'Stop'
try {
  $exe = %s
  Get-NetFirewallApplicationFilter -Program $exe -ErrorAction SilentlyContinue | Get-NetFirewallRule | Where-Object { $_.Direction -eq 'Inbound' -and $_.Action -eq 'Block' } | Remove-NetFirewallRule
  Get-NetFirewallRule -DisplayName %s -ErrorAction SilentlyContinue | Remove-NetFirewallRule
  New-NetFirewallRule -DisplayName %s -Direction Inbound -Action Allow -Program $exe -Profile Any -RemoteAddress LocalSubnet | Out-Null
  exit 0
} catch { exit 1 }`, psQuote(exe), psQuote(firewallRule), psQuote(firewallRule))
	out, err := runPowerShell(ctx, fmt.Sprintf(`try {
  $p = Start-Process -FilePath %s -Verb RunAs -WindowStyle Hidden -Wait -PassThru -ArgumentList '-NoProfile','-NonInteractive','-ExecutionPolicy','Bypass','-EncodedCommand','%s'
  'exit ' + $p.ExitCode
} catch { 'declined' }`, psQuote(powerShellPath()), encodePowerShell(admin)))
	if err != nil {
		return err
	}
	switch out {
	case "exit 0":
		return nil
	case "declined":
		return errFirewallDeclined
	}
	return fmt.Errorf("companion: adding the firewall rule: %s", out)
}

func powerShellPath() string {
	return filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
}

// runPowerShell runs script with no window and returns the last line it
// printed.
func runPowerShell(ctx context.Context, script string) (string, error) {
	cmd := exec.CommandContext(ctx, powerShellPath(), "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
		"-EncodedCommand", encodePowerShell(script))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
	out, err := cmd.Output()
	lines := strings.Split(strings.TrimSpace(string(bytes.ReplaceAll(out, []byte("\r"), nil))), "\n")
	if last := strings.TrimSpace(lines[len(lines)-1]); last != "" {
		return last, nil
	}
	if err != nil {
		return "", fmt.Errorf("companion: PowerShell: %w", err)
	}
	return "", errors.New("companion: PowerShell printed nothing")
}

// psQuote is s as a single-quoted PowerShell string.
func psQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

func encodePowerShell(script string) string {
	u := utf16.Encode([]rune(script))
	b := make([]byte, 2*len(u))
	for i, r := range u {
		b[2*i], b[2*i+1] = byte(r), byte(r>>8)
	}
	return base64.StdEncoding.EncodeToString(b)
}
