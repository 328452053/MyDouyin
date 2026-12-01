//go:build windows

package media

import (
	"bufio"
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

// hevcProductID is "HEVC Video Extensions from Device Manufacturer", the free
// Store listing of Microsoft's HEVC decoder.
const hevcProductID = "9N4WGH0Z6VHQ"

const hevcInstalledScript = `if (Get-AppxPackage -Name 'Microsoft.HEVCVideoExtension*') { 'installed' } else { 'missing' }`

// hevcAddScript deploys a downloaded package. AppX deployment needs neither
// the Store nor the Windows Update service.
const hevcAddScript = `$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
try { Add-AppxPackage -Path %s; 'done' } catch { 'error 0x{0:X8}' -f $_.Exception.HResult }
`

// hevcStoreScript asks the Store's own AppInstallManager to install the
// product, for when the download above fails. It prints progress N, then done
// or error CODE.
const hevcStoreScript = `$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
try {
  $id = '` + hevcProductID + `'
  Add-Type -AssemblyName System.Runtime.WindowsRuntime
  $asTask = ([System.WindowsRuntimeSystemExtensions].GetMethods() | Where-Object { $_.Name -eq 'AsTask' -and $_.GetParameters().Count -eq 1 -and $_.GetParameters()[0].ParameterType.Name -eq 'IAsyncOperation` + "`" + `1' })[0]
  function Await($op, [Type]$t) { $task = $asTask.MakeGenericMethod($t).Invoke($null, @($op)); $task.Wait(-1) | Out-Null; $task.Result }
  $null = [Windows.ApplicationModel.Store.Preview.InstallControl.AppInstallManager, Windows.ApplicationModel.Store.Preview, ContentType = WindowsRuntime]
  $m = New-Object Windows.ApplicationModel.Store.Preview.InstallControl.AppInstallManager
  if (-not (Await ($m.GetIsAppAllowedToInstallAsync($id)) ([bool]))) { 'error notallowed'; exit 1 }
  $items = Await ($m.StartProductInstallAsync($id, '', 'MyDouyin', '', $null)) ([System.Collections.Generic.IReadOnlyList[Windows.ApplicationModel.Store.Preview.InstallControl.AppInstallItem]])
  if ($items.Count -eq 0) { 'error noitems'; exit 1 }
  $deadline = (Get-Date).AddMinutes(10)
  while ((Get-Date) -lt $deadline) {
    $active = $false; $completed = $false; $last = ''; $pct = 0
    foreach ($it in $items) {
      $st = $it.GetCurrentStatus()
      switch ($st.InstallState.ToString()) {
        'Completed' { $completed = $true }
        'Error' { $last = '0x{0:X8}' -f $st.ErrorCode.HResult }
        'Canceled' { $last = 'canceled' }
        default { $active = $true; $pct = [Math]::Max($pct, [int]$st.PercentComplete) }
      }
    }
    if (-not $active) {
      if ($completed) { 'done'; exit 0 }
      "error $last"; exit 1
    }
    "progress $pct"
    Start-Sleep -Milliseconds 500
  }
  'error timeout'; exit 1
} catch {
  'error 0x{0:X8}' -f $_.Exception.HResult; exit 1
}
`

// InstallHEVC installs Microsoft's free HEVC Video Extension and reports its
// progress (0-100). already is true when it was installed before, in which
// case a decode failure has some other cause.
//
// It downloads the package the Store would fetch straight from Microsoft's
// CDN and deploys it, so it works where the Store does not (Windows Update
// disabled, LTSC, Store blocked by policy); the Store install is the
// fallback.
func InstallHEVC(ctx context.Context, progress func(int)) (already bool, err error) {
	if progress == nil {
		progress = func(int) {}
	}
	if res, _ := runPowerShell(ctx, hevcInstalledScript, nil); res == "installed" {
		return true, nil
	}
	downloadErr := sideloadHEVC(ctx, progress)
	if downloadErr == nil {
		return false, nil
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	res, err := runPowerShell(ctx, hevcStoreScript, progress)
	if res == "done" {
		return false, nil
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if err == nil {
		err = fmt.Errorf("Store: %s", strings.TrimPrefix(res, "error "))
	}
	return false, fmt.Errorf("media: HEVC install failed: %v; %v", downloadErr, err)
}

// sideloadHEVC downloads the newest HEVC package this Windows can run from
// Microsoft's CDN, checks it, and deploys it.
func sideloadHEVC(ctx context.Context, progress func(int)) error {
	client := &http.Client{}
	build := uint16(windows.RtlGetVersion().BuildNumber)
	f, err := resolveStorePackage(ctx, client, hevcProductID, build)
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "mydouyin-hevc-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, f.Name+".appxbundle")
	if err := downloadStoreFile(ctx, client, f, path, func(p int) { progress(p * 9 / 10) }); err != nil {
		return err
	}
	res, err := runPowerShell(ctx, fmt.Sprintf(hevcAddScript, "'"+strings.ReplaceAll(path, "'", "''")+"'"), nil)
	if err != nil {
		return err
	}
	if res != "done" {
		return fmt.Errorf("media: Add-AppxPackage %s: %s", f.Name, strings.TrimPrefix(res, "error "))
	}
	progress(100)
	return nil
}

// runPowerShell runs script in a hidden window, passes its "progress N"
// lines on, and returns its last other line.
func runPowerShell(ctx context.Context, script string, progress func(int)) (string, error) {
	ps := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	cmd := exec.CommandContext(ctx, ps, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
		"-EncodedCommand", encodePowerShell(script))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
	out, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("media: start PowerShell: %w", err)
	}
	result := ""
	sc := bufio.NewScanner(out)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if pct, ok := strings.CutPrefix(line, "progress "); ok {
			if n, err := strconv.Atoi(pct); err == nil && progress != nil {
				progress(n)
			}
			continue
		}
		if line != "" && !strings.HasPrefix(line, "#< CLIXML") && !strings.HasPrefix(line, "<Objs") {
			result = line
		}
	}
	waitErr := cmd.Wait()
	if result == "" {
		return "", fmt.Errorf("media: PowerShell exited without a result: %v", waitErr)
	}
	return result, nil
}

func encodePowerShell(script string) string {
	u := utf16.Encode([]rune(script))
	b := make([]byte, 2*len(u))
	for i, r := range u {
		b[2*i], b[2*i+1] = byte(r), byte(r>>8)
	}
	return base64.StdEncoding.EncodeToString(b)
}
