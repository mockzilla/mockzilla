package portable

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/mockzilla/mockzilla/v2/pkg/config"
)

const localhost = "localhost"

var loopbackHosts = []string{"127.0.0.1", "::1"}

var dialTimeout = net.DialTimeout

var containerMarkers = []string{"/.dockerenv", "/run/.containerenv"}

// isContainer reports whether process pid runs in a container, where loopback is out of reach for clients.
func isContainer(pid int) bool {
	if pid == 1 || os.Getenv("KUBERNETES_SERVICE_HOST") != "" {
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
		hosts = loopbackHosts
	}
	if err := checkPortFree(appCfg); err != nil {
		slog.Error("Failed to bind listener", "error", err)
		return nil, err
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

// checkPortFree fails when a server already answers on the port. macOS and Windows can bind it anyway.
func checkPortFree(appCfg *config.AppConfig) error {
	if appCfg.Port == 0 {
		return nil
	}
	hosts := []string{appCfg.Host}
	if appCfg.Host == localhost || isAllInterfaces(appCfg.Host) {
		hosts = loopbackHosts
	}
	for _, host := range hosts {
		conn, err := dialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(appCfg.Port)), 250*time.Millisecond)
		if err != nil {
			continue
		}
		_ = conn.Close()
		// Another machine answered: the listen itself gives the true error.
		if !conn.LocalAddr().(*net.TCPAddr).IP.Equal(conn.RemoteAddr().(*net.TCPAddr).IP) {
			continue
		}
		return &net.OpError{
			Op:   "listen",
			Net:  "tcp",
			Addr: conn.RemoteAddr(),
			Err:  os.NewSyscallError("bind", syscall.EADDRINUSE),
		}
	}
	return nil
}

func isAllInterfaces(host string) bool {
	return host == "" || net.ParseIP(host).IsUnspecified()
}

// HostError names the setting that host came from in a listen error. A taken port is not its fault.
func HostError(err error, host, flagHost string) error {
	if host == "" || errors.Is(err, syscall.EADDRINUSE) {
		return err
	}
	source := "host in app.yml"
	if flagHost != "" {
		source = "--host"
	} else if os.Getenv("APP_HOST") != "" {
		source = "APP_HOST"
	}
	return fmt.Errorf("%s is %q: %w", source, host, err)
}

func closeAll(listeners []net.Listener) {
	for _, l := range listeners {
		_ = l.Close()
	}
}

// serverURL is the address of the UI for a client on this machine.
func serverURL(appCfg *config.AppConfig) string {
	host := appCfg.Host
	if isAllInterfaces(host) {
		host = localhost
	}
	return "http://" + net.JoinHostPort(host, strconv.Itoa(appCfg.Port)) + appCfg.HomeURL
}

func startMessage(appCfg *config.AppConfig, listeners []net.Listener) string {
	addrs := make([]string, 0, len(listeners))
	note := "open to the network"
	for _, l := range listeners {
		addrs = append(addrs, l.Addr().String())
		if tcp, ok := l.Addr().(*net.TCPAddr); ok && tcp.IP.IsLoopback() {
			note = "use --host 0.0.0.0 to open it to the network"
		}
	}
	return "Mockzilla portable mode on " + serverURL(appCfg) +
		" (listening on " + strings.Join(addrs, " and ") + ", " + note + ")"
}
