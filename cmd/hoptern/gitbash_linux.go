package main

import (
	"context"
	"errors"

	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/localpty"
)

var gitBashCommands []command

func (*app) gitBashMenu(*ui.Menu)               {}
func (*app) gitBashSettings(*ui.Signal[string]) {}

func (cfg localConfig) launchGitBash(context.Context) (*localpty.Shell, localConfig, string, error) {
	return nil, cfg, "", errors.ErrUnsupported
}
