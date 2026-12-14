package server

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"

	"github.com/cfmleditor/clif/internal/config"
	cflog "github.com/cfmleditor/clif/internal/log"
	"github.com/cfmleditor/clif/internal/supervise"
)

// settingsKey is the section of workspace/didChangeConfiguration's settings
// that is clif's, for an editor that sends every server's settings together.
const settingsKey = "clif"

// editorSettingsOf is the clif settings a workspace/didChangeConfiguration
// carries: its settings' "clif" object when it has one (an editor that sends
// a whole settings tree), else the settings themselves (one that sends each
// server its own), in the shape of .clif.json either way. It answers nil for
// none: null, an empty object, or anything not an object, which an editor
// that has its server ask for settings (workspace/configuration) sends.
func editorSettingsOf(params []byte) []byte {
	var p struct {
		Settings jsontext.Value `json:"settings"`
	}

	if json.Unmarshal(params, &p) != nil {
		return nil
	}

	var fields map[string]jsontext.Value
	if json.Unmarshal(p.Settings, &fields) != nil || len(fields) == 0 {
		return nil
	}

	settings := p.Settings

	if own, ok := fields[settingsKey]; ok {
		var inner map[string]jsontext.Value
		if json.Unmarshal(own, &inner) != nil || len(inner) == 0 {
			return nil
		}

		settings = own
	}

	compact := bytes.Clone(settings)
	if err := (*jsontext.Value)(&compact).Compact(); err != nil {
		return nil
	}

	return compact
}

// replayedSettings is the editor settings the supervisor carried into a
// replayed initialize (supervise.SettingsField), nil when there are none.
func replayedSettings(initParams []byte) []byte {
	var p map[string]jsontext.Value
	if json.Unmarshal(initParams, &p) != nil {
		return nil
	}

	if raw, ok := p[supervise.SettingsField]; ok {
		return editorSettingsOf(raw)
	}

	return nil
}

// editorConfigs is the editor's configuration: its initializationOptions with
// its settings (workspace/didChangeConfiguration) over them.
func (s *Server) editorConfigs() *config.JSON {
	s.mu.RLock()
	settings := s.editorSettings
	s.mu.RUnlock()

	return config.Merge(parseEditorConfig(s.editorOptions), parseEditorConfig(settings))
}

func parseEditorConfig(raw []byte) *config.JSON {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}

	var c config.JSON
	if json.Unmarshal(raw, &c) != nil {
		return nil
	}

	return &c
}

// handleDidChangeConfiguration applies the editor's settings as
// .clif.json's are applied when the file changes (applyConfigChange): under
// the file, over initializationOptions; linting in place, the rest by a
// restart. Settings that leave the session's configuration as it is change
// nothing, so an editor that sends at startup what it sent at initialize
// costs nothing.
func (s *Server) handleDidChangeConfiguration(_ context.Context, rawParams []byte) (any, error) {
	settings := editorSettingsOf(rawParams)

	s.mu.Lock()
	same := bytes.Equal(settings, s.editorSettings)
	s.editorSettings = settings
	s.mu.Unlock()

	// Before initialize, the settings are kept for it to read.
	if same || !s.initialized {
		return nil, nil
	}

	// Off the read loop: applying linting lints every open document again.
	s.safeGo("didChangeConfiguration", func() { s.applyEditorSettings(context.Background()) })

	return nil, nil
}

// applyEditorSettings applies the session's configuration once the editor's
// settings have changed.
func (s *Server) applyEditorSettings(ctx context.Context) {
	var linting *config.Linting

	if cfg := s.editorConfigs(); cfg != nil && cfg.Linting != nil {
		l := *cfg.Linting
		linting = &l
	}

	s.mu.Lock()
	s.editorLinting = linting
	s.mu.Unlock()

	var fileCfg *config.JSON

	if s.lintConfigPath != "" {
		if fileCfg = s.readConfigFile(s.lintConfigPath); fileCfg == nil {
			s.log.Warn("editor settings changed but the config file could not be read; keeping the settings", cflog.String("path", s.lintConfigPath))

			return
		}
	}

	s.applyConfigChange(ctx, fileCfg, "the editor's clif settings")
}
