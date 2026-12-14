package httpapi

import (
	"encoding/json/v2"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// EventHub broadcasts Server-Sent Events (SSE) to connected browser clients.
type EventHub struct {
	mu      sync.Mutex
	clients map[chan []byte]struct{}
}

func NewEventHub() *EventHub {
	return &EventHub{
		clients: make(map[chan []byte]struct{}),
	}
}

func (hub *EventHub) subscribe() (chan []byte, func()) {
	ch := make(chan []byte, 32)
	hub.mu.Lock()
	hub.clients[ch] = struct{}{}
	hub.mu.Unlock()

	cancel := func() {
		hub.mu.Lock()
		delete(hub.clients, ch)
		hub.mu.Unlock()
	}
	return ch, cancel
}

func formatSSE(event string, payload any) ([]byte, error) {
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return fmt.Appendf(nil, "event: %s\ndata: %s\n\n", event, data), nil
}

// Publish serializes an event and broadcasts it non-blockingly to all connected SSE clients.
func (hub *EventHub) Publish(event string, payload any) {
	frame, err := formatSSE(event, payload)
	if err != nil {
		return
	}
	hub.mu.Lock()
	defer hub.mu.Unlock()
	for ch := range hub.clients {
		select {
		case ch <- frame:
		default:
			// Drop frame for slow client to avoid blocking MQTT/HTTP paths.
		}
	}
}

func (h *handler) events(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		h.onError(w, r, http.StatusInternalServerError, "streaming unsupported", "sse: response writer does not implement http.Flusher")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	ch, unsubscribe := h.hub.subscribe()
	defer unsubscribe()

	// Send initial device status snapshot immediately on connect.
	if h.deviceStatus != nil {
		if frame, err := formatSSE("device_status", h.deviceStatus()); err == nil {
			_, _ = w.Write(frame)
		}
	}
	flusher.Flush()

	heartbeat := time.NewTicker(25 * time.Second)
	defer heartbeat.Stop()

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case frame := <-ch:
			if _, err := w.Write(frame); err != nil {
				return
			}
			flusher.Flush()
		case <-heartbeat.C:
			if _, err := w.Write([]byte(": ping\n\n")); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}
