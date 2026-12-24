package main

import (
	"testing"

	"github.com/mockzilla/mockzilla/v2/pkg/config"
	"github.com/stretchr/testify/assert"
)

func TestListenAddr(t *testing.T) {
	tests := []struct {
		name string
		host string
		port string
		want string
	}{
		{name: "All interfaces by default", want: ":2200"},
		{name: "Port from env", port: "3000", want: ":3000"},
		{name: "Host set", host: "127.0.0.1", want: "127.0.0.1:2200"},
		{name: "IPv6 host set", host: "::1", port: "3000", want: "[::1]:3000"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("PORT", tt.port)
			assert.Equal(t, tt.want, listenAddr(&config.AppConfig{Host: tt.host}))
		})
	}
}
