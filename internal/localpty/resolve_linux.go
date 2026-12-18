// Package localpty runs an interactive Linux terminal session per local tab.
package localpty

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// Resolve fills in missing settings. A fallback is allowed only for the
// account shell, never for an explicit choice.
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

	// Read the local account database directly, including in CGO-free builds.
	// Neither PATH nor an inherited SHELL selects the program to execute.
	f, err := os.Open("/etc/passwd")
	if err == nil {
		shell = accountShell(f, os.Getuid())
		f.Close()
	}
	return resolveDefault(shell, dir)
}

func accountShell(r io.Reader, uid int) string {
	id := strconv.Itoa(uid)
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		fields := strings.Split(scanner.Text(), ":")
		if len(fields) == 7 && fields[2] == id {
			return fields[6]
		}
	}
	return ""
}

func resolveDefault(shell, dir string) (string, string, string, error) {
	switch filepath.Base(shell) {
	case "false", "nologin":
	default:
		if checkShell(shell) == nil {
			return shell, dir, "", nil
		}
	}
	for _, path := range []string{"/bin/bash", "/bin/sh"} {
		if checkShell(path) == nil {
			return path, dir, "Account shell unavailable, using " + path, nil
		}
	}
	return "", "", "", errors.New("no usable local shell")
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
	if err := syscall.Access(dir, 1); err != nil { // X_OK (search)
		return fmt.Errorf("local working directory: %w", err)
	}
	return nil
}
