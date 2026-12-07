package api

import (
	"io"
	"testing"

	tunnelcert "github.com/mintyleaf/tunnel/pkg/cert"
	"github.com/mintyleaf/tunnel/pkg/configurer"
	"github.com/sirupsen/logrus"
	"github.com/slackhq/nebula"
	nebulaConfig "github.com/slackhq/nebula/config"
	"github.com/slackhq/nebula/overlay"
)

func TestAlternateLighthouseUDPPort(t *testing.T) {
	for _, tc := range []struct {
		name, addresses, port, want string
		valid                       bool
	}{
		{"primary hostname", `['tunnel.antgpu.ai:4242']`, "443", "tunnel.antgpu.ai:443", true},
		{"IPv6 endpoint", `['[2001:db8::1]:4242']`, "443", "[2001:db8::1]:443", true},
		{"invalid port", `['tunnel.antgpu.ai:4242']`, "65536", "", false},
		{"ambiguous endpoints", `['tunnel.antgpu.ai:4242', 'relay.antgpu.ai:4242']`, "443", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := nebulaConfig.NewC(logrus.New())
			const peer = "10.70.0.1"
			const other = "10.70.0.2"
			if err := cfg.LoadString("lighthouse:\n  hosts: ['" + peer + "']\nstatic_host_map:\n  '" + peer + "': " + tc.addresses + "\n  '" + other + "': ['other.example:4242']\npki:\n  ca: test-ca\n"); err != nil {
				t.Fatal(err)
			}
			err := ApplyCanaryLighthouseUDPPort(cfg, tc.port)
			if (err == nil) != tc.valid {
				t.Fatalf("alternate port returned %v, want success=%t", err, tc.valid)
			}
			if !tc.valid {
				return
			}
			static := normalizeSettingsMap(cfg.Settings["static_host_map"])
			endpoint, ok := static[peer].([]any)
			if !ok || len(endpoint) != 1 || endpoint[0] != tc.want {
				t.Fatalf("lighthouse endpoint = %#v, want %s", static[peer], tc.want)
			}
			if cfg.GetString("pki.ca", "") != "test-ca" || static[other] == nil {
				t.Fatal("alternate port modified PKI or another peer")
			}
		})
	}
}

func TestAlternateLighthouseUDPPortPassesNebulaConfigTest(t *testing.T) {
	ca, err := tunnelcert.GenerateCA("test-ca")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := (configurer.NebulaNode{Name: "test-client", Groups: "client"}).CreateConfig(ca.CertPEM, ca.KeyPEM, "10.70.0.42/24")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Settings["lighthouse"] = map[string]any{"hosts": []any{"10.70.0.1"}}
	cfg.Settings["static_host_map"] = map[string]any{"10.70.0.1": []any{"127.0.0.1:4242"}}
	if err := ApplyCanaryLighthouseUDPPort(cfg, "443"); err != nil {
		t.Fatal(err)
	}
	logger := logrus.New()
	logger.SetOutput(io.Discard)
	if _, err := nebula.Main(cfg, true, "config-test", logger, overlay.NewUserDeviceFromConfig); err != nil {
		t.Fatal(err)
	}
}
