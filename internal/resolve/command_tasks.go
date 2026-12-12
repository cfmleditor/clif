package resolve

import (
	"encoding/json"
	"path/filepath"
	"strings"
)

// CommandBox tasks can live outside build/. Read the literal task paths
// from workspace scripts once when creating the resolver. Never execute
// scripts, expand variables, or infer a task just from its filename.
func commandBoxTasks(r *Resolver) map[string]bool {
	if r.FS == nil || r.Stubs.Path("commandbox.system.BaseTask") == "" {
		return nil
	}

	tasks := map[string]bool{}

	for _, root := range r.WorkspaceFolders {
		path := filepath.Join(root, "box.json")

		info, err := r.FS.Stat(path)
		if err != nil || !info.Mode().IsRegular() || info.Size() > 2<<20 {
			continue
		}

		data, err := r.FS.ReadFile(path)

		var box struct {
			Scripts map[string]json.RawMessage `json:"scripts"`
		}
		if err != nil || json.Unmarshal(data, &box) != nil {
			continue
		}

		for _, raw := range box.Scripts {
			var script string
			if json.Unmarshal(raw, &script) != nil {
				continue
			}

			if file := taskScriptPath(script); file != "" {
				tasks[filepath.Join(root, file)] = true
			}
		}
	}

	return tasks
}

func taskScriptPath(script string) string {
	fields := strings.Fields(script)
	if len(fields) < 3 || !strings.EqualFold(fields[0], "task") || !strings.EqualFold(fields[1], "run") {
		return ""
	}

	file := fields[2]
	if key, value, ok := strings.Cut(file, "="); ok {
		if !strings.EqualFold(key, "taskFile") {
			return ""
		}

		file = value
	}

	if !strings.EqualFold(filepath.Ext(file), ".cfc") || !filepath.IsLocal(file) || strings.ContainsAny(file, "$#{}*?;|&:\\\"'") {
		return ""
	}

	return filepath.Clean(file)
}
