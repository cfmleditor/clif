package path

// Shorthands and reference implementations the tests use and the program does
// not, kept here so that the shipped code holds only what runs.

// LoadAppMappings returns cached Application.cfc mappings for appDir,
// loading and parsing them on first access.
func LoadAppMappings(appDir string) map[string]string {
	return LoadAppMappingsWithInitial(appDir, nil)
}
