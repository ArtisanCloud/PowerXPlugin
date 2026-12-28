package templates

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRenderAll_EmbeddedTemplatesParse(t *testing.T) {
	out := t.TempDir()
	result, err := RenderAll(out, Data{
		PluginID:           "com.powerx.template-test",
		PluginName:         "Template Test",
		PluginSlug:         "template-test",
		PluginDBName:       "com_powerx_template_test",
		Version:            "0.1.0",
		GoVersion:          "1.24",
		BackendModulePath:  "example.com/template-test/backend",
		BackendType:        BackendGoGin,
		FrontendType:       FrontendNuxt,
		BackendPort:        8078,
		FrontendPort:       3131,
		FrameworkVersion:   "v0.0.22",
		FrameworkAdminRef:  "0.0.10",
		FrameworkClientRef: "0.0.11",
		AppFrontendType:    FrontendNuxt,
	}, Options{})
	if err != nil {
		t.Fatalf("RenderAll() error = %v", err)
	}
	for _, file := range []string{"AGENT.md", "AGENTS.md", "docs/ops/dev-runtime.md"} {
		raw, err := os.ReadFile(filepath.Join(out, file))
		if err != nil || !strings.Contains(string(raw), "dev-runtime.md") && !strings.Contains(string(raw), "px-plugin dev runtime") {
			t.Fatal(file, err)
		}
	}
	for _, name := range result.Files {
		if strings.Contains(name, "/backend/bin/") {
			t.Fatal("PRODUCER_BINARY_TEMPLATE_NOT_ALLOWED")
		}
		if strings.HasSuffix(name, "_test.go") {
			t.Fatal("OBSOLETE_PRODUCER_TEST_TEMPLATE_NOT_ALLOWED")
		}
	}
}

func TestNormalizeTargetPath_SelectsOnlyChosenBackendAndFrontend(t *testing.T) {
	tests := []struct {
		name         string
		rel          string
		backendType  string
		frontendType string
		wantPath     string
		wantKeep     bool
	}{
		{
			name:         "keep selected backend path",
			rel:          "backend/go-gin/internal/router/router.go",
			backendType:  "go-gin",
			frontendType: "nuxt",
			wantPath:     "backend/internal/router/router.go",
			wantKeep:     true,
		},
		{
			name:         "drop non selected backend path",
			rel:          "backend/python-fastapi/app/main.py",
			backendType:  "go-gin",
			frontendType: "nuxt",
			wantPath:     "",
			wantKeep:     false,
		},
		{
			name:         "keep selected frontend path",
			rel:          "web-admin/nuxt/app/pages/index.vue",
			backendType:  "go-gin",
			frontendType: "nuxt",
			wantPath:     "web-admin/app/pages/index.vue",
			wantKeep:     true,
		},
		{
			name:         "drop non selected frontend path",
			rel:          "web-admin/next/app/page.tsx",
			backendType:  "go-gin",
			frontendType: "nuxt",
			wantPath:     "",
			wantKeep:     false,
		},
		{
			name:         "keep non variant path",
			rel:          "README.md",
			backendType:  "go-gin",
			frontendType: "nuxt",
			wantPath:     "README.md",
			wantKeep:     true,
		},
	}

	for _, testCase := range tests {
		testCase := testCase
		t.Run(testCase.name, func(t *testing.T) {
			gotPath, gotKeep := normalizeTargetPath(testCase.rel, testCase.backendType, testCase.frontendType)
			if gotPath != testCase.wantPath {
				t.Fatalf("normalizeTargetPath() path = %q, want %q", gotPath, testCase.wantPath)
			}
			if gotKeep != testCase.wantKeep {
				t.Fatalf("normalizeTargetPath() keep = %v, want %v", gotKeep, testCase.wantKeep)
			}
		})
	}
}
