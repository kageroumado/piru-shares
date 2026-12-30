package shares

import (
	"net"
	"net/http"
	"net/netip"
	"strings"

	"github.com/kageroumado/piru-shares/wire"
)

const (
	adminStats  = "/admin/stats"
	adminShares = "/admin/s/"
)

// Admin is the operator's handler, for a listener only this host can reach:
//
//	GET    /admin/stats     aggregate counts (Stats)
//	DELETE /admin/s/{id}    take a share down by its id
//
// It has no password: the loopback listener is the access control. A request is answered only
// when its Host header names this host by a loopback address or as localhost, so a page in a
// browser on this host cannot reach it through a name it has pointed here.
func (s *Server) Admin() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setCommonHeaders(w.Header())
		if !loopbackHost(r.Host) {
			closeUnread(w, r)
			writeError(w, http.StatusForbidden, "the admin listener answers to a loopback address only")
			return
		}
		path := r.URL.EscapedPath()
		switch {
		case path == adminStats:
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				methodNotAllowed(w, r, "GET, HEAD")
				return
			}
			st, err := s.Stats()
			if err != nil {
				s.internal(w, "stats", err)
				return
			}
			writeJSON(w, http.StatusOK, st)
		case strings.HasPrefix(path, adminShares):
			if r.Method != http.MethodDelete {
				methodNotAllowed(w, r, "DELETE")
				return
			}
			s.takedown(w, r, path[len(adminShares):])
		default:
			closeUnread(w, r)
			w.WriteHeader(http.StatusNotFound)
		}
	})
}

// takedown removes a share whoever holds its token: 204 when a live share went, 404 when none
// had the id. The log line says that a takedown was asked for and whether it removed anything,
// and never which id.
func (s *Server) takedown(w http.ResponseWriter, r *http.Request, id string) {
	closeUnread(w, r)
	removed := false
	if wire.ValidID(id) {
		var err error
		if removed, err = s.store.Remove(id, s.clock.Now().Unix(), s.idle()); err != nil {
			s.internal(w, "takedown", err)
			return
		}
	}
	s.log.Info("admin takedown", "removed", removed)
	if !removed {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	s.stats.takedowns.Add(1)
	w.WriteHeader(http.StatusNoContent)
}

// loopbackHost reports whether a Host header value is a loopback address or localhost, with or
// without a port.
func loopbackHost(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.Unmap().IsLoopback()
}
