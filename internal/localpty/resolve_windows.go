package localpty

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"golang.org/x/sys/windows"
)

func defaultShell(dir string) (string, string, string, error) {
	programs, _ := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	pwsh, _ := exec.LookPath("pwsh.exe")
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return "", "", "", err
	}
	return firstShell(dir,
		filepath.Join(programs, "PowerShell", "7", "pwsh.exe"), pwsh,
		filepath.Join(system, "WindowsPowerShell", "v1.0", "powershell.exe"),
		filepath.Join(system, "cmd.exe"))
}

func firstShell(dir string, candidates ...string) (string, string, string, error) {
	for _, path := range candidates {
		if checkShell(path) == nil {
			return path, dir, "", nil
		}
	}
	return "", "", "", errors.New("no usable local shell")
}

func checkDir(dir string) error {
	if !filepath.IsAbs(dir) {
		return errors.New("local working directory must be an absolute path")
	}
	info, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("local working directory: %w", err)
	}
	if !info.IsDir() {
		return errors.New("local working directory is not a directory")
	}
	return nil
}
