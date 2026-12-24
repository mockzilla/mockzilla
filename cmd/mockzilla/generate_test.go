package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGenerateCommand(t *testing.T) {
	dir := t.TempDir()
	spec := filepath.Join(dir, "openapi.yml")
	require.NoError(t, os.WriteFile(spec, []byte(`
openapi: 3.0.0
info: {title: t, version: "1"}
paths: {}
components:
  schemas:
    Pet:
      type: object
      properties:
        name: {type: string}
`), 0o644))
	out := filepath.Join(dir, "api", "gen.go")

	tests := []struct {
		name     string
		argv     []string
		wantCode int
		wantErr  string
		wantFile bool
	}{
		{name: "writes models", argv: []string{"generate", spec, "-o", out, "-package", "api"}, wantFile: true},
		{
			name:     "messages name mockzilla",
			argv:     []string{"generate", "a.yml", "b.yml"},
			wantCode: 2,
			wantErr:  "mockzilla: generate takes at most one spec, got 2\n",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := runGenerate(tc.argv, &stdout, &stderr)

			assert.Equal(t, tc.wantCode, code)
			assert.Equal(t, tc.wantErr, stderr.String())
			if !tc.wantFile {
				return
			}
			got, err := os.ReadFile(out)
			require.NoError(t, err)
			assert.Contains(t, string(got), "package api\n")
			assert.Contains(t, string(got), "type Pet struct {")
		})
	}
}

func TestGenerateCommandRemoteRefs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "type: object\nproperties:\n  name: {type: string}\n")
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	spec := filepath.Join(dir, "openapi.yml")
	require.NoError(t, os.WriteFile(spec, []byte(`openapi: 3.0.0
info: {title: t, version: "1"}
paths: {}
components:
  schemas:
    Pet: {$ref: "`+srv.URL+`/pet.yml"}
`), 0o644))
	out := filepath.Join(dir, "gen.go")
	var stdout, stderr bytes.Buffer

	code := runGenerate([]string{"generate", spec, "-o", out}, &stdout, &stderr)
	assert.Equal(t, 1, code)
	assert.Equal(t, "mockzilla: "+spec+":6:17: load referenced file: "+srv.URL+"/pet.yml: refs to other web hosts need "+
		"spec.allow-remote-refs: true in the config, or generate -allow-remote-refs\n", stderr.String())
	assert.NoFileExists(t, out)

	code = runGenerate([]string{"generate", spec, "-o", out, "--allow-remote-refs"}, &stdout, &stderr)
	assert.Equal(t, 0, code)
	assert.FileExists(t, out)
}
