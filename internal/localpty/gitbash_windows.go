package localpty

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// GitBashPath only inspects files. Never probe an executable by running it,
// and never substitute another installation for a stale explicit choice.
func GitBashPath(explicit string) string {
	return findGitBash(explicit, registeredGitRoots, commonGitRoots, installedGitRoots)
}

func findGitBash(explicit string, sources ...func() []string) string {
	if explicit != "" {
		path := filepath.Clean(explicit)
		if validGitBash(path) {
			return path
		}
		return ""
	}
	for _, roots := range sources {
		for _, root := range roots() {
			path := filepath.Join(root, "bin", "bash.exe")
			if validGitBash(path) {
				return path
			}
		}
	}
	return ""
}

func validGitBash(path string) bool {
	root := filepath.Dir(filepath.Dir(path))
	if !filepath.IsAbs(path) || !strings.EqualFold(path, filepath.Join(root, "bin", "bash.exe")) {
		return false
	}
	// Git's bin launcher, its MSYS runtime and Git-specific layout must
	// belong to the same installation, including for PortableGit.
	for _, name := range []string{"bin/bash.exe", "cmd/git.exe", "usr/bin/bash.exe", "usr/bin/msys-2.0.dll", "etc/profile"} {
		info, err := os.Stat(filepath.Join(root, name))
		if err != nil || !info.Mode().IsRegular() {
			return false
		}
	}
	return true
}

func registeredGitRoots() []string {
	var roots []string
	for _, hive := range []registry.Key{registry.CURRENT_USER, registry.LOCAL_MACHINE} {
		for _, view := range []uint32{registry.WOW64_64KEY, registry.WOW64_32KEY} {
			k, err := registry.OpenKey(hive, `SOFTWARE\GitForWindows`, registry.QUERY_VALUE|view)
			if err != nil {
				continue
			}
			root, _, err := k.GetStringValue("InstallPath")
			k.Close()
			if err == nil && filepath.IsAbs(root) {
				roots = append(roots, root)
			}
		}
	}
	return roots
}

func commonGitRoots() []string {
	var roots []string
	for _, id := range []*windows.KNOWNFOLDERID{windows.FOLDERID_ProgramFiles, windows.FOLDERID_ProgramFilesX86, windows.FOLDERID_LocalAppData} {
		if dir, err := windows.KnownFolderPath(id, 0); err == nil {
			if id == windows.FOLDERID_LocalAppData {
				dir = filepath.Join(dir, "Programs")
			}
			roots = append(roots, filepath.Join(dir, "Git"))
		}
	}
	return roots
}

func installedGitRoots() []string {
	git, err := exec.LookPath("git.exe")
	if err != nil || !filepath.IsAbs(git) {
		return nil
	}
	if resolved, err := filepath.EvalSymlinks(git); err == nil {
		git = resolved
	}
	// Git can be exposed via cmd, bin or a toolchain's bin directory.
	dir := filepath.Dir(git)
	root := filepath.Dir(dir)
	switch strings.ToLower(filepath.Base(dir)) {
	case "cmd":
		return []string{root}
	case "bin":
		return []string{root, filepath.Dir(root)}
	}
	return nil
}

// Git's login profile honors CHERE_INVOKING to keep CreateProcess's cwd.
// Preserve the inherited environment (including Windows drive entries)
// and replace any case variant only in the child's Unicode block.
func gitBashEnv() *uint16 {
	var block []uint16
	env := slices.DeleteFunc(os.Environ(), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return strings.EqualFold(name, "CHERE_INVOKING")
	})
	env = append(env, "CHERE_INVOKING=1")
	slices.SortFunc(env, func(a, b string) int {
		keyA, _, _ := strings.Cut(a, "=")
		keyB, _, _ := strings.Cut(b, "=")
		return strings.Compare(strings.ToUpper(keyA), strings.ToUpper(keyB))
	})
	for _, entry := range env {
		value, _ := windows.UTF16FromString(entry)
		block = append(block, value...)
	}
	block = append(block, 0)
	return &block[0]
}

// StartGitBash runs only the installation's bin launcher, inside ConPTY.
func StartGitBash(path, dir string, cols, rows int) (*Shell, error) {
	if !validGitBash(path) {
		return nil, os.ErrInvalid
	}
	if err := checkDir(dir); err != nil {
		return nil, err
	}
	return startWithEnv(path, []string{"--login", "-i"}, dir, cols, rows, gitBashEnv())
}
