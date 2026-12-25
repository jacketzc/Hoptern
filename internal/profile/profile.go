package profile

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/jacketzc/Hoptern/internal/storage"
)

type Profile struct {
	Auth, AgentFingerprint, JumpID, CredentialRef, Binding string
	// A draft always uses the non-connectable "pending" method. The hint
	// only preselects the editor, never an authentication mechanism.
	AuthHint                             string `json:",omitempty"`
	RoutePending                         bool   `json:",omitempty"`
	Timeout, Keepalive                   int
	Algorithms                           [5]string
	Legacy, Favorite                     bool
	Terminal                             Terminal
	ID, Name, Group, Host, User, KeyPath string
	Port                                 int
}

type Settings struct {
	EnterCopy                                bool
	HistoryMiB                               int
	WorkspaceLayout                          string
	RestoreWindow, Tray, HideOnClose         bool
	ShowHidden, DoubleClickEdit              bool
	DoubleClickUpload                        bool
	FileLocalDir, FileRemoteDir, Editor      string
	GlobalTransfers, HostTransfers           int
	RateLimit                                int64
	Notifications                            string
	Terminal                                 Terminal
	CopySelection, RightPaste, TerminalCtrlK bool
	CloseWithCtrlW                           bool `json:",omitempty"`
	Algorithms                               [5]string
	Timeout, Keepalive                       int
	Keys                                     map[string]string
	LocalShell, LocalDir                     string
	GitBashPath                              string   `json:",omitempty"`
	LocalArgs                                []string `json:",omitempty"`
	Language, Theme                          string
	Zoom, Points                             int
}

// encoding/json otherwise treats null as absent for both seeded scalars
// and optional pointers. Check the fields that default on absence.
type nonNullPreference struct{}

func (*nonNullPreference) UnmarshalJSON(raw []byte) error {
	if string(raw) == "null" {
		return Invalid
	}
	return nil
}

type preferenceCheck struct {
	EnterCopy, HistoryMiB, WorkspaceLayout nonNullPreference
	CloseWithCtrlW, DoubleClickUpload      nonNullPreference
}

func validHistory(n int) bool      { return n >= 1 && n <= 500 }
func validLayout(name string) bool { return name == "Islands" || name == "Classic" }

func (s Settings) ValidExperience() bool {
	return s.GlobalTransfers >= 1 && s.GlobalTransfers <= 64 && s.HostTransfers >= 1 && s.HostTransfers <= 64 && s.RateLimit >= 0 && (s.Notifications == "batch" || s.Notifications == "file" || s.Notifications == "off")
}

// Layout is machine-local and never part of portable preferences.
type Layout struct {
	SidebarHidden           bool
	SidebarWidth, FileSplit float32
}

type Data struct {
	Layout     Layout
	LegacyRate bool      `json:"-"`
	Mappings   []Mapping `json:",omitempty"`
	Groups     []Group
	Recent     []string
	Retired    []Retired
	Version    int
	Profiles   []Profile
	Settings   Settings
}

var Invalid = errors.New("invalid SSH address or profile")

func Parse(addr string) (Profile, error) {
	p := Profile{Port: 22}
	addr = strings.TrimPrefix(strings.TrimSpace(addr), "ssh://")
	if u, h, ok := strings.Cut(addr, "@"); ok {
		if u == "" || strings.ContainsAny(u, ":/%") {
			return Profile{}, Invalid
		}
		p.User = u
		addr = h
	}
	host := addr
	if strings.HasPrefix(addr, "[") && strings.HasSuffix(addr, "]") {
		host = addr[1 : len(addr)-1]
	} else if strings.Contains(addr, ":") && net.ParseIP(addr) == nil {
		h, port, e := net.SplitHostPort(addr)
		if e != nil {
			return Profile{}, Invalid
		}
		n, e := strconv.Atoi(port)
		if e != nil {
			return Profile{}, Invalid
		}
		host = h
		p.Port = n
	}
	if strings.HasPrefix(addr, "[") && net.ParseIP(host) == nil {
		return Profile{}, Invalid
	}
	p.Host = host
	if !p.validAddress() {
		return Profile{}, Invalid
	}
	return p, nil
}

func (p Profile) validAddress() bool {
	return p.Host != "" && p.Port > 0 && p.Port <= 65535 &&
		!strings.ContainsAny(p.Host+p.User, "@/\\?#[]%,*!|") && !strings.Contains(p.User, ":") &&
		!strings.ContainsFunc(p.Host+p.User, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) &&
		(!strings.Contains(p.Host, ":") || net.ParseIP(p.Host) != nil)
}

func (p *Profile) Prepare() error {
	p.Host = strings.TrimSpace(p.Host)
	p.User = strings.TrimSpace(p.User)
	if strings.HasPrefix(p.Host, "[") && strings.HasSuffix(p.Host, "]") && net.ParseIP(p.Host[1:len(p.Host)-1]) != nil {
		p.Host = p.Host[1 : len(p.Host)-1]
	}
	if !p.validAddress() || (p.User == "" && p.Auth != "pending") || (p.KeyPath != "" && !filepath.IsAbs(p.KeyPath)) {
		return Invalid
	}
	if p.Name = strings.TrimSpace(p.Name); p.Name == "" {
		p.Name = p.User + "@" + p.Host
	}
	if p.ID == "" {
		p.ID = rand.Text()
	}
	return nil
}

func (d Data) With(p Profile, remove bool) Data {
	list := make([]Profile, 0, len(d.Profiles)+1)
	for _, old := range d.Profiles {
		if old.ID == p.ID {
			if !remove {
				list = append(list, p)
			}
			remove = true
		} else {
			list = append(list, old)
		}
	}
	if !remove {
		list = append(list, p)
	}
	d.Profiles = list
	if _, ok := d.Find(p.ID); !ok {
		d.Mappings = slices.DeleteFunc(slices.Clone(d.Mappings), func(r Mapping) bool { return r.ProfileID == p.ID })
		d.Recent = slices.DeleteFunc(slices.Clone(d.Recent), func(id string) bool { return id == p.ID })
	} else {
		d = d.AddGroup(p.Group)
	}
	return d
}

// Keep an exclusive lock for the application lifetime to prevent lost updates.
func Load(dir string) (Data, *os.File, error) {
	const trayDefault = runtime.GOOS == "windows"
	d := Data{Version: 2, Settings: Settings{
		EnterCopy: true, HistoryMiB: 10, WorkspaceLayout: "Islands",
		// Only a new store opts into sending local files on double-click.
		DoubleClickUpload: true,
		Zoom:              100, Points: 12, RestoreWindow: true, Tray: trayDefault, HideOnClose: trayDefault,
		GlobalTransfers: 4, HostTransfers: 2, Notifications: "batch",
	}}
	if e := os.MkdirAll(dir, 0700); e != nil {
		return d, nil, e
	}
	// Refuse a redirected profile root before changing permissions.
	info, err := os.Lstat(dir)
	if err != nil {
		return d, nil, err
	}
	if !info.IsDir() {
		return d, nil, Invalid
	}
	if e := os.Chmod(dir, 0700); e != nil {
		return d, nil, e
	}
	f, e := lockProfile(filepath.Join(dir, "lock"))
	if e != nil {
		return d, nil, e
	}
	path := filepath.Join(dir, "profiles.json")
	if fi, err := os.Lstat(path); err == nil && !fi.Mode().IsRegular() {
		f.Close()
		return d, nil, Invalid
	}
	b, e := os.ReadFile(path)
	if errors.Is(e, os.ErrNotExist) {
		return d, f, nil
	}
	if e == nil {
		var saved Data
		// Pre-fill only new fields. Missing legacy dimensions still fail validation.
		saved.Settings.EnterCopy = d.Settings.EnterCopy
		saved.Settings.HistoryMiB = d.Settings.HistoryMiB
		saved.Settings.WorkspaceLayout = d.Settings.WorkspaceLayout
		saved.Settings.RestoreWindow = true
		saved.Settings.Tray = trayDefault
		// Only default a missing hide preference when the tray is enabled.
		// Keep explicit choices separate from the defaults for new profiles.
		var input struct {
			*Data
			Settings struct {
				*Settings
				HideOnClose *bool
			}
		}
		input.Data, input.Settings.Settings = &saved, &saved.Settings
		e = json.Unmarshal(b, &input)
		if e == nil {
			e = json.Unmarshal(b, &struct{ Settings preferenceCheck }{})
		}
		if e == nil {
			saved.Settings.HideOnClose = trayDefault && saved.Settings.Tray
			if input.Settings.HideOnClose != nil {
				saved.Settings.HideOnClose = *input.Settings.HideOnClose
			}
			if saved.Settings.GlobalTransfers == 0 && saved.Settings.HostTransfers == 0 && saved.Settings.Notifications == "" {
				saved.Settings.GlobalTransfers, saved.Settings.HostTransfers, saved.Settings.Notifications = 4, 2, "batch"
				saved.LegacyRate = true
			}
			seen := map[string]bool{}
			if !validHistory(saved.Settings.HistoryMiB) || !validLayout(saved.Settings.WorkspaceLayout) ||
				!saved.Settings.ValidExperience() || (saved.Version != 1 && saved.Version != 2) || saved.Settings.Zoom < 75 || saved.Settings.Zoom > 200 || saved.Settings.Points < 8 || saved.Settings.Points > 32 {
				e = Invalid
			}
			for _, p := range saved.Profiles {
				// A profile copied from another OS remains editable. Authentication
				// still requires a native absolute path before reading a private key.
				if storage.ForeignPath(p.KeyPath) {
					p.KeyPath = ""
				}
				if p.ID == "" || seen[p.ID] || p.Prepare() != nil {
					e = Invalid
					break
				}
				seen[p.ID] = true
			}
			rules := map[string]bool{}
			for _, r := range saved.Mappings {
				if !seen[r.ProfileID] || rules[r.ID] || !r.Valid() {
					e = Invalid
					break
				}
				rules[r.ID] = true
			}
			if e == nil {
				if err := saved.migrate(); err != nil {
					f.Close()
					return d, nil, err
				}
				return saved, f, nil
			}
		}
	}
	f.Close()
	return d, nil, e
}

func (d Data) Save(dir string) error {
	b, err := json.Marshal(d)
	if err != nil {
		return err
	}
	return storage.Write(filepath.Join(dir, "profiles.json"), append(b, '\n'))
}
