// Package ipc connects configurator and service over a named pipe (Windows)
// or a Unix socket (everywhere else). Requests are HTTP POSTs with JSON
// bodies; who may connect is decided by the permissions of the endpoint.
package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"time"

	"xtuiconsole/internal/api"
	"xtuiconsole/internal/engine"
)

const maxBody = 64 << 20

func handle[Q, R any](mux *http.ServeMux, m api.Method[Q, R], f func(context.Context, Q) (R, error)) {
	mux.HandleFunc("POST /"+string(m), func(w http.ResponseWriter, r *http.Request) {
		var q Q
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
		if err == nil {
			err = json.Unmarshal(body, &q)
		}
		if err != nil {
			reply(w, http.StatusBadRequest, &api.Error{Code: api.ErrBadRequest, Message: err.Error()})
			return
		}
		res, err := f(r.Context(), q)
		if err != nil {
			e, ok := errors.AsType[*api.Error](err)
			if !ok {
				e = &api.Error{Code: api.ErrInternal, Message: err.Error()}
			}
			reply(w, http.StatusUnprocessableEntity, e)
			return
		}
		reply(w, http.StatusOK, res)
	})
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// Server exposes an engine on an endpoint.
type Server struct {
	http *http.Server
	l    net.Listener
}

// Listen claims the endpoint. It fails if another instance is serving on it.
func Listen(ep Endpoint) (*Server, error) {
	l, err := listen(ep)
	if err != nil {
		return nil, err
	}
	return &Server{l: l}, nil
}

// Serve handles requests until Close is called.
func (s *Server) Serve(e *engine.Engine) error {
	mux := http.NewServeMux()
	handle(mux, api.StatusGet, e.Status)
	handle(mux, api.SettingsGet, e.GetSettings)
	handle(mux, api.SettingsSet, e.SetSettings)
	handle(mux, api.ProfileList, e.ListProfiles)
	handle(mux, api.ProfileGet, e.GetProfile)
	handle(mux, api.ProfileCreate, e.CreateProfile)
	handle(mux, api.ProfileUpdate, e.UpdateProfile)
	handle(mux, api.ProfileRename, e.RenameProfile)
	handle(mux, api.ProfileDelete, e.DeleteProfile)
	handle(mux, api.ProfileAutostart, e.SetAutostart)
	handle(mux, api.ProfileStart, e.StartProfile)
	handle(mux, api.ProfileStop, e.StopProfile)
	handle(mux, api.ProfileRestart, e.RestartProfile)
	handle(mux, api.ProfileLogs, e.ProfileLogs)
	handle(mux, api.ProfileLinks, e.ProfileLinks)
	handle(mux, api.GroupList, e.ListGroups)
	handle(mux, api.GroupSave, e.SaveGroup)
	handle(mux, api.GroupDelete, e.DeleteGroup)
	handle(mux, api.GroupRefresh, e.RefreshGroup)
	handle(mux, api.NodeList, e.ListNodes)
	handle(mux, api.NodeAdd, e.AddNodes)
	handle(mux, api.NodeUpdate, e.UpdateNode)
	handle(mux, api.NodeDelete, e.DeleteNodes)
	s.http = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	err := s.http.Serve(s.l)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// Close stops accepting requests and drops open connections.
func (s *Server) Close() {
	if s.http != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if s.http.Shutdown(ctx) != nil {
			_ = s.http.Close()
		}
	}
	_ = s.l.Close()
}
