package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func TestOpenAPIMatchesRoutes(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "docs", "api", "openapi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Paths map[string]map[string]any `yaml:"paths"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	documented := make(map[string]bool)
	for path, methods := range doc.Paths {
		for method := range methods {
			switch method {
			case "get", "post", "put", "delete", "patch", "head", "options":
				documented[strings.ToUpper(method)+" "+path] = true
			}
		}
	}
	implemented := make(map[string]bool)
	for _, route := range (&Server{}).routeDefs() {
		implemented[route.method+" "+route.pattern] = true
		if !documented[route.method+" "+route.pattern] {
			t.Errorf("route %s %s is missing from OpenAPI", route.method, route.pattern)
		}
	}
	for route := range documented {
		if !implemented[route] {
			t.Errorf("OpenAPI documents unknown route %s", route)
		}
	}
}
