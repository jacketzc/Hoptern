package profile

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/jacketzc/Hoptern/internal/storage"
)

// Backup is an independent wire format. In particular a Profile's binding,
// credential version and favorite bit are never part of a backupProfile.
type Backup struct {
	// Destination folders created for a preview have no source fold state.
	syntheticPrefix string
	Version         int
	Profiles        []backupProfile   `json:",omitempty"`
	Groups          []Group           `json:",omitempty"`
	Favorites       []string          `json:",omitempty"`
	Mappings        []Mapping         `json:",omitempty"`
	References      map[string]string `json:",omitempty"`
	Preferences     *BackupSettings   `json:",omitempty"`
	// Selection metadata stays local to the import, outside the wire format.
	implicitJumps []string
}

type backupProfile struct {
	ID, Name, Group, Host, User, KeyPath string
	AuthHint                             string `json:",omitempty"`
	RoutePending                         bool   `json:",omitempty"`
	Port, Timeout, Keepalive             int
	Auth, AgentFingerprint, JumpID       string
	Algorithms                           [5]string
	Legacy                               bool
	Terminal                             Terminal
}

// BackupProfile exposes the portable fields without exposing local bindings.
type BackupProfile = backupProfile

type BackupParts struct{ Profiles, Favorites, Mappings, Preferences bool }

// BackupSettings shadows the new fields so absent preferences stay absent
// through selection and canonical re-encoding of v1 encrypted archives.
type BackupSettings struct {
	Settings
	EnterCopy         *bool   `json:",omitempty"`
	HistoryMiB        *int    `json:",omitempty"`
	WorkspaceLayout   *string `json:",omitempty"`
	DoubleClickUpload *bool   `json:",omitempty"`
	CloseWithCtrlW    *bool   `json:",omitempty"`
}

func clonePreference[T any](v *T) *T {
	if v == nil {
		return nil
	}
	return new(*v)
}

func (p BackupSettings) apply(local Settings) Settings {
	s := portableSettings(p.Settings)
	// Restoring legacy preferences must not opt into uploads on a new device.
	s.DoubleClickUpload = p.DoubleClickUpload != nil && *p.DoubleClickUpload
	s.CloseWithCtrlW = local.CloseWithCtrlW
	if p.CloseWithCtrlW != nil {
		s.CloseWithCtrlW = *p.CloseWithCtrlW
	}
	// Git for Windows is selected separately on each device.
	s.GitBashPath = local.GitBashPath
	s.EnterCopy, s.HistoryMiB, s.WorkspaceLayout = local.EnterCopy, local.HistoryMiB, local.WorkspaceLayout
	if p.EnterCopy != nil {
		s.EnterCopy = *p.EnterCopy
	}
	if p.HistoryMiB != nil {
		s.HistoryMiB = *p.HistoryMiB
	}
	if p.WorkspaceLayout != nil {
		s.WorkspaceLayout = *p.WorkspaceLayout
	}
	return s
}

// Copy only the original v1 fields. Later fields use pointers above.
func portableSettings(s Settings) Settings {
	return Settings{
		Terminal: s.Terminal, CopySelection: s.CopySelection, RightPaste: s.RightPaste, TerminalCtrlK: s.TerminalCtrlK,
		Algorithms: s.Algorithms, Timeout: s.Timeout, Keepalive: s.Keepalive, Keys: maps.Clone(s.Keys),
		LocalShell: s.LocalShell, LocalDir: s.LocalDir, LocalArgs: slices.Clone(s.LocalArgs), Language: s.Language, Theme: s.Theme,
		Zoom: s.Zoom, Points: s.Points, RestoreWindow: s.RestoreWindow, Tray: s.Tray, HideOnClose: s.HideOnClose,
		ShowHidden: s.ShowHidden, DoubleClickEdit: s.DoubleClickEdit, FileLocalDir: s.FileLocalDir,
		FileRemoteDir: s.FileRemoteDir, Editor: s.Editor, GlobalTransfers: s.GlobalTransfers, HostTransfers: s.HostTransfers,
		RateLimit: s.RateLimit, Notifications: s.Notifications,
	}
}

// Partial backups carry only the IDs and a cross-installation identity check.
// An ID by itself is never sufficient to bind a favorite or mapping.
func (d Data) reference(p Profile) string {
	j, _ := d.Find(p.JumpID)
	raw, _ := json.Marshal([]any{p.Group, p.Name, p.User, p.Host, p.Port, j.User, j.Host, j.Port})
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

func (d Data) Backup(parts BackupParts) Backup {
	b := Backup{Version: 1, References: map[string]string{}}
	if parts.Preferences {
		s := d.Settings
		b.Preferences = &BackupSettings{Settings: portableSettings(s),
			CloseWithCtrlW: new(s.CloseWithCtrlW), DoubleClickUpload: new(s.DoubleClickUpload),
			EnterCopy: new(s.EnterCopy), HistoryMiB: new(s.HistoryMiB), WorkspaceLayout: new(s.WorkspaceLayout)}
	}
	if parts.Profiles {
		b.Groups = slices.Clone(d.Groups)
	}
	referenced := map[string]bool{}
	if parts.Mappings {
		for _, r := range d.Mappings {
			r.OnConnect, r.OnLaunch, r.ApprovedIP = false, false, ""
			b.Mappings = append(b.Mappings, r)
			referenced[r.ProfileID] = true
		}
	}
	for _, p := range d.Profiles {
		if parts.Favorites && p.Favorite {
			b.Favorites = append(b.Favorites, p.ID)
			referenced[p.ID] = true
		}
		if parts.Profiles {
			b.Profiles = append(b.Profiles, backupProfile{
				ID: p.ID, Name: p.Name, Group: p.Group, Host: p.Host, User: p.User, KeyPath: p.KeyPath, Port: p.Port,
				AuthHint: p.AuthHint, RoutePending: p.RoutePending,
				Timeout: p.Timeout, Keepalive: p.Keepalive, Auth: p.Auth, AgentFingerprint: p.AgentFingerprint,
				JumpID: p.JumpID, Algorithms: p.Algorithms, Legacy: p.Legacy, Terminal: p.Terminal,
			})
		} else if referenced[p.ID] {
			b.References[p.ID] = d.reference(p)
		}
	}
	return b
}

// selectedProfiles expands only the single hop supported by ValidJump.
// Return dependencies once, in source order, without changing the checkboxes.
func (d Data) selectedProfiles(ids map[string]bool, refs map[string]string) (map[string]bool, []string, error) {
	jumps := make(map[string]string, len(d.Profiles))
	for _, p := range d.Profiles {
		if _, exists := jumps[p.ID]; exists || p.ID == "" {
			return nil, nil, Invalid
		}
		jumps[p.ID] = p.JumpID
	}
	selected := map[string]bool{}
	for id, checked := range ids {
		if !checked {
			continue
		}
		jump, ok := jumps[id]
		if !ok && refs[id] == "" || strings.HasPrefix(id, "sshconfig:") {
			return nil, nil, ErrReference
		}
		selected[id] = true
		if jump != "" {
			nested, ok := jumps[jump]
			if !ok || nested != "" || strings.HasPrefix(jump, "sshconfig:") {
				return nil, nil, ErrReference
			}
			selected[jump] = true
		}
	}
	var added []string
	for _, p := range d.Profiles {
		if selected[p.ID] && !ids[p.ID] {
			added = append(added, p.ID)
		}
	}
	return selected, added, nil
}

func markGroup(paths map[string]bool, group string) {
	for group != "" && !paths[group] {
		paths[group] = true
		i := strings.LastIndexByte(group, '/')
		if i < 0 {
			break
		}
		group = group[:i]
	}
}

// ExportSelected takes explicit profile IDs and group paths. A checked folder
// includes its ancestors, never its contents. Only checked profiles contribute
// favorites and mappings, even when their jump is added automatically.
func (d Data) ExportSelected(parts BackupParts, ids, groups map[string]bool) (Backup, []string, error) {
	selected, added, err := d.selectedProfiles(ids, nil)
	if err != nil {
		return Backup{}, nil, err
	}
	out := Data{Settings: d.Settings}
	paths := map[string]bool{}
	for _, p := range d.Profiles {
		if selected[p.ID] {
			p.Favorite = p.Favorite && ids[p.ID]
			out.Profiles = append(out.Profiles, p)
			markGroup(paths, p.Group)
		}
	}
	if parts.Profiles {
		known := make(map[string]bool, len(d.Groups))
		for _, g := range d.Groups {
			known[g.Path] = true
		}
		for group, checked := range groups {
			if checked {
				if !known[group] || group == "" {
					return Backup{}, nil, ErrReference
				}
				markGroup(paths, group)
			}
		}
		for _, g := range d.Groups {
			if paths[g.Path] {
				out.Groups = append(out.Groups, g)
			}
		}
	} else {
		// Keep jumps available for the identity digest, but export no profiles.
		added = nil
	}
	for _, r := range d.Mappings {
		if ids[r.ProfileID] {
			out.Mappings = append(out.Mappings, r)
		}
	}
	b := out.Backup(parts)
	if _, err := b.validate(); err != nil {
		return Backup{}, nil, err
	}
	return b, added, nil
}

// Subset takes checked profile IDs (reference IDs for partial backups) and
// keeps source IDs intact until Plan assigns their final destinations.
// Validate the whole input before filtering so a selection cannot hide a
// broken reference or repair an invalid path by flattening it.
func (b Backup) Subset(ids map[string]bool, prefix string, flatten bool) (Backup, []string, error) {
	src, err := b.validate()
	if err != nil || !utf8.ValidString(prefix) || !validGroup(prefix) || strings.ContainsRune(prefix, 0) {
		return Backup{}, nil, Invalid
	}
	for part := range strings.SplitSeq(prefix, "/") {
		if part == "." || part == ".." {
			return Backup{}, nil, Invalid
		}
	}
	selected, added, err := src.selectedProfiles(ids, b.References)
	if err != nil {
		return Backup{}, nil, err
	}
	out := Backup{Version: b.Version, implicitJumps: slices.Clone(added)}
	if b.Preferences != nil {
		s := *b.Preferences
		s.Settings = portableSettings(s.Settings)
		s.EnterCopy = clonePreference(s.EnterCopy)
		s.HistoryMiB = clonePreference(s.HistoryMiB)
		s.WorkspaceLayout = clonePreference(s.WorkspaceLayout)
		s.CloseWithCtrlW = clonePreference(s.CloseWithCtrlW)
		s.DoubleClickUpload = clonePreference(s.DoubleClickUpload)
		out.Preferences = &s
	}
	if len(b.References) != 0 {
		out.References = map[string]string{}
		for id := range selected {
			out.References[id] = b.References[id]
		}
	}
	destination := func(group string) string {
		if flatten || group == "" {
			return prefix
		}
		if prefix == "" {
			return group
		}
		return prefix + "/" + group
	}
	populated, kept := map[string]bool{}, map[string]bool{}
	for _, p := range b.Profiles {
		markGroup(populated, p.Group)
		if selected[p.ID] {
			markGroup(kept, p.Group)
			p.Group = destination(p.Group)
			out.Profiles = append(out.Profiles, p)
		}
	}
	// Preserve genuinely empty folders, but omit branches whose profiles
	// were all unchecked. Flattening collapses retained paths to the prefix.
	for _, g := range b.Groups {
		if !populated[g.Path] {
			markGroup(kept, g.Path)
		}
	}
	if prefix != "" && (len(out.Profiles) > 0 || len(kept) > 0) {
		out.syntheticPrefix = prefix
		out.Groups = Data{}.AddGroup(prefix).Groups
	}
	if !flatten {
		for _, g := range b.Groups {
			if kept[g.Path] {
				g.Path = destination(g.Path)
				out.Groups = append(out.Groups, g)
			}
		}
	}
	for _, id := range b.Favorites {
		if ids[id] {
			out.Favorites = append(out.Favorites, id)
		}
	}
	for _, r := range b.Mappings {
		if ids[r.ProfileID] {
			out.Mappings = append(out.Mappings, r)
		}
	}
	if _, err := out.validate(); err != nil {
		return Backup{}, nil, err
	}
	return out, added, nil
}

func DecodeBackup(raw []byte) (Backup, error) {
	var b Backup
	r := json.NewDecoder(bytes.NewReader(raw))
	r.DisallowUnknownFields()
	if !utf8.Valid(raw) || r.Decode(&b) != nil || r.Decode(new(any)) != io.EOF {
		return Backup{}, Invalid
	}
	if b.Preferences != nil && json.Unmarshal(raw, &struct{ Preferences preferenceCheck }{}) != nil {
		return Backup{}, Invalid
	}
	if _, err := b.validate(); err != nil {
		return Backup{}, err
	}
	return b, nil
}

func validTerm(t Terminal) bool {
	return (t.Points == 0 || t.Points >= 8 && t.Points <= 32) && (t.LineHeight == 0 || t.LineHeight >= 80 && t.LineHeight <= 200) &&
		(t.Palette == "" || t.Palette == "auto" || t.Palette == "dark" || t.Palette == "light")
}

func validPath(v string) bool {
	return !strings.ContainsRune(v, 0) && (v == "" || filepath.IsAbs(v) || storage.ForeignPath(v))
}

// Bound nested group expansion when reading an untrusted file.
func validGroup(group string) bool {
	return len(group) <= 4096 && strings.Count(group, "/") <= 255 && !strings.Contains(group, "//") && strings.Trim(group, "/") == group
}

func (b Backup) validate() (Data, error) {
	d := Data{Version: 2, Groups: slices.Clone(b.Groups)}
	if b.Version != 1 || len(b.Profiles) != 0 && len(b.References) != 0 ||
		len(b.Profiles)+len(b.Groups)+len(b.Mappings)+len(b.Favorites) == 0 && b.Preferences == nil {
		return d, Invalid
	}
	if s := b.Preferences; s != nil {
		if s.HistoryMiB != nil && !validHistory(*s.HistoryMiB) || s.WorkspaceLayout != nil && !validLayout(*s.WorkspaceLayout) ||
			!s.ValidExperience() || s.HideOnClose && !s.Tray || s.Zoom < 75 || s.Zoom > 200 || s.Points < 8 || s.Points > 32 || !validTerm(s.Terminal) ||
			s.Language != "" && s.Language != "zh" && s.Language != "en" || s.Theme != "" && s.Theme != "system" && s.Theme != "dark" && s.Theme != "light" ||
			!validPath(s.LocalShell) || !validPath(s.LocalDir) || !validPath(s.FileLocalDir) || !validPath(s.Editor) ||
			s.FileRemoteDir != "" && (!path.IsAbs(s.FileRemoteDir) || strings.ContainsRune(s.FileRemoteDir, 0)) ||
			slices.ContainsFunc(s.LocalArgs, func(v string) bool { return strings.ContainsRune(v, 0) }) {
			return d, Invalid
		}
	}
	ids := map[string]bool{}
	for id, digest := range b.References {
		if id == "" || len(digest) != 64 {
			return d, Invalid
		}
		ids[id] = true
	}
	for _, g := range b.Groups {
		if !validGroup(g.Path) {
			return d, Invalid
		}
	}
	for _, v := range b.Profiles {
		p := Profile{
			ID: v.ID, Name: v.Name, Group: v.Group, Host: v.Host, User: v.User, Port: v.Port,
			AuthHint: v.AuthHint, RoutePending: v.RoutePending,
			Auth: v.Auth, AgentFingerprint: v.AgentFingerprint, JumpID: v.JumpID, Timeout: v.Timeout,
			Keepalive: v.Keepalive, Algorithms: v.Algorithms, Legacy: v.Legacy, Terminal: v.Terminal,
		}
		if p.ID == "" || ids[p.ID] || p.Prepare() != nil || !validPath(v.KeyPath) || !validTerm(p.Terminal) || !validGroup(p.Group) {
			return d, Invalid
		}
		p.KeyPath = v.KeyPath
		ids[p.ID] = true
		d.Profiles = append(d.Profiles, p)
	}
	if err := d.migrate(); err != nil {
		return d, err
	}
	seen := map[string]bool{}
	for _, id := range b.Favorites {
		if !ids[id] || seen[id] {
			return d, Invalid
		}
		seen[id] = true
	}
	seen = map[string]bool{}
	for _, r := range b.Mappings {
		if !net.ParseIP(r.ListenIP).IsLoopback() {
			r.ApprovedIP = r.ListenIP
		}
		if !ids[r.ProfileID] || !r.Valid() || seen[r.ID] {
			return d, Invalid
		}
		seen[r.ID] = true
	}
	return d, nil
}

type DuplicatePolicy int

const (
	Skip DuplicatePolicy = iota
	Rename
	Overwrite
)

type BackupSummary struct {
	New, Duplicate, Mappings, DuplicateMappings int
}

var ErrReference = errors.New("missing or ambiguous backup target")

func uniqueName(name string, taken func(string) bool) string {
	for i := 2; ; i++ {
		next := fmt.Sprintf("%s (%d)", name, i)
		if !taken(next) {
			return next
		}
	}
}

// ImportPlan fixes the source-to-local IDs for this candidate. Skipped is
// keyed by source ID. Never restore credentials for a skipped source.
type ImportPlan struct {
	Data    Data
	Summary BackupSummary
	IDs     map[string]string
	Skipped map[string]bool
}

func (b Backup) Merge(base Data, policy DuplicatePolicy) (Data, BackupSummary, error) {
	plan, err := b.Plan(base, policy)
	if err != nil {
		return base, plan.Summary, err
	}
	return plan.Data, plan.Summary, nil
}

// Plan builds a candidate without modifying either input. Allocate all new
// IDs before wiring jumps, favorites or mappings, including forward jumps.
func (b Backup) Plan(base Data, policy DuplicatePolicy) (ImportPlan, error) {
	var plan ImportPlan
	src, err := b.validate()
	if err != nil || policy < Skip || policy > Overwrite {
		return plan, Invalid
	}
	next := base
	if b.Preferences != nil {
		next.Settings = b.Preferences.apply(base.Settings)
	}
	next.Groups = slices.Clone(base.Groups)
	for _, g := range src.Groups {
		idx := slices.IndexFunc(next.Groups, func(v Group) bool { return g.Path == v.Path })
		if idx < 0 {
			next.Groups = append(next.Groups, g)
		} else if policy == Overwrite && g.Path != b.syntheticPrefix && !strings.HasPrefix(b.syntheticPrefix, g.Path+"/") {
			next.Groups[idx] = g
		}
	}
	ids, skipped, err := b.assignIDs(base, src, policy, &plan.Summary)
	if err != nil {
		return plan, err
	}
	reserved := map[[2]string]bool{}
	if policy == Rename {
		for _, p := range src.Profiles {
			reserved[[2]string{p.Group, p.Name}] = true
		}
	}
	for _, p := range src.Profiles {
		source := p.ID
		if old, ok := base.Find(ids[source]); ok {
			if skipped[source] {
				if base.reference(old) != src.reference(p) || old.JumpID != ids[p.JumpID] {
					// Do not attach a new dependent to a skipped, unrelated profile.
					for _, q := range src.Profiles {
						if q.JumpID == source && !skipped[q.ID] {
							return plan, ErrReference
						}
					}
					if slices.Contains(b.Favorites, source) || slices.ContainsFunc(b.Mappings, func(r Mapping) bool { return r.ProfileID == source }) {
						return plan, ErrReference
					}
				}
				continue
			}
			// Local secrets stay bound to their original identities. Reconcile
			// will retire superseded references only after the atomic save.
			p.CredentialRef, p.Binding, p.Favorite = old.CredentialRef, old.Binding, old.Favorite
		} else if policy == Rename {
			taken := func(name string) bool {
				return slices.ContainsFunc(next.Profiles, func(v Profile) bool { return v.Name == name && v.Group == p.Group })
			}
			if taken(p.Name) {
				p.Name = uniqueName(p.Name, func(name string) bool { return reserved[[2]string{p.Group, name}] || taken(name) })
			}
		}
		p.ID, p.JumpID = ids[source], ids[p.JumpID]
		if p.KeyPath != "" && slices.Contains(b.implicitJumps, source) {
			// An archived path can itself grant access to an existing local
			// key, even through an alias. Never assign it to a dependency
			// unless the same login already has that exact local binding.
			if old, ok := base.Find(p.ID); !ok || base.Binding(old) != base.Binding(p) {
				p.Auth, p.AuthHint, p.KeyPath = "pending", "key", ""
			}
		}
		next = next.With(p, false)
	}
	for _, id := range b.Favorites {
		p, ok := next.Find(ids[id])
		if !ok {
			return plan, ErrReference
		}
		p.Favorite = true
		next = next.With(p, false)
	}
	used := map[string]bool{}
	for _, r := range b.Mappings {
		r.ProfileID = ids[r.ProfileID]
		r.OnLaunch, r.OnConnect, r.ApprovedIP = false, false, ""
		if !net.ParseIP(r.ListenIP).IsLoopback() {
			r.ApprovedIP = r.ListenIP
		}
		match := ""
		for _, old := range base.Mappings {
			if old.ProfileID == r.ProfileID && (old.ID == r.ID || old.Name == r.Name) {
				if match != "" && policy != Rename {
					return plan, ErrReference
				}
				match = old.ID
			}
		}
		r.ID = rand.Text()
		if match != "" {
			plan.Summary.DuplicateMappings++
			switch policy {
			case Skip:
				continue
			case Rename:
				r.Name = uniqueName(r.Name, func(name string) bool {
					return slices.ContainsFunc(next.Mappings, func(v Mapping) bool { return v.ProfileID == r.ProfileID && v.Name == name })
				})
			case Overwrite:
				if used[match] {
					return plan, ErrReference
				}
				r.ID = match
				used[match] = true
			}
		}
		plan.Summary.Mappings++
		next = next.WithMapping(r, false)
	}
	if err := next.migrate(); err != nil {
		return plan, err
	}
	plan.Data, plan.IDs, plan.Skipped = next, ids, skipped
	return plan, nil
}

func (b Backup) assignIDs(base, src Data, policy DuplicatePolicy, summary *BackupSummary) (map[string]string, map[string]bool, error) {
	ids := map[string]string{}
	used := map[string]bool{}
	if len(b.References) > 0 {
		candidates := map[string][]string{}
		for _, p := range base.Profiles {
			digest := base.reference(p)
			candidates[digest] = append(candidates[digest], p.ID)
		}
		for id, digest := range b.References {
			match := candidates[digest]
			switch {
			case slices.Contains(match, id):
				ids[id] = id
			case len(match) == 1:
				ids[id] = match[0]
			default:
				return nil, nil, ErrReference
			}
			if used[ids[id]] {
				return nil, nil, ErrReference
			}
			used[ids[id]] = true
		}
	}
	skipped := map[string]bool{}
	names := map[[2]string]bool{}
	for _, p := range src.Profiles {
		// Flattening may create a conflict even in an empty destination.
		// An ID and a name pointing at different local rows are ambiguous too.
		key := [2]string{p.Group, p.Name}
		match := names[key]
		if match && policy != Rename {
			return nil, nil, ErrReference
		}
		names[key] = true
		var old Profile
		for _, q := range base.Profiles {
			if p.ID == q.ID || p.Group == q.Group && p.Name == q.Name {
				if match && policy != Rename {
					return nil, nil, ErrReference
				}
				old, match = q, true
			}
		}
		if match {
			summary.Duplicate++
			if policy != Rename {
				if used[old.ID] {
					return nil, nil, ErrReference
				}
				used[old.ID] = true
				ids[p.ID] = old.ID
				if policy == Skip {
					skipped[p.ID] = true
				}
				continue
			}
		}
		ids[p.ID] = rand.Text()
		summary.New++
	}
	return ids, skipped, nil
}
