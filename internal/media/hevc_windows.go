//go:build windows

package media

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"unicode/utf16"
)

// ErrStoreServiceOff reports that the Store could not install anything
// because the Windows Update service is disabled or will not start.
var ErrStoreServiceOff = errors.New("media: Windows Update service is off, so the Store cannot install apps")

// hevcInstallScript installs "HEVC Video Extensions from Device Manufacturer"
// (9N4WGH0Z6VHQ, free) through the Store's own AppInstallManager, the API
// winget's msstore source ends in. Calling it directly skips winget, which is
// missing on some machines and whose older builds fail the Store's certificate
// pinning (0x8A15005E). It prints one line per state: installed, progress N,
// done, or error CODE.
const hevcInstallScript = `$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
try {
  if (Get-AppxPackage -Name 'Microsoft.HEVCVideoExtension*') { 'installed'; exit 0 }
  $id = '9N4WGH0Z6VHQ'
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

// InstallHEVC installs Microsoft's free HEVC Video Extension and reports the
// download progress (0-100). already is true when it was installed before,
// in which case a decode failure has some other cause.
func InstallHEVC(ctx context.Context, progress func(int)) (already bool, err error) {
	ps := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	cmd := exec.CommandContext(ctx, ps, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
		"-EncodedCommand", encodePowerShell(hevcInstallScript))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
	out, err := cmd.StdoutPipe()
	if err != nil {
		return false, err
	}
	if err := cmd.Start(); err != nil {
		return false, fmt.Errorf("media: start PowerShell: %w", err)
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
		if line == "installed" || line == "done" || strings.HasPrefix(line, "error ") {
			result = line
		}
	}
	waitErr := cmd.Wait()
	switch {
	case result == "installed":
		return true, nil
	case result == "done":
		return false, nil
	case ctx.Err() != nil:
		return false, ctx.Err()
	}
	code, _ := strings.CutPrefix(result, "error ")
	switch code {
	case "0x8007041D", "0x80070422": // service request timeout, service disabled
		return false, ErrStoreServiceOff
	case "":
		return false, fmt.Errorf("media: HEVC install exited without a result: %v", waitErr)
	}
	return false, fmt.Errorf("media: HEVC install failed (%s)", code)
}

func encodePowerShell(script string) string {
	u := utf16.Encode([]rune(script))
	b := make([]byte, 2*len(u))
	for i, r := range u {
		b[2*i], b[2*i+1] = byte(r), byte(r>>8)
	}
	return base64.StdEncoding.EncodeToString(b)
}
