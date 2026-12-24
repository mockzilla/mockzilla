package portable

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/mockzilla/mockzilla/v2/pkg/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setContainer(t *testing.T, inside bool) {
	t.Helper()
	markers := containerMarkers
	t.Cleanup(func() { containerMarkers = markers })
	t.Setenv("KUBERNETES_SERVICE_HOST", "")

	containerMarkers = nil
	if inside {
		containerMarkers = []string{t.TempDir()}
	}
}

func hasIPv6() bool {
	l, err := net.Listen("tcp", "[::1]:0")
	if err != nil {
		return false
	}
	_ = l.Close()
	return true
}

func TestBuildSetupListenAddress(t *testing.T) {
	loopback := []string{"127.0.0.1"}
	if hasIPv6() {
		loopback = append(loopback, "::1")
	}

	tests := []struct {
		name      string
		container bool
		appYml    string
		env       string
		args      []string
		want      []string
	}{
		{name: "This machine only by default", want: loopback},
		{name: "All interfaces in a container", container: true, want: []string{"all"}},
		{name: "Address from app.yml", appYml: "host: 0.0.0.0\n", want: []string{"all"}},
		{name: "Env wins over app.yml", appYml: "host: 0.0.0.0\n", env: "127.0.0.1", want: []string{"127.0.0.1"}},
		{name: "Flag wins over env", env: "127.0.0.1", args: []string{"--host", "0.0.0.0"}, want: []string{"all"}},
		{name: "Flag with an IPv6 wildcard", args: []string{"--host", "::"}, want: []string{"all"}},
		{name: "Localhost in a container", container: true, args: []string{"--host", "localhost"}, want: loopback},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setContainer(t, tt.container)
			t.Setenv("APP_HOST", tt.env)

			dir := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(dir, "openapi.yml"),
				[]byte("openapi: 3.0.0\ninfo:\n  title: t\n  version: \"1\"\npaths: {}\n"), 0o644))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "app.yml"), []byte("title: T\n"+tt.appYml), 0o644))

			setup, err := BuildSetup(append([]string{dir, "--port", "0"}, tt.args...))
			require.NoError(t, err)
			t.Cleanup(func() { closeAll(setup.listeners) })

			var got []string
			for _, l := range setup.listeners {
				addr := l.Addr().(*net.TCPAddr)
				assert.Equal(t, setup.AppCfg.Port, addr.Port)
				if addr.IP.IsUnspecified() {
					got = append(got, "all")
					continue
				}
				got = append(got, addr.IP.String())
			}
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestIsContainer(t *testing.T) {
	t.Run("No sign of a container", func(t *testing.T) {
		setContainer(t, false)
		assert.False(t, isContainer())
	})

	t.Run("Marker file", func(t *testing.T) {
		setContainer(t, true)
		assert.True(t, isContainer())
	})

	t.Run("Kubernetes", func(t *testing.T) {
		setContainer(t, false)
		t.Setenv("KUBERNETES_SERVICE_HOST", "10.0.0.1")
		assert.True(t, isContainer())
	})
}

func TestBindListeners(t *testing.T) {
	t.Run("Port in use", func(t *testing.T) {
		busy, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		t.Cleanup(func() { _ = busy.Close() })

		_, err = bindListeners(&config.AppConfig{Host: localhost, Port: busy.Addr().(*net.TCPAddr).Port})
		assert.Error(t, err)
	})

	t.Run("Port in use on IPv6 only", func(t *testing.T) {
		if !hasIPv6() {
			t.Skip("no IPv6 on this machine")
		}
		busy, err := net.Listen("tcp", "[::1]:0")
		require.NoError(t, err)
		t.Cleanup(func() { _ = busy.Close() })
		port := busy.Addr().(*net.TCPAddr).Port

		_, err = bindListeners(&config.AppConfig{Host: localhost, Port: port})
		require.Error(t, err)

		again, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		require.NoError(t, err, "the IPv4 listener must be closed")
		_ = again.Close()
	})

	t.Run("Unknown host", func(t *testing.T) {
		_, err := bindListeners(&config.AppConfig{Host: "256.0.0.1"})
		assert.Error(t, err)
	})
}

func TestServerURL(t *testing.T) {
	tests := []struct {
		host string
		want string
	}{
		{"", "http://localhost:2200/"},
		{"localhost", "http://localhost:2200/"},
		{"0.0.0.0", "http://localhost:2200/"},
		{"::", "http://localhost:2200/"},
		{"127.0.0.1", "http://127.0.0.1:2200/"},
		{"192.168.1.5", "http://192.168.1.5:2200/"},
		{"::1", "http://[::1]:2200/"},
	}
	for _, tt := range tests {
		t.Run(tt.host, func(t *testing.T) {
			assert.Equal(t, tt.want, serverURL(&config.AppConfig{Host: tt.host, Port: 2200, HomeURL: "/"}))
		})
	}
}

func TestStartMessage(t *testing.T) {
	t.Run("This machine only", func(t *testing.T) {
		cfg := &config.AppConfig{Host: "127.0.0.1", HomeURL: "/"}
		listeners, err := bindListeners(cfg)
		require.NoError(t, err)
		t.Cleanup(func() { closeAll(listeners) })

		assert.Equal(t, fmt.Sprintf("Mockzilla portable mode on http://127.0.0.1:%d/ "+
			"(listening on 127.0.0.1:%d, use --host 0.0.0.0 to open it to the network)", cfg.Port, cfg.Port),
			startMessage(cfg, listeners))
	})

	t.Run("All interfaces", func(t *testing.T) {
		cfg := &config.AppConfig{Host: "0.0.0.0", HomeURL: "/"}
		listeners, err := bindListeners(cfg)
		require.NoError(t, err)
		t.Cleanup(func() { closeAll(listeners) })

		assert.Equal(t, fmt.Sprintf("Mockzilla portable mode on http://localhost:%d/ (listening on %s)",
			cfg.Port, listeners[0].Addr()), startMessage(cfg, listeners))
	})
}
