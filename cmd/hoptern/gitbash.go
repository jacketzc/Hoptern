package main

import "errors"

var errGitBashPath = errors.New("Git for Windows launcher unavailable")

func (a *app) gitBashConfig() localConfig {
	s := a.data.Settings
	return localConfig{path: s.GitBashPath, dir: s.LocalDir, gitBash: true}
}

func (a *app) gitBashTerminal() {
	a.startLocal(a.gitBashConfig(), nil)
}

func (a *app) gitBashError(path string, err error) string {
	if err != errGitBashPath {
		return a.tr("无法启动 Git Bash，请检查初始目录和 Git 安装。", "Cannot start Git Bash. Check the starting directory and Git installation.")
	}
	if path != "" {
		return a.tr("Git Bash 路径无效，请在偏好设置 → 终端中选择 Git 安装目录下的 bin\\bash.exe。", "Invalid Git Bash path. Select Git’s bin\\bash.exe in Preferences → Terminal.")
	}
	return a.tr("未找到 Git Bash，请安装 Git for Windows 或在偏好设置 → 终端中选择路径。", "Git Bash not found. Install Git for Windows or choose a path in Preferences → Terminal.")
}
