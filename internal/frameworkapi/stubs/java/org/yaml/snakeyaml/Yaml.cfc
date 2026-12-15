// Stub for org.yaml.snakeyaml.Yaml
component {
	org.yaml.snakeyaml.Yaml function init(any options) {}
	any function load(required any yaml) {}
	any function loadAll(required any yaml) {}
	any function loadAs(required any yaml, required any type) {}
	string function dump(required any data) {}
	string function dumpAll(required any data) {}
	string function dumpAsMap(required any data) {}
	any function parse(required any reader) {}
	any function compose(required any reader) {}
}
