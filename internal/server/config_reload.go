package server

import (
	"context"
	"encoding/json"

	"github.com/cfmleditor/clif/internal/config"
	cflog "github.com/cfmleditor/clif/internal/log"
	"go.lsp.dev/protocol"
)

// reloadConfig applies a change to the session's config file.
//
// The linting block is applied in place (reloadLintConfig). Everything else
// (mappings, resolvers, the index's scope, formatting, features) is read once,
// at initialize, by code that runs on background goroutines with no lock
// around it, on the guarantee that nothing writes it afterwards: rewriting it
// in place would race every index scan and diagnostics run. So a change there
// restarts the server instead, through the supervisor that already restarts
// it after a crash and replays the session to the new one: the new server
// reads the file afresh, as at startup, with nothing to keep in step.
//
// When no restart can be had (RequestRestart is nil or declines), the user is
// told, once per change, that the server needs restarting to apply it.
func (s *Server) reloadConfig(ctx context.Context) {
	fileCfg := s.readConfigFile(s.lintConfigPath)
	if fileCfg == nil {
		s.log.Warn("config changed but could not be read; keeping the settings", cflog.String("path", s.lintConfigPath))

		return
	}

	if key := s.sessionConfigKey(fileCfg); key != s.configKey {
		if s.RequestRestart != nil && s.RequestRestart() {
			s.log.Info("config changed; restarting the server to apply it", cflog.String("path", s.lintConfigPath))

			return
		}

		s.mu.Lock()
		notified := s.reloadNotified == key
		s.reloadNotified = key
		s.mu.Unlock()

		if !notified {
			s.log.Info("config changed; a restart is needed to apply it", cflog.String("path", s.lintConfigPath))
			s.notify(ctx, protocol.MethodWindowShowMessage, &protocol.ShowMessageParams{
				Type:    protocol.MessageTypeInfo,
				Message: "clif: " + s.lintConfigPath + " changed. Linting settings are applied now; restart the language server to apply the rest.",
			})
		}
	}

	// A fresh read: sessionConfigKey leaves its argument as it found it.
	s.reloadLintConfig(ctx, fileCfg)
}

// sessionConfigKey is the configuration this session runs with, given its
// config file as read, without the linting block, in a form two reads can be
// compared by: the editor's initializationOptions merged under it, as
// configureSession merges them, and the merge marshalled.
//
// Paths are compared as written, not resolved: the file and the workspace
// roots they are resolved against do not move under a running session.
func (s *Server) sessionConfigKey(fileCfg *config.JSON) string {
	var editorCfg *config.JSON

	if len(s.editorOptions) > 0 && string(s.editorOptions) != "null" {
		var c config.JSON
		if json.Unmarshal(s.editorOptions, &c) == nil {
			editorCfg = &c
		}
	}

	file := *fileCfg
	merged := config.Merge(editorCfg, &file)

	if merged == nil {
		return ""
	}

	out := *merged
	out.Linting = nil

	data, err := json.Marshal(&out)
	if err != nil {
		return ""
	}

	return string(data)
}
