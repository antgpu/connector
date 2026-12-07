package api

import (
	"context"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/sirupsen/logrus"
	"github.com/slackhq/nebula"
	nebulaConfig "github.com/slackhq/nebula/config"
)

type lighthouseDiagnostic struct {
	peer      netip.Addr
	startedAt time.Time

	mu                 sync.Mutex
	finished           bool
	udpSendAccepted    bool
	udpSendFailed      bool
	handshakeTimeout   bool
	certificateInvalid bool
	endpoint           netip.AddrPort
}

func (*lighthouseDiagnostic) Levels() []logrus.Level {
	return []logrus.Level{logrus.InfoLevel, logrus.ErrorLevel}
}

func (d *lighthouseDiagnostic) Fire(entry *logrus.Entry) error {
	peers, _ := entry.Data["vpnAddrs"].([]netip.Addr)
	if !slices.Contains(peers, d.peer) {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.finished {
		return nil
	}
	switch entry.Message {
	case "Handshake message sent":
		if remotes, ok := entry.Data["udpAddrs"].([]netip.AddrPort); ok && len(remotes) > 0 {
			d.udpSendAccepted = true
			d.endpoint = remotes[0]
		}
	case "Failed to send handshake message":
		d.udpSendFailed = true
		if remote, ok := entry.Data["udpAddr"].(netip.AddrPort); ok && !d.endpoint.IsValid() {
			d.endpoint = remote
		}
	case "Handshake timed out":
		d.handshakeTimeout = true
	case "Invalid certificate from host", "Handshake did not contain a certificate":
		d.certificateInvalid = true
	}
	return nil
}

func (d *lighthouseDiagnostic) finish(established *nebula.ControlHostInfo) map[string]any {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.finished = true
	fields := map[string]any{
		"lighthouse_overlay_ip": d.peer.String(),
		"probe_started_at":      d.startedAt.UTC().Format(time.RFC3339),
		"handshake_established": established != nil,
		"udp_send_accepted":     d.udpSendAccepted,
		"udp_send_failed":       d.udpSendFailed,
		"handshake_timed_out":   d.handshakeTimeout,
		"certificate_rejected":  d.certificateInvalid,
	}
	if d.endpoint.IsValid() {
		fields["attempted_udp_endpoint"] = d.endpoint.String()
	}
	if established != nil && established.CurrentRemote.IsValid() {
		fields["connected_udp_endpoint"] = established.CurrentRemote.String()
	}
	return fields
}

func startLighthouseDiagnostic(ctx context.Context, cfg *nebulaConfig.C, logger *logrus.Logger, ctrl *nebula.Control, report func(context.Context, map[string]any)) {
	hosts := cfg.GetStringSlice("lighthouse.hosts", nil)
	if len(hosts) == 0 {
		return
	}
	peer, err := netip.ParseAddr(hosts[0])
	if err != nil {
		return
	}
	peer = peer.Unmap()
	diagnostic := &lighthouseDiagnostic{peer: peer, startedAt: time.Now()}
	logger.AddHook(diagnostic)
	go func() {
		if ctrl.GetHostInfoByVpnAddr(peer, false) == nil {
			ctrl.CreateTunnel(peer)
		}
		// Give Nebula time to finish the initial handshake attempt.
		timer := time.NewTimer(20 * time.Second)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			diagnostic.finish(nil)
		case <-timer.C:
			report(ctx, diagnostic.finish(ctrl.GetHostInfoByVpnAddr(peer, false)))
		}
	}()
}
