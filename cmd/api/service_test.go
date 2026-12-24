package api

import (
	"cmp"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGenerateServiceBindsMultipartBody(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, GenerateService(ServiceOptions{
		Name:      "multipart",
		OutputDir: dir,
		SpecPath:  filepath.Join("testdata", "multipart_body.yml"),
		Quiet:     true,
	}))

	gen, err := os.ReadFile(filepath.Join(dir, "multipart", "gen.go"))
	require.NoError(t, err)

	for _, tc := range []struct {
		name    string
		handler string
	}{
		{"inline properties", "UploadInline"},
		{"referenced schema", "UploadReferenced"},
		{"allOf-composed schema", "UploadComposed"},
		{"allOf-wrapped reference", "UploadWrapped"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := multipartHandlerBody(t, string(gen), tc.handler)
			assert.Contains(t, body, "runtime.DecodeMultipart(r, opts.Body,", "form is never decoded into the body struct")
		})
	}
}

func TestGenerateServiceFollowsRefs(t *testing.T) {
	const pet = "type: object\nproperties:\n  name: {type: string}\n"
	serve := func(t *testing.T, handler http.HandlerFunc) string {
		t.Helper()
		srv := httptest.NewServer(handler)
		t.Cleanup(srv.Close)
		return srv.URL
	}
	specWith := func(ref string) string {
		return `openapi: 3.0.3
info: {title: pets, version: "1"}
paths:
  /pet:
    get:
      operationId: getPet
      responses:
        "200":
          description: ok
          content:
            application/json:
              schema: {$ref: "` + ref + `"}
`
	}
	other := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/moved.yml" {
			_, _ = io.WriteString(w, specWith("http://"+r.Host+"/pet.yml"))
			return
		}
		_, _ = io.WriteString(w, pet)
	})

	for _, tc := range []struct {
		name    string
		path    string
		ref     string
		config  string
		wantErr string
	}{
		{name: "same host", ref: "{home}/pet.yml"},
		{name: "same host, relative", ref: "./pet.yml"},
		{name: "other host", ref: other + "/pet.yml", wantErr: other + "/pet.yml: refs to other web hosts need spec.allow-remote-refs: true in the config, or generate -allow-remote-refs"},
		{name: "host the spec was redirected to", path: "/moved.yml", ref: other + "/pet.yml"},
		{name: "spec.path of the config is kept", ref: "./other/pet.yml", config: "spec: {path: '" + other + "/openapi.yml'}\n"},
		{name: "other host allowed in codegen.yml", ref: other + "/pet.yml", config: "spec: {allow-remote-refs: true}\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var home string
			home = serve(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/pet.yml":
					_, _ = io.WriteString(w, pet)
				case "/openapi.yml":
					_, _ = io.WriteString(w, specWith(strings.ReplaceAll(tc.ref, "{home}", home)))
				case "/moved.yml":
					http.Redirect(w, r, other+"/moved.yml", http.StatusFound)
				default:
					http.NotFound(w, r)
				}
			})
			dir := t.TempDir()
			opts := ServiceOptions{Name: "pets", OutputDir: dir, SpecPath: home + cmp.Or(tc.path, "/openapi.yml"), Quiet: true}
			if tc.config != "" {
				opts.CodegenConfigPath = filepath.Join(t.TempDir(), "codegen.yml")
				require.NoError(t, os.WriteFile(opts.CodegenConfigPath, []byte(tc.config), 0o644))
			}

			err := GenerateService(opts)

			gen := filepath.Join(dir, "pets", "gen.go")
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				assert.NoFileExists(t, gen)
				return
			}
			require.NoError(t, err)
			got, err := os.ReadFile(gen)
			require.NoError(t, err)
			assert.Regexp(t, `type Pet struct \{\n\tName +\*string`, string(got))
		})
	}

	t.Run("spec on disk, relative to setup", func(t *testing.T) {
		dir := t.TempDir()
		setup := filepath.Join(dir, "pets", "setup")
		require.NoError(t, os.MkdirAll(setup, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(setup, "pet.yml"), []byte(pet), 0o644))
		spec := filepath.Join(t.TempDir(), "openapi.yml")
		require.NoError(t, os.WriteFile(spec, []byte(specWith("./pet.yml")), 0o644))

		require.NoError(t, GenerateService(ServiceOptions{Name: "pets", OutputDir: dir, SpecPath: spec, Quiet: true}))
	})
}

func TestWriteCompressedSpec(t *testing.T) {
	spec := []byte("openapi: 3.0.0\ninfo:\n  title: t\n  version: 1\npaths: {}\n")

	readBack := func(t *testing.T, dir string) []byte {
		t.Helper()
		f, err := os.Open(filepath.Join(dir, "spec.gz"))
		require.NoError(t, err)
		defer func() { _ = f.Close() }()

		zr, err := gzip.NewReader(f)
		require.NoError(t, err)
		defer func() { _ = zr.Close() }()

		out, err := io.ReadAll(zr)
		require.NoError(t, err)
		return out
	}

	t.Run("writes a spec.gz that decompresses to the input", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, writeCompressedSpec(dir, spec))
		assert.Equal(t, spec, readBack(t, dir))
	})

	t.Run("leaves the plain spec name untouched", func(t *testing.T) {
		// The generated service embeds setup/spec.gz; a name matching the
		// setup/openapi.* glob older services embed would feed them gzip bytes.
		dir := t.TempDir()
		require.NoError(t, writeCompressedSpec(dir, spec))

		entries, err := os.ReadDir(dir)
		require.NoError(t, err)
		require.Len(t, entries, 1)
		assert.Equal(t, "spec.gz", entries[0].Name())
	})

	t.Run("overwrites a stale spec.gz", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "spec.gz"), []byte("stale"), 0644))
		require.NoError(t, writeCompressedSpec(dir, spec))
		assert.Equal(t, spec, readBack(t, dir))
	})

	t.Run("compresses a repetitive spec well below its source size", func(t *testing.T) {
		dir := t.TempDir()
		large := make([]byte, 0, 64*1024)
		for len(large) < 64*1024 {
			large = append(large, "    description: a repeated schema description\n"...)
		}
		require.NoError(t, writeCompressedSpec(dir, large))

		info, err := os.Stat(filepath.Join(dir, "spec.gz"))
		require.NoError(t, err)
		assert.Less(t, info.Size(), int64(len(large))/4)
		assert.Equal(t, large, readBack(t, dir))
	})

	t.Run("errors when the setup directory does not exist", func(t *testing.T) {
		err := writeCompressedSpec(filepath.Join(t.TempDir(), "missing"), spec)
		require.Error(t, err)
	})
}

// multipartHandlerBody returns the generated adapter method that serves handler.
func multipartHandlerBody(t *testing.T, gen, handler string) string {
	t.Helper()

	re := regexp.MustCompile(`(?s)func \(a \*HTTPAdapter\) serve` + handler + `\(.*?\n}\n`)
	match := re.FindString(gen)
	require.NotEmpty(t, match, "no adapter generated for %s", handler)
	return match
}
