/*
Copyright © 2026 Leslie Standifer
*/

package templatehost

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

// Options configures the template API.
type Options struct {
	Store *Store
	// Allow admits a request; anything it refuses gets the same 404 as a
	// route that does not exist, so a caller cannot tell the API is there.
	// Wire it to gatewaytls.Manager.IsGateway. Required: nil admits nobody.
	Allow func(*http.Request) bool
	// Changed is called after every successful write, so the server reloads
	// its prompts at once instead of on its next poll. Optional.
	Changed func()
	Log     *slog.Logger
}

// Wrap serves the template API under /templates and passes every other
// request to next. Use it only on the handler given to the gateway mTLS
// listener: the plain listener and stdio mode never carry these routes.
// Wrap also cleans leftover temporary files every 10 minutes for as long as
// the process runs.
func Wrap(next http.Handler, o Options) http.Handler {
	h := Handler(o)
	go func() {
		for {
			o.Store.CleanTemps(10 * time.Minute)
			time.Sleep(10 * time.Minute)
		}
	}()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/templates" || strings.HasPrefix(r.URL.Path, "/templates/") {
			h.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Handler is the template API on its own:
//
//	GET    /templates                         Listing
//	GET    /templates/{builtin|custom}/{file} the Markdown, ETag "<sha256>"
//	PUT    /templates/custom/{file}           If-None-Match: *  creates (409 if taken)
//	                                          If-Match: "<sha>" replaces (412 if changed)
//	POST   /templates/custom/{file}/rename    {"to":"<file>"}  (409 if taken)
//	DELETE /templates/custom/{file}
//
// Writes answer the new file's FileInfo. Errors are {"error": "..."}.
func Handler(o Options) http.Handler {
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /templates", func(w http.ResponseWriter, _ *http.Request) {
		l, err := o.Store.Listing()
		if err != nil {
			fail(w, o.Log, err)
			return
		}
		writeJSON(w, http.StatusOK, l)
	})
	mux.HandleFunc("GET /templates/{dir}/{file}", func(w http.ResponseWriter, r *http.Request) {
		data, info, err := o.Store.Read(r.PathValue("dir"), r.PathValue("file"))
		if err != nil {
			fail(w, o.Log, err)
			return
		}
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		w.Header().Set("ETag", `"`+info.SHA256+`"`)
		w.Header().Set("Last-Modified", info.ModTime.Format(http.TimeFormat))
		_, _ = w.Write(data)
	})
	mux.HandleFunc("PUT /templates/custom/{file}", func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(io.LimitReader(r.Body, MaxBytes+1))
		if err != nil {
			fail(w, o.Log, err)
			return
		}
		file := r.PathValue("file")
		var info FileInfo
		switch create, match := r.Header.Get("If-None-Match") == "*", unquote(r.Header.Get("If-Match")); {
		case create && match == "":
			info, err = o.Store.Create(file, data)
		case !create && match != "":
			info, err = o.Store.Replace(file, data, match)
		default:
			writeJSON(w, http.StatusPreconditionRequired, errBody{"send If-None-Match: * to create, or If-Match: \"<sha256>\" to replace"})
			return
		}
		if err != nil {
			fail(w, o.Log, err)
			return
		}
		changed(o)
		writeJSON(w, http.StatusOK, info)
	})
	mux.HandleFunc("POST /templates/custom/{file}/rename", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			To string `json:"to"`
		}
		dec := json.NewDecoder(io.LimitReader(r.Body, 4<<10))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, errBody{"body must be {\"to\":\"<file>\"}"})
			return
		}
		info, err := o.Store.Rename(r.PathValue("file"), body.To)
		if err != nil {
			fail(w, o.Log, err)
			return
		}
		changed(o)
		writeJSON(w, http.StatusOK, info)
	})
	mux.HandleFunc("DELETE /templates/custom/{file}", func(w http.ResponseWriter, r *http.Request) {
		if err := o.Store.Remove(r.PathValue("file")); err != nil {
			fail(w, o.Log, err)
			return
		}
		changed(o)
		w.WriteHeader(http.StatusNoContent)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if o.Allow == nil || !o.Allow(r) {
			http.NotFound(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func changed(o Options) {
	if o.Changed != nil {
		o.Changed()
	}
}

type errBody struct {
	Error string `json:"error"`
}

// Status is the HTTP status the API answers err with. The gateway's client
// maps statuses back to the errors above.
func Status(err error) int {
	switch {
	case errors.Is(err, ErrNotFound):
		return http.StatusNotFound
	case errors.Is(err, ErrExists):
		return http.StatusConflict
	case errors.Is(err, ErrChanged):
		return http.StatusPreconditionFailed
	case errors.Is(err, ErrInvalid):
		return http.StatusBadRequest
	case errors.Is(err, ErrTooLarge):
		return http.StatusRequestEntityTooLarge
	case errors.Is(err, ErrNoStore), errors.Is(err, fs.ErrPermission):
		return http.StatusForbidden
	default:
		return http.StatusInternalServerError
	}
}

func fail(w http.ResponseWriter, log *slog.Logger, err error) {
	status := Status(err)
	msg := err.Error()
	if status == http.StatusForbidden && !errors.Is(err, ErrNoStore) {
		msg = "the custom templates store is not writable by this server"
	}
	if status == http.StatusInternalServerError {
		log.Error("template request failed", "err", err)
		msg = "internal error"
	}
	writeJSON(w, status, errBody{msg})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func unquote(etag string) string {
	etag = strings.TrimPrefix(strings.TrimSpace(etag), "W/")
	return strings.Trim(etag, `"`)
}
