// Package localpty runs an interactive terminal session per local tab.
package localpty

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

// Resolve fills in missing settings. Never fall back from an explicit choice.
func Resolve(shell, dir string) (path, workdir, warning string, err error) {
	if dir == "" {
		dir, err = os.UserHomeDir()
		if err != nil {
			return "", "", "", err
		}
	}
	if err := checkDir(dir); err != nil {
		return "", "", "", err
	}
	if shell != "" {
		return shell, dir, "", checkShell(shell)
	}
	return defaultShell(dir)
}

func checkShell(path string) error {
	if !filepath.IsAbs(path) {
		return errors.New("local shell must be an absolute path")
	}
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("local shell: %w", err)
	}
	if !info.Mode().IsRegular() {
		return errors.New("local shell must be an executable file")
	}
	if _, err := exec.LookPath(path); err != nil {
		return fmt.Errorf("local shell: %w", err)
	}
	return nil
}

// Start runs the resolved executable directly, without any arguments.
func Start(path, workdir string, cols, rows int) (*Shell, error) {
	return StartArgs(path, nil, workdir, cols, rows)
}

// StartArgs runs the chosen program with the supplied arguments, without
// invoking an intermediate command interpreter.
func StartArgs(path string, args []string, workdir string, cols, rows int) (*Shell, error) {
	if err := checkShell(path); err != nil {
		return nil, err
	}
	if err := checkDir(workdir); err != nil {
		return nil, err
	}
	return start(path, args, workdir, cols, rows)
}
