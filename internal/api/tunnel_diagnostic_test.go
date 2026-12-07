package api

import (
	"encoding/json"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/sirupsen/logrus"
	"github.com/slackhq/nebula"
)

func TestLighthouseDiagnosticReportsOnlyLighthouseEvents(t *testing.T) {
	peer := netip.MustParseAddr("10.70.0.1")
	other := netip.MustParseAddr("10.70.0.2")
	endpoint := netip.MustParseAddrPort("192.0.2.10:4242")
	diagnostic := &lighthouseDiagnostic{peer: peer, startedAt: time.Unix(0, 0)}
	for _, entry := range []*logrus.Entry{
		{Message: "Handshake timed out", Data: logrus.Fields{"vpnAddrs": []netip.Addr{other}}},
		{Message: "Handshake message sent", Data: logrus.Fields{"vpnAddrs": []netip.Addr{peer}, "udpAddrs": []netip.AddrPort{}}},
		{Message: "Handshake message sent", Data: logrus.Fields{"vpnAddrs": []netip.Addr{peer}, "udpAddrs": []netip.AddrPort{endpoint}}},
		{Message: "Invalid certificate from host", Data: logrus.Fields{"vpnAddrs": []netip.Addr{peer}, "cert": "private test fixture"}},
	} {
		if err := diagnostic.Fire(entry); err != nil {
			t.Fatal(err)
		}
	}
	fields := diagnostic.finish(nil)
	if fields["attempted_udp_endpoint"] != endpoint.String() || fields["udp_send_accepted"] != true ||
		fields["handshake_established"] != false || fields["handshake_timed_out"] != false || fields["certificate_rejected"] != true {
		t.Fatalf("unexpected diagnostic: %v", fields)
	}
	serialized, err := json.Marshal(fields)
	if err != nil || strings.Contains(string(serialized), "private test fixture") {
		t.Fatalf("unexpected diagnostic JSON: %s (%v)", serialized, err)
	}
}

func TestLighthouseDiagnosticReportsEstablishedRemote(t *testing.T) {
	diagnostic := &lighthouseDiagnostic{peer: netip.MustParseAddr("10.70.0.1")}
	remote := netip.MustParseAddrPort("192.0.2.10:4242")
	fields := diagnostic.finish(&nebula.ControlHostInfo{CurrentRemote: remote})
	if fields["handshake_established"] != true || fields["connected_udp_endpoint"] != remote.String() {
		t.Fatalf("unexpected diagnostic: %v", fields)
	}
}
