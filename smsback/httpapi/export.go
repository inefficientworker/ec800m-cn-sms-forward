package httpapi

import (
	"encoding/csv"
	"encoding/json/v2"
	"net/http"
	"strconv"
	"strings"
	"time"

	"smsback/datastore"
)

type ExportJSONPayload struct {
	ExportedAt int64           `json:"exported_at"`
	Total      int64           `json:"total"`
	Count      int             `json:"count"`
	Items      []datastore.SMS `json:"items"`
}

func (h *handler) exportSMS(w http.ResponseWriter, r *http.Request) {
	opts, err := parseQueryOptions(r)
	if err != nil {
		h.onError(w, r, http.StatusBadRequest, err.Error(), "export: parse query options", "err", err)
		return
	}
	opts.Offset = 0
	opts.Limit = datastore.MaxExport

	res, err := h.dataStore.QueryForExport(r.Context(), opts)
	if err != nil {
		h.onError(w, r, http.StatusInternalServerError, "failed to export", "export: query failed", "err", err)
		return
	}

	now := time.Now().UTC()
	stamp := now.Format("20060102-150405")
	format := strings.ToLower(strings.TrimSpace(r.FormValue("format")))
	if format == "" {
		format = "csv"
	}

	switch format {
	case "json":
		payload := ExportJSONPayload{
			ExportedAt: now.Unix(),
			Total:      res.Total,
			Count:      len(res.Items),
			Items:      res.Items,
		}
		data, err := json.Marshal(payload)
		if err != nil {
			h.onError(w, r, http.StatusInternalServerError, "failed to export", "export json marshal failed", "err", err)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="sms-export-`+stamp+`.json"`)
		w.WriteHeader(http.StatusOK)
		if _, err := w.Write(data); err != nil {
			h.logger.ErrorContext(r.Context(), "export json write failed", "err", err)
		}

	case "csv":
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="sms-export-`+stamp+`.csv"`)
		w.WriteHeader(http.StatusOK)
		// UTF-8 BOM so Microsoft Excel detects Chinese characters properly.
		_, _ = w.Write([]byte{0xEF, 0xBB, 0xBF})

		cw := csv.NewWriter(w)
		_ = cw.Write([]string{"id", "direction", "time_utc", "timestamp", "peer", "content"})
		for _, item := range res.Items {
			t := time.Time(item.Time).UTC()
			_ = cw.Write([]string{
				strconv.Itoa(item.ID),
				item.Direction.String(),
				t.Format(time.RFC3339),
				strconv.FormatInt(t.Unix(), 10),
				item.Peer.String(),
				item.Content,
			})
		}
		cw.Flush()
		if err := cw.Error(); err != nil {
			h.logger.ErrorContext(r.Context(), "export csv write failed", "err", err)
		}

	default:
		h.onError(w, r, http.StatusBadRequest, "unsupported export format (use csv or json)", "export: invalid format", "format", format)
	}
}
