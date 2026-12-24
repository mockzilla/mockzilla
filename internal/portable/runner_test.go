package portable

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/mockzilla/mockzilla/v2/pkg/api"
	"github.com/mockzilla/mockzilla/v2/pkg/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExtractFS(t *testing.T) {
	mapFS := fstest.MapFS{
		"services/petstore/openapi.yml": &fstest.MapFile{Data: []byte("openapi: 3.0.0")},
		"services/petstore/config.yml":  &fstest.MapFile{Data: []byte("latency: 100ms")},
		"app.yml":                       &fstest.MapFile{Data: []byte("port: 3000")},
	}

	dir := t.TempDir()
	err := extractFS(mapFS, dir)
	require.NoError(t, err)

	t.Run("extracts nested files", func(t *testing.T) {
		assert.True(t, fileExists(filepath.Join(dir, "services", "petstore", "openapi.yml")))
		assert.True(t, fileExists(filepath.Join(dir, "services", "petstore", "config.yml")))
	})

	t.Run("extracts root files", func(t *testing.T) {
		assert.True(t, fileExists(filepath.Join(dir, "app.yml")))
	})
}

func TestExtractFS_Empty(t *testing.T) {
	require.NoError(t, extractFS(fstest.MapFS{}, t.TempDir()))
}

func TestFileExists(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "ok.txt")
	require.NoError(t, os.WriteFile(p, []byte("hi"), 0o644))
	assert.True(t, fileExists(p))
	assert.False(t, fileExists(filepath.Join(dir, "nope.txt")))
}

// TestIntegration_ServicesRoot exercises the full pipeline: a root dir
// with services/<name>/{spec,config,context}, no app.yml, served via
// the public Run-like flow (router, registerService, real HTTP).
func TestIntegration_ServicesRoot(t *testing.T) {
	specBytes := loadTestSpec(t, "petstore.yml")

	root := t.TempDir()
	svcDir := filepath.Join(root, "services", "petstore")
	require.NoError(t, os.MkdirAll(svcDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(svcDir, "openapi.yml"), specBytes, 0o644))

	services, err := resolveServices([]string{root})
	require.NoError(t, err)
	require.Len(t, services, 1)
	assert.Equal(t, "petstore", services[0].Name)

	router := testRouter(t)
	_ = api.CreateServiceRoutes(router)
	handlers := make(map[string]*swappableHandler)
	require.NoError(t, registerService(router, services[0], nil, handlers, &sync.WaitGroup{}))

	ts := httptest.NewServer(router)
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/petstore/pets")
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
}

// TestIntegration_SingleServiceFolder exercises the single-folder
// shorthand. The service identity comes from inside the folder:
// config.yml `name:` or a non-generic spec basename. The folder's own
// basename is not used as a fallback. Here `mount:` in config.yml
// pins the URL prefix regardless.
func TestIntegration_SingleServiceFolder(t *testing.T) {
	specBytes := loadTestSpec(t, "petstore.yml")

	dir := filepath.Join(t.TempDir(), "anything")
	require.NoError(t, os.Mkdir(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "openapi.yml"), specBytes, 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config.yml"),
		[]byte("name: pets\nlatency: 0ms\nmount: pets/v2\n"), 0o644))

	services, err := resolveServices([]string{dir})
	require.NoError(t, err)
	require.Len(t, services, 1)
	assert.Equal(t, "pets", services[0].Name)

	router := testRouter(t)
	_ = api.CreateServiceRoutes(router)
	handlers := make(map[string]*swappableHandler)
	require.NoError(t, registerService(router, services[0], nil, handlers, &sync.WaitGroup{}))

	ts := httptest.NewServer(router)
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/pets/v2/pets")
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
}

// TestIntegration_PackageRoundtrip builds a .mockz with the new
// per-service shape, resolves it, registers, and hits the mock API.
func TestIntegration_PackageRoundtrip(t *testing.T) {
	specBytes := loadTestSpec(t, "petstore.yml")

	pkg := buildPackage(t, t.TempDir(), "test.mockz", map[string][]byte{
		"services/petstore/openapi.yml":       specBytes,
		"services/petstore/config.yml":        []byte("latency: 1ms"),
		"services/petstore/health/index.json": []byte(`{"ok":false}`),
		"services/petstore/health/meta.json":  []byte(`{"status":503,"headers":{"Retry-After":"30"}}`),
		"app.yml":                             []byte("port: 0"),
	})

	services, err := resolveServices([]string{pkg})
	require.NoError(t, err)
	require.Len(t, services, 1)

	router := testRouter(t)
	_ = api.CreateServiceRoutes(router)
	handlers := make(map[string]*swappableHandler)
	require.NoError(t, registerService(router, services[0], nil, handlers, &sync.WaitGroup{}))

	ts := httptest.NewServer(router)
	defer ts.Close()
	resp, err := http.Get(ts.URL + "/petstore/pets")
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	respH, err := http.Get(ts.URL + "/petstore/health")
	require.NoError(t, err)
	defer func() { _ = respH.Body.Close() }()
	assert.Equal(t, http.StatusServiceUnavailable, respH.StatusCode)
	assert.Equal(t, "30", respH.Header.Get("Retry-After"))
}

// TestIntegration_MergeSpecAndStatic confirms the user-facing rule for
// "spec + static endpoints in same folder": the spec keeps driving its
// own endpoints, each static file either overrides the spec's response
// for that (path, method) or adds a new endpoint, and the spec file
// itself is also served at `GET /<filename>` as a literal asset so it
// stays fetchable for documentation. Folder has only a generic
// `openapi.yml`, so the folder basename ("merged-svc") provides the
// service name and mount.
func TestIntegration_MergeSpecAndStatic(t *testing.T) {
	specBytes := loadTestSpec(t, "petstore.yml")

	dir := filepath.Join(t.TempDir(), "merged-svc")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "pets", "{petId}", "get"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "extra", "get"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "openapi.yml"), specBytes, 0o644))
	require.NoError(t, os.WriteFile(
		filepath.Join(dir, "pets", "{petId}", "get", "index.json"),
		[]byte(`{"id":"static","name":"fixture"}`), 0o644,
	))
	require.NoError(t, os.WriteFile(
		filepath.Join(dir, "extra", "get", "index.json"),
		[]byte(`{"extra":true}`), 0o644,
	))
	require.NoError(t, os.WriteFile(
		filepath.Join(dir, "extra", "get", "meta.json"),
		[]byte(`{"status":201,"headers":{"X-Source":"static"}}`), 0o644,
	))

	services, err := resolveServices([]string{dir})
	require.NoError(t, err)
	require.Len(t, services, 1)
	assert.Equal(t, "merged-svc", services[0].Name)

	router := testRouter(t)
	_ = api.CreateServiceRoutes(router)
	handlers := make(map[string]*swappableHandler)
	require.NoError(t, registerService(router, services[0], nil, handlers, &sync.WaitGroup{}))

	ts := httptest.NewServer(router)
	defer ts.Close()

	// 1. Spec endpoint /pets is untouched; comes from generator.
	resp, err := http.Get(ts.URL + "/merged-svc/pets")
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	// 2. Static override for /pets/{petId} returns the fixture body.
	respO, err := http.Get(ts.URL + "/merged-svc/pets/42")
	require.NoError(t, err)
	defer func() { _ = respO.Body.Close() }()
	assert.Equal(t, http.StatusOK, respO.StatusCode)
	body, _ := io.ReadAll(respO.Body)
	assert.Contains(t, string(body), `"id":"static"`)
	assert.Contains(t, string(body), `"name":"fixture"`)

	// 3. New endpoint /extra wasn't in the spec; comes from static,
	// with status and headers from its meta.json.
	respE, err := http.Get(ts.URL + "/merged-svc/extra")
	require.NoError(t, err)
	defer func() { _ = respE.Body.Close() }()
	assert.Equal(t, http.StatusCreated, respE.StatusCode)
	assert.Equal(t, "static", respE.Header.Get("X-Source"))

	// 4. The spec file is NOT re-served as one of its own endpoints.
	// (It was the input; surfacing it as a regular endpoint would be
	// confusing and noisy in the UI route list.)
	respA, err := http.Get(ts.URL + "/merged-svc/openapi.yml")
	require.NoError(t, err)
	defer func() { _ = respA.Body.Close() }()
	assert.Equal(t, http.StatusNotFound, respA.StatusCode)
}

// TestIntegration_ImplicitGetStatic confirms the simpler convention
// where `<path>/index.<ext>` (no method dir) implies GET, plus
// `index.<ext>` at the service root serves the service's root URL.
// The folder has no spec/config signal, so the folder basename ("apisvc")
// provides the service name and mount prefix.
func TestIntegration_ImplicitGetStatic(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "apisvc")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "index.json"),
		[]byte(`{"service":"root"}`), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "v1", "users"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "v1", "users", "index.json"),
		[]byte(`[{"id":1}]`), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "v2", "me"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "v2", "me", "index.json"),
		[]byte(`{"id":"me"}`), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "v1", "users", "post"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "v1", "users", "post", "index.json"),
		[]byte(`{"created":true}`), 0o644))

	services, err := resolveServices([]string{dir})
	require.NoError(t, err)
	require.Len(t, services, 1)
	assert.Equal(t, "apisvc", services[0].Name, "folder basename fallback supplies the name")

	router := testRouter(t)
	_ = api.CreateServiceRoutes(router)
	handlers := make(map[string]*swappableHandler)
	require.NoError(t, registerService(router, services[0], nil, handlers, &sync.WaitGroup{}))

	ts := httptest.NewServer(router)
	defer ts.Close()

	for _, c := range []struct {
		method, path, wantSubstr string
	}{
		{"GET", "/apisvc/", `"service":"root"`},
		{"GET", "/apisvc/v1/users", `"id":1`},
		{"GET", "/apisvc/v2/me", `"id":"me"`},
		{"POST", "/apisvc/v1/users", `"created":true`},
	} {
		req, _ := http.NewRequest(c.method, ts.URL+c.path, nil)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		assert.Equal(t, http.StatusOK, resp.StatusCode, "%s %s", c.method, c.path)
		assert.Contains(t, string(body), c.wantSubstr, "%s %s body", c.method, c.path)
	}
}

// TestIntegration_StaticMeta covers the optional meta.json sidecar:
// status and headers for the index file next to it, a Content-Type
// override, a non-2xx body served verbatim, a bodiless endpoint from a
// meta.json alone, and the sidecar itself never being served. The top-level pair also proves a root meta.json
// is not mistaken for the service spec.
func TestIntegration_StaticMeta(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "metasvc")
	write := func(rel, content string) {
		path := filepath.Join(dir, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	}
	write("index.json", `{"service":"root"}`)
	write("meta.json", `{"status":203}`)
	write("users/post/index.json", `{"id":42}`)
	write("users/post/meta.json", `{"status":201,"headers":{"Location":"/users/42","X-Request-Id":"abc"}}`)
	write("missing/index.json", `{"title":"missing"}`)
	write("missing/meta.json", `{"status":404,"headers":{"Content-Type":"application/problem+json"}}`)
	write("plain/index.json", `{"plain":true}`)
	write("gone/delete/meta.json", `{"status":204,"headers":{"X-Deleted":"yes"}}`)

	services, err := resolveServices([]string{dir})
	require.NoError(t, err)
	require.Len(t, services, 1)

	router := testRouter(t)
	_ = api.CreateServiceRoutes(router)
	handlers := make(map[string]*swappableHandler)
	require.NoError(t, registerService(router, services[0], nil, handlers, &sync.WaitGroup{}))

	ts := httptest.NewServer(router)
	defer ts.Close()

	for _, c := range []struct {
		method, path string
		wantStatus   int
		wantHeaders  map[string]string
		wantBody     string
	}{
		{"GET", "/metasvc/", http.StatusNonAuthoritativeInfo,
			map[string]string{"Content-Type": "application/json"},
			`{"service":"root"}`},
		{"POST", "/metasvc/users", http.StatusCreated,
			map[string]string{"Location": "/users/42", "X-Request-Id": "abc", "Content-Type": "application/json"},
			`{"id":42}`},
		{"GET", "/metasvc/missing", http.StatusNotFound,
			map[string]string{"Content-Type": "application/problem+json"},
			`{"title":"missing"}`},
		{"GET", "/metasvc/plain", http.StatusOK,
			map[string]string{"Content-Type": "application/json"},
			`{"plain":true}`},
		{"DELETE", "/metasvc/gone", http.StatusNoContent,
			map[string]string{"X-Deleted": "yes", "Content-Type": ""},
			""},
	} {
		req, _ := http.NewRequest(c.method, ts.URL+c.path, nil)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		assert.Equal(t, c.wantStatus, resp.StatusCode, "%s %s", c.method, c.path)
		for name, value := range c.wantHeaders {
			assert.Equal(t, value, resp.Header.Get(name), "%s %s header %s", c.method, c.path, name)
		}
		assert.Equal(t, c.wantBody, string(body), "%s %s body", c.method, c.path)
	}

	resp, err := http.Get(ts.URL + "/metasvc/missing/meta.json")
	require.NoError(t, err)
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
	assert.Contains(t, string(body), "no matching operation")
}

// TestIntegration_ScannerSkipsNoisyDirs verifies that node_modules /
// .git / dotted dirs inside a service folder don't surface stray
// endpoints (and don't crash the scan). A top-level `index.json`
// anchors `scansvc/` as a single service so the implicit
// services-root path stays out of the way.
func TestIntegration_ScannerSkipsNoisyDirs(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "scansvc")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "index.json"),
		[]byte(`{"service":"root"}`), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "v1", "get"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "v1", "get", "index.json"),
		[]byte(`{"ok":true}`), 0o644))
	for _, noise := range []string{"node_modules", ".git", "_vendor"} {
		bogus := filepath.Join(dir, noise, "bogus", "get")
		require.NoError(t, os.MkdirAll(bogus, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(bogus, "index.json"),
			[]byte(`{"hidden":true}`), 0o644))
	}

	services, err := resolveServices([]string{dir})
	require.NoError(t, err)
	require.Len(t, services, 1)
	assert.Equal(t, "scansvc", services[0].Name)

	router := testRouter(t)
	_ = api.CreateServiceRoutes(router)
	handlers := make(map[string]*swappableHandler)
	require.NoError(t, registerService(router, services[0], nil, handlers, &sync.WaitGroup{}))

	ts := httptest.NewServer(router)
	defer ts.Close()

	// Real endpoint is up under the service mount.
	resp, err := http.Get(ts.URL + "/scansvc/v1")
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	// Noise paths must NOT have been registered.
	for _, p := range []string{"/scansvc/node_modules/bogus", "/scansvc/.git/bogus", "/scansvc/_vendor/bogus"} {
		r, err := http.Get(ts.URL + p)
		require.NoError(t, err)
		_ = r.Body.Close()
		assert.Equal(t, http.StatusNotFound, r.StatusCode, "expected 404 for %s", p)
	}
}

// TestIntegration_ImplicitServicesRoot verifies the "folder of services
// without an explicit services/ wrapper" detection: a folder containing
// only subdirectories (no top-level spec, no config.yml, no top-level
// index.<ext>) is treated as a services-root, with each subdir becoming
// its own service. Noise dirs (.git, node_modules, …) are skipped.
func TestIntegration_ImplicitServicesRoot(t *testing.T) {
	root := filepath.Join(t.TempDir(), "apis")
	require.NoError(t, os.MkdirAll(root, 0o755))

	// Real service: apis/petstore/pets/post/index.json -> POST /petstore/pets
	require.NoError(t, os.MkdirAll(filepath.Join(root, "petstore", "pets", "post"), 0o755))
	require.NoError(t, os.WriteFile(
		filepath.Join(root, "petstore", "pets", "post", "index.json"),
		[]byte(`{"created":true}`), 0o644))

	// Another service via openapi.yml: apis/orders/openapi.yml
	require.NoError(t, os.MkdirAll(filepath.Join(root, "orders"), 0o755))
	require.NoError(t, os.WriteFile(
		filepath.Join(root, "orders", "openapi.yml"),
		[]byte("openapi: 3.0.0\ninfo: {title: x, version: '1'}\npaths: {}\n"), 0o644))

	// Noise subdir that must not become a service.
	require.NoError(t, os.MkdirAll(filepath.Join(root, ".git", "objects"), 0o755))

	services, err := resolveServices([]string{root})
	require.NoError(t, err)

	names := make([]string, 0, len(services))
	for _, s := range services {
		names = append(names, s.Name)
	}
	assert.ElementsMatch(t, []string{"petstore", "orders"}, names)

	router := testRouter(t)
	_ = api.CreateServiceRoutes(router)
	handlers := make(map[string]*swappableHandler)
	for _, svc := range services {
		require.NoError(t, registerService(router, svc, nil, handlers, &sync.WaitGroup{}))
	}

	ts := httptest.NewServer(router)
	defer ts.Close()

	req, _ := http.NewRequest("POST", ts.URL+"/petstore/pets", nil)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
}

func TestAnyServiceClaimsRoot(t *testing.T) {
	rootSvc := []Service{{Name: ""}}
	named := []Service{{Name: "petstore"}}

	cases := []struct {
		name     string
		services []Service
		fl       flags
		want     bool
	}{
		{"empty-name service with no mount flag claims root", rootSvc, flags{}, true},
		{"named service with no mount flag does not claim root", named, flags{}, false},
		{"--mount=/ forces root regardless of name", named, flags{mount: "/"}, true},
		{"--mount=/foo/bar relocates the root-name service away from /", rootSvc, flags{mount: "/foo/bar"}, false},
		{"--mount=foo/bar (no leading /) also relocates away from /", rootSvc, flags{mount: "foo/bar"}, false},
		{"no services no flag means no root claim", nil, flags{}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, anyServiceClaimsRoot(c.services, c.fl))
		})
	}
}

// TestIntegration_ConvenienceFlags verifies --latency/--mount/--errors
// take effect for a single-spec invocation.
func TestIntegration_ConvenienceFlags(t *testing.T) {
	specBytes := loadTestSpec(t, "petstore.yml")
	dir := t.TempDir()
	spec := filepath.Join(dir, "petstore.yml")
	require.NoError(t, os.WriteFile(spec, specBytes, 0o644))

	services, err := resolveServices([]string{spec})
	require.NoError(t, err)
	require.Len(t, services, 1)

	overrides, err := buildOverrides(flags{
		latency: "1ms",
		mount:   "pets/v9",
	})
	require.NoError(t, err)
	require.NotNil(t, overrides)

	router := testRouter(t)
	_ = api.CreateServiceRoutes(router)
	handlers := make(map[string]*swappableHandler)
	require.NoError(t, registerService(router, services[0], overrides, handlers, &sync.WaitGroup{}))

	ts := httptest.NewServer(router)
	defer ts.Close()
	resp, err := http.Get(ts.URL + "/pets/v9/pets")
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
}

// TestIntegration_StaticFallbackWithMount verifies that the static-file
// fallback (single non-spec JSON arg) combines correctly with --mount,
// including the trailing-slash form that users tend to pass.
func TestIntegration_StaticFallbackWithMount(t *testing.T) {
	cases := []struct {
		name      string
		mount     string
		wantRoute string
	}{
		{"plain mount path", "/foo/bar", "/foo/bar/"},
		{"trailing-slash mount path", "/foo/bar/", "/foo/bar/"},
		{"no-leading-slash mount path", "foo/bar", "/foo/bar/"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			staticFile := filepath.Join(dir, "hello.json")
			require.NoError(t, os.WriteFile(staticFile, []byte(`{"hi":"there"}`), 0o644))

			services, err := resolveServices([]string{staticFile})
			require.NoError(t, err)
			require.Len(t, services, 1)
			assert.Empty(t, services[0].Name)

			overrides, err := buildOverrides(flags{mount: c.mount})
			require.NoError(t, err)
			require.NotNil(t, overrides)

			router := testRouter(t)
			handlers := make(map[string]*swappableHandler)
			require.NoError(t, registerService(router, services[0], overrides, handlers, &sync.WaitGroup{}))

			ts := httptest.NewServer(router)
			defer ts.Close()
			resp, err := http.Get(ts.URL + c.wantRoute)
			require.NoError(t, err)
			defer func() { _ = resp.Body.Close() }()
			assert.Equal(t, http.StatusOK, resp.StatusCode)
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			assert.JSONEq(t, `{"hi":"there"}`, string(body))
		})
	}
}

func TestBuildSetupBindsListenerBeforeServing(t *testing.T) {
	dir := t.TempDir()
	spec := filepath.Join(dir, "openapi.yml")
	require.NoError(t, os.WriteFile(spec, []byte("openapi: 3.0.0\ninfo:\n  title: t\n  version: \"1\"\npaths: {}\n"), 0o644))

	setup, err := BuildSetup([]string{spec, "--port", "0"})
	require.NoError(t, err)
	require.NotEmpty(t, setup.listeners, "BuildSetup must bind the listener before registering services")
	t.Cleanup(func() { closeAll(setup.listeners) })

	addr := fmt.Sprintf("127.0.0.1:%d", setup.listeners[0].Addr().(*net.TCPAddr).Port)

	// Bound before Serve, so a connection here queues in the backlog, not refused.
	conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	require.NoError(t, err)
	_ = conn.Close()

	srv := &http.Server{Handler: setup.Router}
	go func() { _ = srv.Serve(setup.listeners[0]) }()
	t.Cleanup(func() { _ = srv.Close() })

	resp, err := http.Get("http://" + addr + "/healthz")
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	assert.Equal(t, http.StatusOK, resp.StatusCode)
}

func TestBuildSetupHidesDisabledURLs(t *testing.T) {
	spec := "openapi: 3.0.0\ninfo:\n  title: t\n  version: \"1\"\npaths: {}\n"

	t.Run("Env switches with no app.yml", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "openapi.yml"), []byte(spec), 0o644))
		t.Setenv("ROUTER_HISTORY_DISABLE_URL", "true")
		t.Setenv("ROUTER_REPLAY_ENABLED", "false")

		setup, err := BuildSetup([]string{dir, "--port", "0"})
		require.NoError(t, err)
		t.Cleanup(func() { closeAll(setup.listeners) })

		assert.Empty(t, setup.AppCfg.History.URL)
		assert.Empty(t, setup.AppCfg.Replay.URL)
	})

	t.Run("A bad value in another env var leaves the switches applied", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "openapi.yml"), []byte(spec), 0o644))
		t.Setenv("ROUTER_HISTORY_ENABLED", "yes")
		t.Setenv("ROUTER_HISTORY_DISABLE_URL", "true")
		t.Setenv("ROUTER_REPLAY_DISABLE_URL", "true")
		t.Setenv("MOCKZILLA_BASIC_AUTH_USER", "admin")

		setup, err := BuildSetup([]string{dir, "--port", "0"})
		require.NoError(t, err)
		t.Cleanup(func() { closeAll(setup.listeners) })

		assert.Empty(t, setup.AppCfg.History.URL)
		assert.Empty(t, setup.AppCfg.Replay.URL)
		assert.Equal(t, "admin", setup.AppCfg.BasicAuth.User)
	})
}

func TestBuildSetupKeepsAppYmlOnBadEnv(t *testing.T) {
	spec := "openapi: 3.0.0\ninfo:\n  title: t\n  version: \"1\"\npaths: {}\n"
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "openapi.yml"), []byte(spec), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.yml"),
		[]byte("basicAuth:\n  user: admin\n  password: secret\n"), 0o644))
	t.Setenv("ROUTER_HISTORY_ENABLED", "yes")

	setup, err := BuildSetup([]string{dir, "--port", "0"})
	require.NoError(t, err)
	t.Cleanup(func() { closeAll(setup.listeners) })

	assert.Equal(t, "admin", setup.AppCfg.BasicAuth.User)
	assert.Equal(t, "secret", setup.AppCfg.BasicAuth.Password)
}

func TestBuildSetupRefusesBadAllowHosts(t *testing.T) {
	spec := "openapi: 3.0.0\ninfo:\n  title: t\n  version: \"1\"\npaths: {}\n"

	t.Run("Bad entry in app.yml stops startup", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "openapi.yml"), []byte(spec), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "app.yml"), []byte("upstream:\n  allowHosts: [\"http://x.com\"]\n"), 0o644))

		_, err := BuildSetup([]string{dir, "--port", "0"})
		assert.ErrorIs(t, err, config.ErrInvalidAllowHosts)
	})

	t.Run("Bad entry in the env var stops startup", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "openapi.yml"), []byte(spec), 0o644))
		t.Setenv("APP_UPSTREAM_ALLOW_HOSTS", "ok.com,a.*.com")

		_, err := BuildSetup([]string{dir, "--port", "0"})
		assert.ErrorIs(t, err, config.ErrInvalidAllowHosts)
	})
}
