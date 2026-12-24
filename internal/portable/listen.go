package portable

import (
	"errors"
	"log/slog"
	"net"
	"os"
	"strconv"
	"strings"
	"syscall"

	"github.com/mockzilla/mockzilla/v2/pkg/config"
)

const localhost = "localhost"

var containerMarkers = []string{"/.dockerenv", "/run/.containerenv"}

// isContainer reports whether we run in a container, where loopback is out of reach for clients.
func isContainer() bool {
	if os.Getpid() == 1 || os.Getenv("KUBERNETES_SERVICE_HOST") != "" {
		return true
	}
	for _, path := range containerMarkers {
		if _, err := os.Stat(path); err == nil {
			return true
		}
	}
	return false
}

// bindListeners listens on appCfg.Host (empty = all interfaces) and stores the bound port in appCfg.
func bindListeners(appCfg *config.AppConfig) ([]net.Listener, error) {
	hosts := []string{appCfg.Host}
	if appCfg.Host == localhost {
		hosts = []string{"127.0.0.1", "::1"}
	}

	var listeners []net.Listener
	for _, host := range hosts {
		addr := net.JoinHostPort(host, strconv.Itoa(appCfg.Port))
		listener, err := net.Listen("tcp", addr)
		if err != nil {
			// The machine may have no IPv6.
			if len(listeners) > 0 && !errors.Is(err, syscall.EADDRINUSE) {
				continue
			}
			closeAll(listeners)
			slog.Error("Failed to bind listener", "addr", addr, "error", err)
			return nil, err
		}
		if tcp, ok := listener.Addr().(*net.TCPAddr); ok {
			appCfg.Port = tcp.Port
		}
		listeners = append(listeners, listener)
	}
	return listeners, nil
}

func closeAll(listeners []net.Listener) {
	for _, l := range listeners {
		_ = l.Close()
	}
}

// serverURL is the address of the UI for a client on this machine.
func serverURL(appCfg *config.AppConfig) string {
	host := appCfg.Host
	if host == "" || net.ParseIP(host).IsUnspecified() {
		host = localhost
	}
	return "http://" + net.JoinHostPort(host, strconv.Itoa(appCfg.Port)) + appCfg.HomeURL
}

func startMessage(appCfg *config.AppConfig, listeners []net.Listener) string {
	addrs := make([]string, 0, len(listeners))
	hint := ""
	for _, l := range listeners {
		addrs = append(addrs, l.Addr().String())
		if tcp, ok := l.Addr().(*net.TCPAddr); ok && tcp.IP.IsLoopback() {
			hint = ", use --host 0.0.0.0 to open it to the network"
		}
	}
	return "Mockzilla portable mode on " + serverURL(appCfg) +
		" (listening on " + strings.Join(addrs, " and ") + hint + ")"
}
