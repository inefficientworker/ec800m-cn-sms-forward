package httpapi

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"smsback/datastore"
	"smsback/jsontypes"
	"smsback/mqttsrv"
)

func newTestHandler(t *testing.T) (http.Handler, *datastore.DataStore, *EventHub) {
	t.Helper()
	ds, err := datastore.Open(":memory:")
	if err != nil {
		t.Fatalf("open datastore: %v", err)
	}
	t.Cleanup(func() { _ = ds.Close() })

	hub := NewEventHub()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	webFS := fstest.MapFS{
		"index.html": {Data: []byte("<!doctype html><title>SMS</title>")},
	}

	h := NewMux(Options{
		DataStore: ds,
		Logger:    logger,
		SendSMS: func(peer string, content string) (uint64, error) {
			return 99, nil
		},
		DeviceStatus: func() mqttsrv.DeviceStatus {
			return mqttsrv.DeviceStatus{Online: true, Clients: []string{"quec_bw16_01"}, LastSeen: 1797167327}
		},
		Hub:      hub,
		WebFS:    webFS,
		Username: "admin",
		Password: "secret",
	})
	return h, ds, hub
}

func TestHTTPAPIAuthQueryExportSendDelete(t *testing.T) {
	h, ds, _ := newTestHandler(t)
	ctx := context.Background()

	// Seed records
	base := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	s1, _ := ds.Insert(ctx, datastore.SMS{Direction: datastore.Receive, Time: jsontypes.Time(base), Peer: "10086", Content: "您的验证码是 123456"})
	_, _ = ds.Insert(ctx, datastore.SMS{Direction: datastore.Send, Time: jsontypes.Time(base.Add(time.Minute)), Peer: "13800138000", Content: "你好世界"})

	// Unauthorized without Basic Auth
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/sms", nil)
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", rec.Code)
	}

	// Embedded frontend served with Basic Auth
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.SetBasicAuth("admin", "secret")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "<title>SMS</title>") {
		t.Fatalf("unexpected index response: %d %s", rec.Code, rec.Body.String())
	}

	// Query with filter & sort
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/sms?direction=receive&q=验证码&sort=time&order=desc", nil)
	req.SetBasicAuth("admin", "secret")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var qRes datastore.QueryResult
	if err := json.Unmarshal(rec.Body.Bytes(), &qRes); err != nil {
		t.Fatalf("unmarshal query response: %v", err)
	}
	if qRes.Total != 1 || len(qRes.Items) != 1 || qRes.Items[0].Peer != "10086" {
		t.Fatalf("unexpected query result: %+v", qRes)
	}

	// Stats includes online device
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/stats", nil)
	req.SetBasicAuth("admin", "secret")
	h.ServeHTTP(rec, req)
	var stRes StatsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &stRes); err != nil {
		t.Fatalf("unmarshal stats: %v", err)
	}
	if stRes.Stats.Total != 2 || !stRes.Device.Online {
		t.Fatalf("unexpected stats: %+v", stRes)
	}

	// Export CSV
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/export?format=csv", nil)
	req.SetBasicAuth("admin", "secret")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "10086") {
		t.Fatalf("unexpected csv export: %d %s", rec.Code, rec.Body.String())
	}

	// Send SMS returns 202 with req_id
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/sms/send", bytes.NewBufferString(`{"peer":"10086","content":"CXLL"}`))
	req.SetBasicAuth("admin", "secret")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d: %s", rec.Code, rec.Body.String())
	}
	var sendRes SendResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &sendRes); err != nil || sendRes.ReqID != 99 {
		t.Fatalf("unexpected send response: %+v err=%v", sendRes, err)
	}

	// Batch delete
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/sms/delete", bytes.NewBufferString(`{"ids":[`+strconvItoa(s1.ID)+`]}`))
	req.SetBasicAuth("admin", "secret")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHTTPAPIInvalidUTF8ContentSerialization(t *testing.T) {
	h, ds, _ := newTestHandler(t)
	ctx := context.Background()

	// Simulate an SMS with invalid UTF-8 bytes (e.g. raw Latin-1 0xA3 from GSM-7)
	rawContent := "Your balance is \xa310.00 \xff"
	inserted, err := ds.Insert(ctx, datastore.SMS{
		Direction: datastore.Receive,
		Time:      jsontypes.Time(time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)),
		Peer:      "giffgaff",
		Content:   rawContent,
	})
	if err != nil {
		t.Fatalf("insert sms: %v", err)
	}
	if !strings.Contains(inserted.Content, "\uFFFD") {
		t.Fatalf("expected sanitized replacement char in inserted content, got %q", inserted.Content)
	}

	// Verify /api/sms returns valid JSON
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/sms", nil)
	req.SetBasicAuth("admin", "secret")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var qRes datastore.QueryResult
	if err := json.Unmarshal(rec.Body.Bytes(), &qRes); err != nil {
		t.Fatalf("unmarshal /api/sms failed: %v (body=%s)", err, rec.Body.String())
	}
	if qRes.Total != 1 || len(qRes.Items) != 1 {
		t.Fatalf("unexpected query result: %+v", qRes)
	}
}

func strconvItoa(n int) string {
	return strings.TrimSpace(jsonInt(n))
}

func jsonInt(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}
