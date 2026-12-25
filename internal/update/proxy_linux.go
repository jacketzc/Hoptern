package update

import (
	"context"
	"net"
	"os/exec"
	"strings"
)

// Ubuntu's manual desktop proxy. Never ask for stored proxy credentials.
func systemProxy(ctx context.Context) (string, string) {
	get := func(schema, key string) string {
		b, err := exec.CommandContext(ctx, "/usr/bin/gsettings", "get", "org.gnome.system.proxy"+schema, key).Output()
		if err != nil {
			return ""
		}
		return strings.Trim(strings.TrimSpace(string(b)), "'")
	}
	if get("", "mode") != "manual" {
		return "", ""
	}
	for _, schema := range []string{".https", ".http"} {
		if host := get(schema, "host"); host != "" {
			bypass := strings.NewReplacer("[", "", "]", "", "'", "").Replace(get("", "ignore-hosts"))
			return net.JoinHostPort(host, get(schema, "port")), bypass
		}
	}
	return "", ""
}
