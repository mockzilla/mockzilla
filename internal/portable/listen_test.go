package portable

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
	"testing"
	"time"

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

const emptySpec = "openapi: 3.0.0\ninfo:\n  title: t\n  version: \"1\"\npaths: {}\n"

type addrConn struct {
	net.Conn
	local, remote net.Addr
}

func (c addrConn) LocalAddr() net.Addr  { return c.local }
func (c addrConn) RemoteAddr() net.Addr { return c.remote }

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
				[]byte(emptySpec), 0o644))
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

func TestBuildSetupNamesBadHost(t *testing.T) {
	const bad = "localhost:3000"

	tests := []struct {
		name   string
		appYml string
		dotEnv string
		args   []string
		want   string
	}{
		{name: "A .env file of another app", dotEnv: "APP_HOST=" + bad + "\n", want: `APP_HOST is "localhost:3000": `},
		{name: "Flag", dotEnv: "APP_HOST=127.0.0.1\n", args: []string{"--host", bad}, want: `--host is "localhost:3000": `},
		{name: "File", appYml: "host: " + bad + "\n", want: `host in app.yml is "localhost:3000": `},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("APP_HOST", "")
			require.NoError(t, os.Unsetenv("APP_HOST"))

			dir := t.TempDir()
			t.Chdir(dir)
			require.NoError(t, os.WriteFile("openapi.yml", []byte(emptySpec), 0o644))
			require.NoError(t, os.WriteFile("app.yml", []byte("title: T\n"+tt.appYml), 0o644))
			require.NoError(t, os.WriteFile(".env", []byte(tt.dotEnv), 0o644))

			_, err := BuildSetup(append([]string{dir, "--port", "0"}, tt.args...))
			assert.ErrorContains(t, err, tt.want)
		})
	}
}

func TestIsContainer(t *testing.T) {
	t.Run("No sign of a container", func(t *testing.T) {
		setContainer(t, false)
		assert.False(t, isContainer(2))
	})

	t.Run("Main process of a container", func(t *testing.T) {
		setContainer(t, false)
		assert.True(t, isContainer(1))
	})

	t.Run("Marker file", func(t *testing.T) {
		setContainer(t, true)
		assert.True(t, isContainer(2))
	})

	t.Run("Kubernetes", func(t *testing.T) {
		setContainer(t, false)
		t.Setenv("KUBERNETES_SERVICE_HOST", "10.0.0.1")
		assert.True(t, isContainer(2))
	})
}

func TestBindListeners(t *testing.T) {
	for _, busyHost := range []string{"127.0.0.1", "::1", "0.0.0.0"} {
		for _, host := range []string{localhost, "127.0.0.1", "0.0.0.0", ""} {
			if busyHost == "::1" && (host == "127.0.0.1" || !hasIPv6()) {
				continue
			}
			t.Run(fmt.Sprintf("Port in use on %s, host %q", busyHost, host), func(t *testing.T) {
				busy, err := net.Listen("tcp", net.JoinHostPort(busyHost, "0"))
				require.NoError(t, err)
				t.Cleanup(func() { _ = busy.Close() })

				listeners, err := bindListeners(&config.AppConfig{Host: host, Port: busy.Addr().(*net.TCPAddr).Port})
				closeAll(listeners)
				require.ErrorIs(t, err, syscall.EADDRINUSE)
				assert.ErrorContains(t, err, "bind: address already in use")
			})
		}
	}

	t.Run("Address of another machine that has the port open", func(t *testing.T) {
		local, remote := net.Pipe()
		t.Cleanup(func() { _ = remote.Close() })
		dialTimeout = func(string, string, time.Duration) (net.Conn, error) {
			return addrConn{
				Conn:   local,
				local:  &net.TCPAddr{IP: net.ParseIP("198.51.100.7"), Port: 50000},
				remote: &net.TCPAddr{IP: net.ParseIP("192.0.2.1"), Port: 2200},
			}, nil
		}
		t.Cleanup(func() { dialTimeout = net.DialTimeout })

		listeners, err := bindListeners(&config.AppConfig{Host: "192.0.2.1", Port: 2200})
		closeAll(listeners)
		require.Error(t, err)
		assert.NotErrorIs(t, err, syscall.EADDRINUSE)
	})

	t.Run("Unknown host", func(t *testing.T) {
		_, err := bindListeners(&config.AppConfig{Host: "256.0.0.1"})
		assert.Error(t, err)
	})
}

func TestHostError(t *testing.T) {
	failed := errors.New("no such host")

	tests := []struct {
		name     string
		err      error
		host     string
		flagHost string
		env      string
		want     string
	}{
		{name: "No host set", err: failed, want: "no such host"},
		{name: "Flag wins over env", err: failed, host: "a", flagHost: "a", env: "b", want: `--host is "a": no such host`},
		{name: "Env", err: failed, host: "b", env: "b", want: `APP_HOST is "b": no such host`},
		{name: "File", err: failed, host: "c", want: `host in app.yml is "c": no such host`},
		{name: "Port in use", err: syscall.EADDRINUSE, host: "a", env: "a", want: syscall.EADDRINUSE.Error()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("APP_HOST", tt.env)
			assert.EqualError(t, HostError(tt.err, tt.host, tt.flagHost), tt.want)
		})
	}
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

		assert.Equal(t, fmt.Sprintf("Mockzilla portable mode on http://localhost:%d/ (listening on %s, open to the network)",
			cfg.Port, listeners[0].Addr()), startMessage(cfg, listeners))
	})
}

func TestRun(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no SIGTERM on Windows")
	}
	setContainer(t, false)
	t.Setenv("APP_HOST", "")
	t.Setenv("LOG_LEVEL", "none")
	logger := slog.Default()
	t.Cleanup(func() { slog.SetDefault(logger) })

	// Keeps a SIGTERM sent before Run listens for it from ending the test binary.
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGTERM)
	t.Cleanup(func() { signal.Stop(sigs) })

	free, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := strconv.Itoa(free.Addr().(*net.TCPAddr).Port)
	_ = free.Close()

	spec := filepath.Join(t.TempDir(), "openapi.yml")
	require.NoError(t, os.WriteFile(spec, []byte(emptySpec), 0o644))

	exit := make(chan int, 1)
	go func() { exit <- Run([]string{spec, "--port", port}) }()

	addrs := []string{net.JoinHostPort("127.0.0.1", port)}
	if hasIPv6() {
		addrs = append(addrs, net.JoinHostPort("::1", port))
	}
	client := &http.Client{Timeout: time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	for _, addr := range addrs {
		require.Eventually(t, func() bool {
			resp, err := client.Get("http://" + addr + "/healthz")
			if err != nil {
				return false
			}
			_ = resp.Body.Close()
			return resp.StatusCode == http.StatusOK
		}, 15*time.Second, 20*time.Millisecond, "nothing served on %s", addr)
	}

	self, err := os.FindProcess(os.Getpid())
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		_ = self.Signal(syscall.SIGTERM)
		select {
		case code := <-exit:
			assert.Equal(t, exitCodeShutdown, code)
			return true
		default:
			return false
		}
	}, 15*time.Second, 50*time.Millisecond, "Run did not stop")

	for _, addr := range addrs {
		_, err := net.DialTimeout("tcp", addr, time.Second)
		assert.ErrorIs(t, err, syscall.ECONNREFUSED, "%s must be closed", addr)
	}
}
