package transfer

import (
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// Paths selects POSIX rules for SFTP (true) and host rules for local files (false).
type Paths bool

func (remote Paths) Join(parts ...string) string {
	if remote {
		return path.Join(parts...)
	}
	return filepath.Join(parts...)
}

func (remote Paths) Dir(name string) string {
	if remote {
		return path.Dir(name)
	}
	return filepath.Dir(name)
}

func (remote Paths) Base(name string) string {
	if remote {
		return path.Base(name)
	}
	return filepath.Base(name)
}

func (remote Paths) IsAbs(name string) bool {
	if remote {
		return path.IsAbs(name)
	}
	return filepath.IsAbs(name)
}

func (remote Paths) Clean(name string) string {
	if remote {
		return path.Clean(name)
	}
	return filepath.Clean(name)
}

func (remote Paths) Separator() string {
	if remote {
		return "/"
	}
	return string(os.PathSeparator)
}

func (remote Paths) ValidName(name string) bool {
	if !utf8.ValidString(name) || name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\x00") {
		return false
	}
	if remote {
		return true
	}
	if filepath.Separator == '\\' {
		units := 0
		for _, r := range name {
			units += utf16.RuneLen(r)
			if units > 255 {
				return false
			}
		}
		stem, _, _ := strings.Cut(name, ".")
		stem = strings.TrimRight(stem, " ")
		if stem != "" && stem != "." && stem != ".." && !filepath.IsLocal(stem) {
			return false
		}
		if strings.ContainsAny(name, `<>:"\|?*`) || strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") || strings.IndexFunc(name, func(r rune) bool { return r < 32 }) >= 0 {
			return false
		}
	}
	return filepath.IsLocal(name) && filepath.Base(name) == name
}

func (p Paths) valid(name string) bool {
	return p.IsAbs(name) && p.validLocalComponents(name) && p.Clean(name) == name && p.Dir(name) != name && !strings.ContainsRune(name, 0) && utf8.ValidString(name)
}

func (r Request) validPaths() bool {
	if r.ExpectedDigest != "" && (!r.Upload || r.SourceDir || !validHex(r.ExpectedDigest, 64)) {
		return false
	}
	if r.EditOriginal != "" && (r.ExpectedDigest == "" || !Paths(true).valid(r.EditOriginal) ||
		path.Dir(r.EditOriginal) != path.Dir(r.Destination) || r.EditOriginal == r.Destination) {
		return false
	}
	return Paths(!r.Upload).valid(r.Source) && Paths(r.Upload).valid(r.Destination)
}

func (r Request) renamed(value string) string {
	p := Paths(r.Upload)
	return p.Join(p.Dir(r.Destination), value)
}

// Key is for local scheduling and navigation only. POSIX names remain exact.
func (p Paths) Key(name string) string {
	if !p && filepath.Separator == '\\' {
		return strings.ToUpper(name)
	}
	return name
}

func (p Paths) validLocalComponents(name string) bool {
	if p || filepath.Separator != '\\' {
		return true
	}
	if strings.HasPrefix(name, `\\?\`) || strings.HasPrefix(name, `\\.\`) {
		return false
	}
	for _, part := range strings.Split(strings.TrimPrefix(name[len(filepath.VolumeName(name)):], `\`), `\`) {
		if !p.ValidName(part) {
			return false
		}
	}
	return true
}

// SetDestination checks the basename before joining it. A remote backslash
// is data on SFTP and must never create extra local path components.
func (r *Request) SetDestination(dir, name string) {
	p := Paths(r.Upload)
	r.NameConflict = !p.ValidName(name)
	if r.NameConflict {
		name = ".hoptern-" + newID() + ".invalid"
	}
	r.Destination = p.Join(dir, name)
}

func (r Request) LocalPath() string {
	if r.Upload {
		return r.Source
	}
	return r.Destination
}
