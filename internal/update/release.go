// Package update checks public Hoptern releases and verifies packages for manual installation.
package update

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
)

const (
	project = "https://github.com/jacketzc/Hoptern"
	latest  = "https://api.github.com/repos/jacketzc/Hoptern/releases/latest"
	sums    = "SHA256SUMS"
)

var (
	ErrRelease  = errors.New("invalid or unsupported release")
	ErrPackage  = errors.New("package missing or not uploaded")
	ErrSource   = errors.New("invalid release asset source")
	ErrChecksum = errors.New("missing, invalid or conflicting SHA-256")
	ErrLength   = errors.New("incorrect download length")
	ErrCache    = errors.New("cannot access update cache")
	ErrNetwork  = errors.New("GitHub request failed")
	ErrTimeout  = errors.New("GitHub request timed out")
	ErrLimited  = errors.New("GitHub rate limit, try again later")
	ErrDeferred = errors.New("automatic check deferred")
	ErrStore    = errors.New("cannot save update preferences")
)

// Same numeric limits and RC ordering as scripts/release.py.
var versionRE = regexp.MustCompile("^(0|[1-9][0-9]{0,4})[.](0|[1-9][0-9]{0,4})[.](0|[1-9][0-9]{0,4})(?:-rc[.]([1-9][0-9]{0,4}))?$")

func parseVersion(s string) (uint64, bool) {
	parts := versionRE.FindStringSubmatch(strings.TrimPrefix(s, "v"))
	if parts == nil {
		return 0, false
	}
	var v uint64
	for i, part := range parts[1:] {
		n, _ := strconv.Atoi(part)
		if n > 65535 || i == 3 && n == 65535 {
			return 0, false
		}
		if part == "" {
			n = 65535
		}
		v = v<<16 | uint64(n)
	}
	return v, true
}

type Kind string

const (
	Installed Kind = "installed"
	Portable  Kind = "portable"
)

func Detect(exe string) Kind {
	file := filepath.Join(filepath.Dir(exe), "hoptern.package")
	if info, err := os.Lstat(file); err == nil && info.Mode().IsRegular() && info.Size() <= 32 {
		b, err := os.ReadFile(file)
		k := Kind(strings.TrimSpace(string(b)))
		if err == nil && (k == Installed || k == Portable) {
			return k
		}
	}
	return ""
}

func packageName(platform, version string, k Kind) string {
	switch platform {
	case "windows":
		if k == Installed {
			return "Hoptern-" + version + "-x64-Setup.exe"
		}
		if k == Portable {
			return "Hoptern-" + version + "-windows-x64.zip"
		}
	case "linux":
		if k == Installed {
			return "hoptern_" + version + "_amd64.deb"
		}
		if k == Portable {
			return "hoptern-" + version + "-linux-amd64.tar.gz"
		}
	}
	return ""
}

type asset struct {
	Name   string
	State  string
	Size   int64
	Digest string
	URL    string `json:"browser_download_url"`
}

type Release struct {
	tag, body string
	assets    []asset
}

func (r *Release) Version() string    { return strings.TrimPrefix(r.tag, "v") }
func (r *Release) Page() string       { return project + "/releases/tag/" + r.tag }
func (r *Release) Name(k Kind) string { return packageName(runtime.GOOS, r.Version(), k) }
func (r *Release) Package(k Kind) (int64, error) {
	a, err := r.asset(r.Name(k))
	return a.Size, err
}

func (r *Release) asset(name string) (asset, error) {
	var a asset
	for _, x := range r.assets {
		if name == "" || x.Name != name {
			continue
		}
		if a.Name != "" || x.State != "uploaded" || x.Size <= 0 || x.Size > 2<<30 {
			return asset{}, ErrPackage
		}
		if x.URL != project+"/releases/download/"+r.tag+"/"+name {
			return asset{}, ErrSource
		}
		a = x
	}
	if a.Name == "" {
		return asset{}, ErrPackage
	}
	return a, nil
}

func decodeRelease(data []byte, current string) (*Release, error) {
	var raw struct {
		Tag               string `json:"tag_name"`
		Body              string
		Draft, Prerelease bool
		Assets            []asset
	}
	local, ok := parseVersion(current)
	if !ok || json.Unmarshal(data, &raw) != nil || raw.Draft || raw.Prerelease {
		return nil, ErrRelease
	}
	remote, ok := parseVersion(raw.Tag)
	if !ok || strings.Contains(raw.Tag, "-") {
		return nil, ErrRelease
	}
	if remote <= local {
		return nil, nil
	}
	return &Release{tag: raw.Tag, body: raw.Body, assets: raw.Assets}, nil
}

// Only split unambiguous language headings. The result is always rendered as text.
func (r *Release) Notes(lang string) string {
	lines := strings.Split(r.body, "\n")
	start := map[string]int{}
	for i, line := range lines {
		var key string
		switch strings.ToLower(strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "#"))) {
		case "中文", "简体中文", "zh-cn", "chinese", "中文（简体）":
			key = "zh"
		case "english", "en":
			key = "en"
		default:
			continue
		}
		if _, ok := start[key]; ok {
			return r.body
		}
		start[key] = i
	}
	if i, ok := start[lang]; ok && len(start) == 2 {
		end := len(lines)
		for _, j := range start {
			if j > i {
				end = j
			}
		}
		if section := strings.TrimSpace(strings.Join(lines[i+1:end], "\n")); section != "" {
			return section
		}
	}
	return r.body
}
