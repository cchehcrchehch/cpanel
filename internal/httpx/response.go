package httpx

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
)

type Envelope struct {
	Code    int    `json:"code"`
	Message string `json:"message,omitempty"`
	Data    any    `json:"data,omitempty"`
}

func WriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func OK(w http.ResponseWriter, data any) {
	if data == nil {
		data = map[string]any{}
	}
	WriteJSON(w, http.StatusOK, Envelope{Code: http.StatusOK, Data: data})
}

func Err(w http.ResponseWriter, code int, msg string) {
	if code <= 0 {
		code = http.StatusInternalServerError
	}
	WriteJSON(w, http.StatusOK, Envelope{Code: code, Message: msg})
}

func StatusErr(w http.ResponseWriter, status int, code int, msg string) {
	if code == 0 {
		code = status
	}
	WriteJSON(w, status, Envelope{Code: code, Message: msg})
}

func Decode(r *http.Request, maxBytes int64, v any) error {
	if maxBytes <= 0 {
		maxBytes = 1 << 20
	}
	defer r.Body.Close()
	dec := json.NewDecoder(io.LimitReader(r.Body, maxBytes+1))
	if err := dec.Decode(v); err != nil {
		if errors.Is(err, io.EOF) {
			return errors.New("empty request body")
		}
		return err
	}
	return nil
}

// BindQuery reads a query parameter with a default value.
func BindQuery(r *http.Request, key, def string) string {
	if v := r.URL.Query().Get(key); v != "" {
		return v
	}
	return def
}

func SafeHeaderValue(s string) bool {
	return !strings.ContainsAny(s, "\r\n\x00")
}
