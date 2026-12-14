package server

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"

	"github.com/cfmleditor/clif/internal/config"
	cflog "github.com/cfmleditor/clif/internal/log"
	"github.com/cfmleditor/clif/internal/supervise"
	"go.lsp.dev/jsonrpc2"
	"go.lsp.dev/protocol"
)

// editorSettingsOf is the clif settings a workspace/didChangeConfiguration
// carries: its settings' "clif" object (supervise.SettingsSection) when it
// has one (an editor that sends a whole settings tree), else the settings
// themselves (one that sends each server its own), in the shape of
// .clif.json either way, compacted.
//
// present is false when it carries none: settings that are null, absent or
// not an object, which is what an editor that has its server ask
// (workspace/configuration) sends to say they changed. An empty object, or a
// null or empty "clif" section, is present and nil: settings cleared.
func editorSettingsOf(params []byte) (settings []byte, present bool) {
	var p struct {
		Settings jsontext.Value `json:"settings"`
	}

	if json.Unmarshal(params, &p) != nil {
		return nil, false
	}

	var fields map[string]jsontext.Value
	if json.Unmarshal(p.Settings, &fields) != nil || fields == nil {
		return nil, false
	}

	if own, ok := fields[supervise.SettingsSection]; ok {
		return sectionSettings(own)
	}

	return sectionSettings(p.Settings)
}

// sectionSettings is the settings of one section, compacted: present and nil
// when it is null or empty, not present when it is not an object.
func sectionSettings(raw jsontext.Value) (settings []byte, present bool) {
	var fields map[string]jsontext.Value
	if json.Unmarshal(raw, &fields) != nil {
		return nil, false
	}

	if len(fields) == 0 {
		return nil, true
	}

	compact := bytes.Clone(raw)
	if err := (*jsontext.Value)(&compact).Compact(); err != nil {
		return nil, false
	}

	return compact, true
}

// replayedSettings is the editor settings the supervisor carried into a
// replayed initialize (supervise.SettingsField); present is false when it
// carried none.
func replayedSettings(initParams []byte) (settings []byte, present bool) {
	var p map[string]jsontext.Value
	if json.Unmarshal(initParams, &p) != nil {
		return nil, false
	}

	if raw, ok := p[supervise.SettingsField]; ok {
		return editorSettingsOf(raw)
	}

	return nil, false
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
// costs nothing. A notification that carries none says they changed, for the
// server to ask (pullSettings).
func (s *Server) handleDidChangeConfiguration(_ context.Context, rawParams []byte) (any, error) {
	settings, present := editorSettingsOf(rawParams)
	if !present {
		if s.initialized {
			s.safeGo("pullSettings", func() { s.pullSettings(context.Background()) })
		}

		return nil, nil
	}

	// Before initialize, the settings are kept for it to read.
	if !s.setEditorSettings(settings) || !s.initialized {
		return nil, nil
	}

	// Off the read loop: applying linting lints every open document again.
	s.safeGo("didChangeConfiguration", func() { s.applyEditorSettings(context.Background()) })

	return nil, nil
}

// setEditorSettings records settings as the editor's, and reports whether
// they differ from what it had.
func (s *Server) setEditorSettings(settings []byte) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	if bytes.Equal(settings, s.editorSettings) {
		return false
	}

	s.editorSettings = settings

	return true
}

// pullSettings asks the editor for its clif settings (workspace/configuration)
// and applies them as a didChangeConfiguration carrying them is applied.
//
// VS Code's client, among others, does not send settings: it sends a
// didChangeConfiguration with none, and answers the server's request for the
// section. So the server asks once the client says it is initialized, and
// again whenever it is told they changed. The supervisor keeps the answer,
// and a server it restarts is given it in the initialize it replays, so that
// the same answer asked for again is no change.
func (s *Server) pullSettings(ctx context.Context) {
	if !s.clientConfiguration || s.conn == nil {
		return
	}

	jsonrpc2.Async(ctx)

	var items []jsontext.Value

	params := &protocol.ConfigurationParams{Items: []protocol.ConfigurationItem{{Section: new(supervise.SettingsSection)}}}
	if _, err := s.conn.Call(ctx, protocol.MethodWorkspaceConfiguration, params, &items); err != nil || len(items) == 0 {
		return
	}

	// A null section, as for an editor with no clif settings, is none.
	if settings, present := sectionSettings(items[0]); present && s.setEditorSettings(settings) {
		s.applyEditorSettings(ctx)
	}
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
