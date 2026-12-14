package httpapi

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json/v2"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"smsback/datastore"
	"smsback/jsontypes"
	"smsback/mqttsrv"
)

type SendSMSFunc func(peer string, content string) (uint64, error)
type DeviceStatusFunc func() mqttsrv.DeviceStatus

type Options struct {
	DataStore    *datastore.DataStore
	Logger       *slog.Logger
	SendSMS      SendSMSFunc
	DeviceStatus DeviceStatusFunc
	Hub          *EventHub
	WebFS        fs.FS
	Username     string
	Password     string
}

func NewMux(opts Options) http.Handler {
	hub := opts.Hub
	if hub == nil {
		hub = NewEventHub()
	}
	h := &handler{
		dataStore:    opts.DataStore,
		logger:       opts.Logger,
		sendSMS:      opts.SendSMS,
		deviceStatus: opts.DeviceStatus,
		hub:          hub,
	}

	mux := http.NewServeMux()

	mux.HandleFunc("GET /api/sms", h.querySMS)
	mux.HandleFunc("GET /api/conversations", h.conversations)
	mux.HandleFunc("GET /api/stats", h.stats)
	mux.HandleFunc("GET /api/export", h.exportSMS)
	mux.HandleFunc("POST /api/sms/send", h.send)
	mux.HandleFunc("POST /api/sms/delete", h.deleteBatch)
	mux.HandleFunc("GET /api/events", h.events)

	if opts.WebFS != nil {
		fileServer := http.FileServerFS(opts.WebFS)
		mux.Handle("GET /", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/" || r.URL.Path == "/index.html" {
				w.Header().Set("Cache-Control", "no-cache")
			}
			fileServer.ServeHTTP(w, r)
		}))
	}

	if opts.Username != "" || opts.Password != "" {
		return basicAuth(mux, opts.Username, opts.Password)
	}
	return mux
}

func basicAuth(next http.Handler, username, password string) http.Handler {
	wantUser := sha256.Sum256([]byte(username))
	wantPass := sha256.Sum256([]byte(password))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		gotUser := sha256.Sum256([]byte(user))
		gotPass := sha256.Sum256([]byte(pass))

		userOK := subtle.ConstantTimeCompare(gotUser[:], wantUser[:])
		passOK := subtle.ConstantTimeCompare(gotPass[:], wantPass[:])

		if !ok || userOK&passOK != 1 {
			w.Header().Set("WWW-Authenticate", `Basic realm="EC800M SMS Forward", charset="UTF-8"`)
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"Unauthorized"}`))
			return
		}
		next.ServeHTTP(w, r)
	})
}

type handler struct {
	dataStore    *datastore.DataStore
	logger       *slog.Logger
	sendSMS      SendSMSFunc
	deviceStatus DeviceStatusFunc
	hub          *EventHub
}

type ErrorResponse struct {
	Error string `json:"error"`
}

func (h *handler) writeJSON(w http.ResponseWriter, r *http.Request, status int, payload any) {
	data, err := json.Marshal(payload)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "marshal json response failed", "err", err)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"internal serialization error"}`))
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if _, err := w.Write(data); err != nil {
		h.logger.ErrorContext(r.Context(), "write json response failed", "err", err)
	}
}

func (h *handler) onError(w http.ResponseWriter, r *http.Request, status int, explain string, msg string, kv ...any) {
	h.writeJSON(w, r, status, ErrorResponse{Error: explain})
	h.logger.DebugContext(r.Context(), msg, kv...)
}

func parseUint(value string) (uint64, error) {
	if strings.TrimSpace(value) == "" {
		return 0, nil
	}
	return strconv.ParseUint(strings.TrimSpace(value), 10, 64)
}

func parseDirectionParam(raw string) (*datastore.Direction, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case "", "all":
		return nil, nil
	case "0", "receive", "in", "rx":
		d := datastore.Receive
		return &d, nil
	case "1", "send", "out", "tx":
		d := datastore.Send
		return &d, nil
	default:
		return nil, errors.New("invalid direction (use all, receive, or send)")
	}
}

func parseOptionalInt64(raw string) (*int64, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, nil
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return nil, err
	}
	return &v, nil
}

func parseQueryOptions(r *http.Request) (datastore.QueryOptions, error) {
	dir, err := parseDirectionParam(r.FormValue("direction"))
	if err != nil {
		return datastore.QueryOptions{}, err
	}
	fromTS, err := parseOptionalInt64(r.FormValue("from"))
	if err != nil {
		return datastore.QueryOptions{}, errors.New("invalid from timestamp")
	}
	toTS, err := parseOptionalInt64(r.FormValue("to"))
	if err != nil {
		return datastore.QueryOptions{}, errors.New("invalid to timestamp")
	}
	limit, err := parseUint(r.FormValue("limit"))
	if err != nil {
		return datastore.QueryOptions{}, errors.New("invalid limit")
	}
	offset, err := parseUint(r.FormValue("offset"))
	if err != nil {
		return datastore.QueryOptions{}, errors.New("invalid offset")
	}

	peerExact := false
	switch strings.ToLower(strings.TrimSpace(r.FormValue("peer_exact"))) {
	case "1", "true", "yes":
		peerExact = true
	}

	return datastore.QueryOptions{
		Query:     r.FormValue("q"),
		Exclude:   r.FormValue("exclude"),
		Scope:     r.FormValue("scope"),
		Direction: dir,
		Peer:      r.FormValue("peer"),
		PeerExact: peerExact,
		TimeFrom:  fromTS,
		TimeTo:    toTS,
		SortBy:    r.FormValue("sort"),
		SortOrder: r.FormValue("order"),
		Limit:     limit,
		Offset:    offset,
	}, nil
}

func (h *handler) querySMS(w http.ResponseWriter, r *http.Request) {
	opts, err := parseQueryOptions(r)
	if err != nil {
		h.onError(w, r, http.StatusBadRequest, err.Error(), "querySMS: invalid params", "err", err)
		return
	}
	res, err := h.dataStore.Query(r.Context(), opts)
	if err != nil {
		h.onError(w, r, http.StatusInternalServerError, "failed to query sms", "querySMS: datastore error", "err", err)
		return
	}
	h.writeJSON(w, r, http.StatusOK, res)
}

type ConversationsResponse struct {
	Items []datastore.ConversationSummary `json:"items"`
}

func (h *handler) conversations(w http.ResponseWriter, r *http.Request) {
	dir, err := parseDirectionParam(r.FormValue("direction"))
	if err != nil {
		h.onError(w, r, http.StatusBadRequest, err.Error(), "conversations: invalid direction", "err", err)
		return
	}
	items, err := h.dataStore.ListConversations(r.Context(), r.FormValue("q"), dir)
	if err != nil {
		h.onError(w, r, http.StatusInternalServerError, "failed to list conversations", "conversations: datastore error", "err", err)
		return
	}
	h.writeJSON(w, r, http.StatusOK, ConversationsResponse{Items: items})
}

type StatsResponse struct {
	Stats  datastore.Stats      `json:"stats"`
	Device mqttsrv.DeviceStatus `json:"device"`
}

func (h *handler) stats(w http.ResponseWriter, r *http.Request) {
	st, err := h.dataStore.Stats(r.Context())
	if err != nil {
		h.onError(w, r, http.StatusInternalServerError, "failed to query stats", "stats: datastore error", "err", err)
		return
	}
	var dev mqttsrv.DeviceStatus
	if h.deviceStatus != nil {
		dev = h.deviceStatus()
	} else {
		dev.Clients = []string{}
	}
	h.writeJSON(w, r, http.StatusOK, StatsResponse{
		Stats:  st,
		Device: dev,
	})
}

type DeleteBatchRequest struct {
	IDs []int `json:"ids"`
}

type DeleteBatchResponse struct {
	Deleted int64 `json:"deleted"`
}

func (h *handler) deleteBatch(w http.ResponseWriter, r *http.Request) {
	var req DeleteBatchRequest
	if err := json.UnmarshalRead(r.Body, &req); err != nil {
		h.onError(w, r, http.StatusBadRequest, "invalid JSON", "deleteBatch: unmarshal failed", "err", err)
		return
	}
	if len(req.IDs) == 0 {
		h.onError(w, r, http.StatusBadRequest, "missing ids", "deleteBatch: empty ids")
		return
	}
	deleted, err := h.dataStore.DeleteBatch(r.Context(), req.IDs)
	if err != nil {
		h.onError(w, r, http.StatusInternalServerError, "failed to delete", "deleteBatch: datastore error", "err", err)
		return
	}
	if deleted > 0 {
		h.hub.Publish("sms_deleted", map[string]any{"ids": req.IDs, "deleted": deleted})
	}
	h.writeJSON(w, r, http.StatusOK, DeleteBatchResponse{Deleted: deleted})
}

type SendRequest struct {
	Peer    string `json:"peer"`
	Content string `json:"content"`
}

type SendResponse struct {
	ReqID  uint64 `json:"req_id"`
	Status string `json:"status"`
}

func (h *handler) send(w http.ResponseWriter, r *http.Request) {
	var sendRequest SendRequest
	if err := json.UnmarshalRead(r.Body, &sendRequest); err != nil {
		h.onError(w, r, http.StatusBadRequest, "invalid JSON", "send: unmarshal JSON", "err", err)
		return
	}
	normalizedPeer, err := jsontypes.ValidateDialPeer(sendRequest.Peer)
	if err != nil {
		h.onError(w, r, http.StatusBadRequest, "invalid recipient number", "send: invalid peer", "peer", sendRequest.Peer, "err", err)
		return
	}
	if strings.TrimSpace(sendRequest.Content) == "" {
		h.onError(w, r, http.StatusBadRequest, "message content must not be empty", "send: empty content")
		return
	}
	if len(sendRequest.Content) > mqttsrv.MaxContentLen {
		h.onError(w, r, http.StatusBadRequest, "message content too long", "send: content too long")
		return
	}

	reqID, err := h.sendSMS(normalizedPeer, sendRequest.Content)
	if err != nil {
		h.onError(w, r, http.StatusInternalServerError, "failed to queue sms", "send: sendSMS failed", "err", err)
		return
	}
	h.writeJSON(w, r, http.StatusAccepted, SendResponse{
		ReqID:  reqID,
		Status: "queued",
	})
}
