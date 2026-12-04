package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
)

// writeJSON sends v with an ETag and Cache-Control, answering 304 when the
// client already has this exact body. Map controllers on slow links send
// If-None-Match and get an empty reply until the weather changes.
func writeJSON(w http.ResponseWriter, r *http.Request, v any, maxAge int) {
	body, err := json.Marshal(v)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not encode the response")
		return
	}
	writeBody(w, r, append(body, '\n'), "application/json; charset=utf-8", maxAge)
}

// writeBody sends body with an ETag (a hash of it) and Cache-Control, or an
// empty 304 when If-None-Match already names it.
func writeBody(w http.ResponseWriter, r *http.Request, body []byte, contentType string, maxAge int) {
	sum := sha256.Sum256(body)
	etag := `"` + hex.EncodeToString(sum[:12]) + `"`

	h := w.Header()
	h.Set("ETag", etag)
	h.Set("Cache-Control", "public, max-age="+strconv.Itoa(maxAge))
	h.Set("Vary", "Accept-Encoding")
	if matchesETag(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	h.Set("Content-Type", contentType)
	h.Set("Content-Length", strconv.Itoa(len(body)))
	_, _ = w.Write(body)
}

func matchesETag(header, etag string) bool {
	for _, t := range strings.Split(header, ",") {
		t = strings.TrimSpace(t)
		if t == "*" || strings.TrimPrefix(t, "W/") == etag {
			return true
		}
	}
	return false
}

type errorBody struct {
	Error string `json:"error"`
}

// writeError sends {"error": msg}. Errors are not cached, except that a
// missing station may be cached briefly like the data itself.
func writeError(w http.ResponseWriter, status int, msg string) {
	h := w.Header()
	if status == http.StatusNotFound {
		h.Set("Cache-Control", "public, max-age=60")
	} else {
		h.Set("Cache-Control", "no-store")
	}
	h.Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(errorBody{Error: msg})
}

// pick keeps only the named top-level fields of v (as JSON), plus "station"
// so each entry can still be told apart. With no fields, v is returned as is.
func pick(v any, fields []string) any {
	if len(fields) == 0 {
		return v
	}
	b, err := json.Marshal(v)
	if err != nil {
		return v
	}
	var all map[string]json.RawMessage
	if json.Unmarshal(b, &all) != nil {
		return v
	}
	out := make(map[string]json.RawMessage, len(fields)+1)
	if st, ok := all["station"]; ok {
		out["station"] = st
	}
	for _, f := range fields {
		if val, ok := all[f]; ok {
			out[f] = val
		}
	}
	return out
}
