package api

import (
	"fmt"
	"net"
	"strconv"

	nebulaConfig "github.com/slackhq/nebula/config"
)

// ApplyCanaryLighthouseUDPPort changes only the in-memory endpoint for the
// configured lighthouse. The downloaded configuration and certificates stay intact.
func ApplyCanaryLighthouseUDPPort(cfg *nebulaConfig.C, port string) error {
	number, err := strconv.ParseUint(port, 10, 16)
	if err != nil || number == 0 {
		return fmt.Errorf("invalid alternate lighthouse UDP port")
	}
	peers := cfg.GetStringSlice("lighthouse.hosts", nil)
	if len(peers) != 1 {
		return fmt.Errorf("alternate lighthouse port requires a single configured lighthouse")
	}
	settings := normalizeSettingsMap(cfg.Settings["static_host_map"])
	var endpoint string
	switch entries := settings[peers[0]].(type) {
	case []any:
		if len(entries) == 1 {
			endpoint, _ = entries[0].(string)
		}
	case []string:
		if len(entries) == 1 {
			endpoint = entries[0]
		}
	}
	host, _, err := net.SplitHostPort(endpoint)
	if err != nil || host == "" {
		return fmt.Errorf("alternate lighthouse port requires a single valid static endpoint")
	}
	// Nebula expects a YAML-decoded []any here. It treats a []string as one
	// scalar and formats the entire slice as an invalid bracketed address.
	settings[peers[0]] = []any{net.JoinHostPort(host, port)}
	cfg.Settings["static_host_map"] = settings
	return nil
}
