package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/tabby"
)

type tabbyPreview struct {
	keyCounts map[string]int
	nonSSH    int
	failures  map[string]int
}

func (src importSource) sessionSource() string {
	if src.tabby != nil {
		return "Tabby"
	}
	if src.xshell {
		return "Xshell"
	}
	return ""
}

func (a *app) tabbySources(owner *dialog, open func(mygo.OpenDialogOptions) ([]string, error), initial string) {
	problem := ui.NewSignal(initial)
	busy := false
	// Keep the chooser (and its focus owner) mounted until we have a
	// valid preview. A cancelled native picker leaves the last error intact.
	start := func(selectFile func() ([]string, error)) {
		if busy || a.writing || a.closing {
			return
		}
		busy = true
		a.jobs.Go(func() {
			names, err := selectFile()
			var src importSource
			var missing []backupPath
			if err == nil && len(names) != 0 {
				if len(names) != 1 || !filepath.IsAbs(names[0]) {
					err = profile.Invalid
				} else if ext := strings.ToLower(filepath.Ext(names[0])); ext != ".yaml" && ext != ".yml" {
					err = tabby.ErrInvalid
				} else {
					src, err = readTabby(names[0])
					missing = missingPaths(src.Backup)
				}
			}
			a.post(func() {
				busy = false
				if !a.modal.Peek() || len(a.dialogs) == 0 || a.dialogs[0] != owner {
					return
				}
				if err != nil {
					problem.Set(a.tabbyError(err))
					return
				}
				if len(names) == 0 {
					return
				}
				a.finish()
				a.previewImport(src, missing)
			})
		})
	}
	formButton(a.tr("打开本机 Tabby 配置", "Open local Tabby configuration"), func() {
		start(func() ([]string, error) {
			dir, err := os.UserConfigDir()
			if err != nil || !filepath.IsAbs(dir) {
				return nil, profile.Invalid
			}
			return []string{filepath.Join(dir, "tabby", "config.yaml")}, nil
		})
	})
	pick := func() {
		opts := mygo.OpenDialogOptions{
			Parent:          a.w,
			Title:           a.tr("选择 Tabby 配置", "Select Tabby configuration"),
			ShowHiddenFiles: true,
			Filters:         []mygo.FileFilter{{Name: "Tabby YAML", Extensions: []string{"yaml", "yml"}}},
		}
		start(func() ([]string, error) { return open(opts) })
	}
	ui.Show(func() bool { return problem.Get() != "" }, func() {
		ui.Text(problem.Get).Role(ui.RoleAlert).Style(s.Width(s.Fill), s.NoShrink(true), s.TextColor(danger))
	})
	// Keep the picker mounted so a failed keyboard selection can be retried.
	choose := formButton(func() string {
		if problem.Get() != "" {
			return a.tr("选择配置文件…", "Choose configuration file…")
		}
		return a.tr("选择 Tabby 配置（.yaml、.yml）…", "Choose Tabby configuration (.yaml, .yml)…")
	}, pick)
	ui.Effect(func() {
		if problem.Get() != "" {
			choose.ScrollIntoView(ui.ScrollIntoViewOptions{})
		}
	})
}

func (a *app) tabbyError(err error) string {
	switch err {
	case tabby.ErrEmpty:
		return a.tr("Tabby 配置为空。", "The Tabby configuration is empty.")
	case tabby.ErrEncrypted:
		return a.tr("无法导入加密的 Tabby 配置。请选择未加密的 YAML。", "Encrypted Tabby configurations are unsupported. Choose unencrypted YAML.")
	case tabby.ErrInvalid:
		return a.tr("Tabby YAML 格式错误或不受支持。请选择未加密的 config.yaml。", "Invalid or unsupported Tabby YAML. Choose an unencrypted config.yaml.")
	default:
		return a.tr("未找到或无法读取 Tabby 配置。请选择不超过 4 MiB 的 YAML 文件。", "Cannot find or read the Tabby configuration. Choose a YAML file up to 4 MiB.")
	}
}

func readTabby(path string) (importSource, error) {
	raw, err := readBounded(path, tabby.Limit)
	if err != nil {
		return importSource{}, err
	}
	defer clear(raw)
	rows, err := tabby.Parse(raw)
	if err != nil {
		return importSource{}, err
	}
	stats := &tabbyPreview{keyCounts: map[string]int{}, failures: map[string]int{}}
	src := importSource{sourceName: filepath.Base(path), tabby: stats}
	src.Backup.Version = 1
	for _, row := range rows {
		if row.Problem == "protocol" {
			stats.nonSSH++
			continue
		}
		if row.Problem != "" {
			stats.failures[row.Problem]++
			continue
		}
		p := profile.Profile{Name: row.Name, Group: row.Group, Host: row.Host, User: row.User,
			Port: row.Port, Auth: row.Auth, RoutePending: row.ReviewRoute}
		if p.User == "" || p.Auth == "" || p.Auth == "key" || p.RoutePending {
			p.AuthHint, p.Auth = p.Auth, "pending"
		}
		// Prepare generates fresh source IDs. Tabby IDs can never target a
		// local profile during an overwrite.
		if p.Prepare() != nil {
			stats.failures["address"]++
			continue
		}
		if p.AuthHint == "key" {
			stats.keyCounts[p.ID] = row.KeyCount
		}
		src.Backup.Profiles = append(src.Backup.Profiles, profile.BackupProfile{
			ID: p.ID, Name: p.Name, Group: p.Group, Host: p.Host, User: p.User, Port: p.Port,
			Auth: p.Auth, AuthHint: p.AuthHint, RoutePending: p.RoutePending,
		})
	}
	return src, nil
}

// A single Tabby file may repeat names, including after flattening.
// Skip retains the first selected row. Overwrite stays ambiguous and must
// be resolved by deselecting rows or choosing Rename copies.
func tabbySkip(b profile.Backup, base profile.Data) (profile.ImportPlan, error) {
	seen := map[[2]string]string{}
	duplicates := map[string]string{}
	b.Profiles = slices.DeleteFunc(slices.Clone(b.Profiles), func(p profile.BackupProfile) bool {
		key := [2]string{p.Group, p.Name}
		if first := seen[key]; first != "" {
			duplicates[p.ID] = first
			return true
		}
		seen[key] = p.ID
		return false
	})
	plan, err := b.Plan(base, profile.Skip)
	if err == nil {
		for id, first := range duplicates {
			plan.Skipped[id] = true
			plan.IDs[id] = plan.IDs[first]
			plan.Summary.Duplicate++
		}
	}
	return plan, err
}

func (a *app) tabbyReport(stats *tabbyPreview, imported, unchecked, duplicates int) string {
	failed := 0
	var reasons []string
	add := func(n int, label string) {
		if n > 0 {
			reasons = append(reasons, fmt.Sprintf("%s × %d", label, n))
		}
	}
	add(stats.nonSSH, a.tr("非 SSH，已跳过", "Skipped non-SSH"))
	add(unchecked, a.tr("未勾选", "Deselected"))
	add(duplicates, a.tr("跳过重复项", "Skipped duplicates"))
	for _, code := range []string{"address", "port", "group", "malformed"} {
		n := stats.failures[code]
		failed += n
		switch code {
		case "address":
			add(n, a.tr("地址、用户名或名称无效", "Invalid address, username or name"))
		case "port":
			add(n, a.tr("端口无效", "Invalid port"))
		case "group":
			add(n, a.tr("分组无效或引用缺失", "Invalid or unresolved group"))
		default:
			add(n, a.tr("记录格式错误", "Malformed record"))
		}
	}
	if imported >= 0 {
		title := fmt.Sprintf(a.tr("已导入 %d 个会话 · 跳过 %d · 失败 %d", "Imported %d · Skipped %d · Failed %d"), imported, stats.nonSSH+unchecked+duplicates, failed)
		reasons = append([]string{title}, reasons...)
	}
	return strings.Join(reasons, "\n")
}

func (a *app) tabbyHeader(v *importView, pickKeys func(mygo.OpenDialogOptions) ([]string, error)) {
	ui.Text(v.src.sourceName).Style(s.Width(s.Fill), s.SingleLine(true), s.FontWeight(s.Semibold))
	ui.Text(a.tr("离线导入。忽略密码、密钥内容、口令、脚本、转发与主机信任。代理和跳板不迁移，相关会话须先选择直连或跳板。", "Offline import ignores secrets, scripts, forwarding and host trust. Proxies and jump hosts are omitted. Affected sessions require a choice of Direct or Jump host before connecting.")).Style(s.Width(s.Fill))
	if report := a.tabbyReport(v.src.tabby, -1, 0, 0); report != "" {
		ui.Text(report).Style(s.Width(s.Fill))
	}
	if len(v.src.tabby.keyCounts) > 0 {
		a.renderLocalKeyPicker(v, pickKeys)
	}
}

func (a *app) tabbyStatus(p profile.BackupProfile, keys int) []string {
	auth := p.Auth
	if auth == "pending" {
		auth = p.AuthHint
	}
	var status []string
	switch auth {
	case "key":
		status = append(status, fmt.Sprintf(a.tr("私钥（源配置 %d 个候选）", "Private key (%d source candidates)"), keys))
	case "agent":
		status = append(status, "SSH Agent")
	case "interactive":
		status = append(status, a.tr("交互式认证", "Keyboard interactive"))
	case "password":
		status = append(status, a.tr("密码", "Password"))
	default:
		status = append(status, a.tr("缺少认证方式", "Missing authentication method"))
	}
	if p.User == "" {
		status = append(status, a.tr("缺少用户名", "Missing username"))
	}
	if p.RoutePending {
		status = append(status, a.tr("未导入代理或跳板，须复核路由", "Proxy or jump omitted, route review required"))
	} else {
		status = append(status, a.tr("直连", "Direct"))
	}
	return status
}
