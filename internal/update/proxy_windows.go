package update

import (
	"context"
	"strings"

	"golang.org/x/sys/windows/registry"
)

func systemProxy(context.Context) (string, string) {
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Internet Settings`, registry.QUERY_VALUE)
	if err != nil {
		return "", ""
	}
	defer k.Close()
	enabled, _, _ := k.GetIntegerValue("ProxyEnable")
	if enabled == 0 {
		return "", ""
	}
	server, _, _ := k.GetStringValue("ProxyServer")
	bypass, _, _ := k.GetStringValue("ProxyOverride")
	if !strings.Contains(server, "=") {
		return server, bypass
	}
	for _, part := range strings.Split(server, ";") {
		if scheme, target, ok := strings.Cut(strings.TrimSpace(part), "="); ok && strings.EqualFold(scheme, "https") {
			return target, bypass
		}
	}
	return "", ""
}
