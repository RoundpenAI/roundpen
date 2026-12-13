package hostsetup

import "os"

const (
	ActionInstallDocker    = "install_docker"
	ActionConfigureBrowser = "configure_browser"
)

// ActionDef is a whitelist setup action. Commands are never model-supplied.
type ActionDef struct {
	ID          string
	Title       string
	Sensitive   bool
	CommandHint func(isRoot bool) string
}

var catalog = map[string]ActionDef{
	ActionInstallDocker: {
		ID:        ActionInstallDocker,
		Title:     "安装 Docker 引擎",
		Sensitive: true,
		CommandHint: func(isRoot bool) string {
			if isRoot {
				return "apt-get install -y docker.io && systemctl enable --now docker"
			}
			return "sudo apt-get install -y docker.io && sudo systemctl enable --now docker"
		},
	},
	ActionConfigureBrowser: {
		ID:        ActionConfigureBrowser,
		Title:     "连接 Docker Browserless 或远程浏览器服务",
		Sensitive: true,
	},
}

func LookupAction(id string) (ActionDef, bool) {
	d, ok := catalog[id]
	return d, ok
}

func commandFor(id string) string {
	d, ok := catalog[id]
	if !ok || d.CommandHint == nil {
		return ""
	}
	return d.CommandHint(os.Geteuid() == 0)
}
