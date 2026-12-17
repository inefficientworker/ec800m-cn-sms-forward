package mqttsrv

import (
	"io"
	"log/slog"
	"testing"
	"time"

	mqtt "github.com/mochi-mqtt/server/v2"
	"github.com/mochi-mqtt/server/v2/packets"
)

func TestReconnectStaleDisconnectKeepsDeviceOnline(t *testing.T) {
	var statuses []DeviceStatus
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv, err := New(nil, logger, "0123456789abcdef0123456789abcdef", 120*time.Second, Callbacks{
		OnDeviceStatus: func(s DeviceStatus) {
			statuses = append(statuses, s)
		},
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}

	oldClient := &mqtt.Client{ID: "quec_bw16_01"}
	newClient := &mqtt.Client{ID: "quec_bw16_01"}

	if err := srv.OnConnect(oldClient, packets.Packet{}); err != nil {
		t.Fatalf("OnConnect oldClient: %v", err)
	}
	if err := srv.OnConnect(newClient, packets.Packet{}); err != nil {
		t.Fatalf("OnConnect newClient: %v", err)
	}

	// Stale old connection disconnects after new connection is already registered.
	srv.OnDisconnect(oldClient, io.EOF, false)

	st := srv.DeviceStatus()
	if !st.Online || len(st.Clients) != 1 || st.Clients[0] != "quec_bw16_01" {
		t.Fatalf("expected device to stay online after stale disconnect, got %+v", st)
	}
	if len(statuses) != 2 {
		t.Fatalf("expected stale disconnect not to emit offline status, got %d status events", len(statuses))
	}

	// Active new connection disconnects -> now device goes offline.
	srv.OnDisconnect(newClient, io.EOF, false)

	st = srv.DeviceStatus()
	if st.Online || len(st.Clients) != 0 {
		t.Fatalf("expected device offline after active disconnect, got %+v", st)
	}
}
