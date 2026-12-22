package agent

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/adguard"
	"github.com/mhsanaei/3x-ui/v3/internal/agentproto"
	"github.com/mhsanaei/3x-ui/v3/internal/config"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
)

// Server answers the master. Every request needs the pairing secret, and a wrong
// path, method or secret all get the same bare 404, so a response never says which.
type Server struct {
	core     *Core
	secret   string
	guid     string
	geoDir   string
	geoSums  geoSumCache
	updater  *updater
	sidecars *sidecarHost
	decoy    *decoyHost
	tproxy   *tproxyHost
	guard    *guardHost
	httpLog  serverLog
	sys      sysSampler
	routes   map[string]http.HandlerFunc
	paths    map[string]bool
	refusals refusalLog
	// adguardLogin changes the account of AdGuard Home: the manager's, unless a test sets another.
	adguardLogin func(user, password string) error
}

func NewServer(core *Core, state *State, secret string) (*Server, error) {
	guid, err := state.Guid()
	if err != nil {
		return nil, err
	}
	// The core reads its geo files from the folder it is started from.
	sidecars := newSidecarHost(state, defaultSidecars())
	s := &Server{
		core:     core,
		secret:   secret,
		guid:     guid,
		geoDir:   config.GetBinFolderPath(),
		updater:  &updater{stateDir: state.Dir()},
		sidecars: sidecars,
		decoy:    newDecoyHost(state, frontProxyRunner{}, sidecars, guid, filepath.Join(state.Dir(), decoyCertsDir)),
		// adguardLogin is the manager's, so a change of account stops and starts the one process the sidecar sees.
		adguardLogin: adguard.GetManager().SetCredentials,
	}
	// The decoy's certificate is let through ufw for the time of an attempt, as the panel does for its own.
	opener := newHostOpener()
	s.decoy.firewall = opener
	s.guard = newGuardHost(state, newGuardFirewall(), opener)
	// The Telegram proxy sits behind the decoy: it takes its domain, and the decoy takes its routes.
	s.tproxy = newTproxyHost(state, newLocalEngines(), s.decoy.Domain, s.decoy.Wake)
	s.decoy.routes = s.tproxy.Routes
	s.routes = map[string]http.HandlerFunc{}
	s.paths = map[string]bool{}
	for _, route := range []struct {
		method, path string
		handler      http.HandlerFunc
	}{
		{http.MethodPut, agentproto.PathConfig, s.putConfig},
		{http.MethodGet, agentproto.PathStatus, s.getStatus},
		{http.MethodGet, agentproto.PathStats, s.getStats},
		{http.MethodPost, agentproto.PathRestart, s.postRestart},
		{http.MethodGet, agentproto.PathGeo, s.getGeo},
		{http.MethodPut, agentproto.PathGeo, s.putGeo},
		{http.MethodGet, agentproto.PathLogs, s.getLogs},
		{http.MethodPost, agentproto.PathUpdate, s.postUpdate},
		{http.MethodGet, agentproto.PathUpdate, s.getUpdate},
		{http.MethodPut, agentproto.PathSidecars, s.putSidecars},
		{http.MethodPut, agentproto.PathDecoy, s.putDecoy},
		{http.MethodPut, agentproto.PathDecoySite, s.putDecoySite},
		{http.MethodPut, agentproto.PathAdGuardLogin, s.putAdGuardLogin},
		{http.MethodPut, agentproto.PathTproxy, s.putTproxy},
		{http.MethodGet, agentproto.PathPortGuard, s.getPortGuard},
		{http.MethodPost, agentproto.PathPortGuardPlan, s.postPortGuardPlan},
		{http.MethodPost, agentproto.PathPortGuardApply, s.postPortGuardApply},
		{http.MethodPost, agentproto.PathPortGuardConfirm, s.postPortGuardConfirm},
		{http.MethodPost, agentproto.PathPortGuardRollback, s.postPortGuardRollback},
	} {
		s.routes[route.method+" "+route.path] = route.handler
		s.paths[route.path] = true
	}
	// The first sample only sets the baseline the later ones are measured from.
	s.sys.sample()
	return s, nil
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	handler, found := s.routes[r.Method+" "+r.URL.Path]
	authorization := r.Header.Get("Authorization")
	var reason string
	switch {
	case !found && s.paths[r.URL.Path]:
		reason = "wrong method"
	case !found:
		reason = "unknown path"
	case authorization == "":
		reason = "no secret"
	case !agentproto.CheckBearer(authorization, s.secret):
		reason = "wrong secret"
	}
	if reason != "" {
		s.refusals.note(r, reason)
		http.NotFound(w, r)
		return
	}
	handler(w, r)
}

// RunHosts keeps the helper programs, the decoy, the Telegram proxy and the closed ports as the master asked until ctx ends.
func (s *Server) RunHosts(ctx context.Context) {
	var wg sync.WaitGroup
	wg.Go(func() { s.sidecars.Run(ctx) })
	wg.Go(func() { s.decoy.Run(ctx) })
	wg.Go(func() { s.tproxy.Run(ctx) })
	wg.Go(func() { s.guard.Run(ctx) })
	wg.Wait()
}

// newHTTPServer is the server the master's requests are answered by, however they reach the agent.
func (s *Server) newHTTPServer() *http.Server {
	return &http.Server{
		Handler:           s,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       2 * time.Minute,
		WriteTimeout:      5 * time.Minute,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    16 << 10,
		ErrorLog:          log.New(&s.httpLog, "", 0),
	}
}

// Serve answers on ln until ctx ends; tlsConfig carries the certificate and the SNI gate.
func (s *Server) Serve(ctx context.Context, ln net.Listener, tlsConfig *tls.Config) error {
	srv := s.newHTTPServer()
	srv.TLSConfig = tlsConfig
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		<-ctx.Done()
		shutdown, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		_ = srv.Shutdown(shutdown)
	}()

	err := srv.ServeTLS(ln, "", "")
	cancel()
	<-stopped
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// serverLog logs one failed handshake a minute, with a count of the rest: the port is open to the
// world, and a flood of them would fill the log GET /v1/logs serves. Anything else is a warning.
type serverLog struct {
	mu     sync.Mutex
	last   time.Time
	held   int
	now    func() time.Time                 // time.Now unless a test sets it
	debugf func(format string, args ...any) // logger.Debugf unless a test sets it
	warnf  func(format string, args ...any) // logger.Warningf unless a test sets it
}

// isHandshakeComplaint reports whether a line of the http server's log is about a connection that
// never got as far as a request, which anyone who can reach the port can cause.
func isHandshakeComplaint(line string) bool {
	return strings.HasPrefix(line, "http: TLS handshake error from ") ||
		strings.HasPrefix(line, "http2: server: error reading preface from client ")
}

func (l *serverLog) Write(p []byte) (int, error) {
	line := strings.TrimSpace(string(p))
	if !isHandshakeComplaint(line) {
		warnf := logger.Warningf
		if l.warnf != nil {
			warnf = l.warnf
		}
		warnf("agent: http: %s", line)
		return len(p), nil
	}
	now, debugf := time.Now, logger.Debugf
	if l.now != nil {
		now = l.now
	}
	if l.debugf != nil {
		debugf = l.debugf
	}
	at := now()
	l.mu.Lock()
	if !l.last.IsZero() && at.Sub(l.last) < refusalLogEvery {
		l.held++
		l.mu.Unlock()
		return len(p), nil
	}
	held := l.held
	l.last, l.held = at, 0
	l.mu.Unlock()

	more := ""
	if held > 0 {
		more = fmt.Sprintf(" (%d more like it since the last line)", held)
	}
	debugf("agent: http: %s%s", line, more)
	return len(p), nil
}

func (s *Server) putConfig(w http.ResponseWriter, r *http.Request) {
	restart := false
	if value := r.URL.Query().Get(agentproto.QueryRestartOnUserRemoval); value != "" {
		parsed, err := strconv.ParseBool(value)
		if err != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("%s must be true or false", agentproto.QueryRestartOnUserRemoval))
			return
		}
		restart = parsed
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, agentproto.MaxConfigBytes))
	if err != nil {
		status := http.StatusBadRequest
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			status = http.StatusRequestEntityTooLarge
		}
		writeError(w, status, err.Error())
		return
	}
	resp, err := s.core.Apply(r.Context(), body, restart)
	replyApplied(w, resp, err)
}

func (s *Server) postRestart(w http.ResponseWriter, r *http.Request) {
	err := s.core.Restart(r.Context())
	// No config came with this request, so a core that will not come back is the agent's
	// failure, and 422 is left to mean a refused push.
	var refused *ConfigError
	if errors.As(err, &refused) {
		err = errors.New(refused.Reason)
	}
	snap := s.core.Snapshot()
	replyApplied(w, agentproto.ConfigResponse{
		Revision:  snap.Revision,
		Applied:   agentproto.AppliedRestart,
		XrayState: snap.XrayState,
	}, err)
}

func replyApplied(w http.ResponseWriter, resp agentproto.ConfigResponse, err error) {
	var refused *ConfigError
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, resp)
	case errors.As(err, &refused):
		writeError(w, http.StatusUnprocessableEntity, refused.Reason)
	case errors.Is(err, ErrNoConfig):
		writeError(w, http.StatusConflict, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}

func (s *Server) getStatus(w http.ResponseWriter, _ *http.Request) {
	snap := s.core.Snapshot()
	sys := s.sys.sample()
	hostname, _ := os.Hostname()
	writeJSON(w, http.StatusOK, agentproto.Status{
		AgentVersion:   config.GetPanelVersion(),
		Hostname:       hostname,
		Guid:           s.guid,
		ConfigRevision: snap.Revision,
		XrayVersion:    snap.XrayVersion,
		XrayState:      snap.XrayState,
		XrayError:      snap.XrayError,
		CpuPct:         sys.cpu,
		MemPct:         sys.mem,
		UptimeSecs:     sys.uptime,
		NetUp:          sys.netUp,
		NetDown:        sys.netDown,
		Sidecars:       s.sidecars.States(),
		Decoy:          s.decoy.State(),
		Tproxy:         s.tproxy.Engines(),

		MemUsedBytes:      sys.memUsed,
		MemTotalBytes:     sys.memTotal,
		MemAvailableBytes: sys.memAvailable,
		PhysicalCores:     sys.physicalCores,
		LogicalCores:      sys.logicalCores,
		TcpCount:          sys.tcp,
		UdpCount:          sys.udp,
		Loads:             sys.loads,
		Unavailable:       sys.unavailable,
	})
}

func (s *Server) putDecoy(w http.ResponseWriter, r *http.Request) {
	var spec agentproto.DecoySpec
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, agentproto.MaxDecoyBytes)).Decode(&spec); err != nil {
		writeError(w, http.StatusBadRequest, "the decoy is not a JSON object: "+err.Error())
		return
	}
	view, err := s.decoy.Set(spec)
	var refused *agentproto.DecoyError
	switch {
	case err == nil:
		s.tproxy.Wake() // its domain may be another now
		writeJSON(w, http.StatusOK, view)
	case errors.As(err, &refused):
		writeError(w, http.StatusBadRequest, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "keep the decoy: "+err.Error())
	}
}

// putAdGuardLogin replaces the account of AdGuard Home with the one the master sends, by the rules its own page
// keeps. The password is only hashed here, and no answer or log line repeats it.
func (s *Server) putAdGuardLogin(w http.ResponseWriter, r *http.Request) {
	var login agentproto.AdGuardLogin
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, agentproto.MaxAdGuardLoginBytes)).Decode(&login); err != nil {
		writeError(w, http.StatusBadRequest, "the login is not a JSON object with a user and a password")
		return
	}
	if err := adguard.ValidateCredentials(login.User, login.Password); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	switch err := s.adguardLogin(login.User, login.Password); {
	case err == nil:
		writeJSON(w, http.StatusOK, agentproto.AdGuardLoginAnswer{User: login.User})
	case errors.Is(err, adguard.ErrNotInstalled):
		writeError(w, http.StatusConflict, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "set the login of AdGuard Home: "+err.Error())
	}
}

func (s *Server) putSidecars(w http.ResponseWriter, r *http.Request) {
	var spec agentproto.SidecarsSpec
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, agentproto.MaxSidecarsBytes)).Decode(&spec); err != nil {
		writeError(w, http.StatusBadRequest, "the helper programs are not a JSON list of names: "+err.Error())
		return
	}
	view, err := s.sidecars.Set(spec.Enabled)
	var unknown *agentproto.UnknownSidecarError
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, view)
	case errors.As(err, &unknown):
		writeError(w, http.StatusBadRequest, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "keep the helper programs: "+err.Error())
	}
}

// putTproxy replaces the Telegram web proxy inbounds the agent serves; the answer says how each engine stands.
func (s *Server) putTproxy(w http.ResponseWriter, r *http.Request) {
	var spec agentproto.TproxySpec
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, agentproto.MaxTproxyBytes)).Decode(&spec); err != nil {
		writeError(w, http.StatusBadRequest, "the Telegram proxy inbounds are not a JSON object: "+err.Error())
		return
	}
	view, err := s.tproxy.Set(spec)
	var refused *agentproto.TproxyError
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, view)
	case errors.As(err, &refused):
		writeError(w, http.StatusBadRequest, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "keep the Telegram proxy inbounds: "+err.Error())
	}
}

func (s *Server) getStats(w http.ResponseWriter, _ *http.Request) {
	stats, err := s.core.Stats()
	switch {
	case err == nil:
		stats.SidecarsRevision = s.sidecars.Revision()
		stats.DecoyRevision = s.decoy.Revision()
		stats.DecoySites = s.decoy.Sites()
		stats.TproxyRevision = s.tproxy.Revision()
		writeJSON(w, http.StatusOK, stats)
	case errors.Is(err, ErrCoreRestarted):
		writeError(w, http.StatusServiceUnavailable, err.Error())
	default:
		writeError(w, http.StatusBadGateway, "the core did not answer: "+err.Error())
	}
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, agentproto.ErrorBody{Error: message})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	raw, err := json.Marshal(v)
	if err != nil {
		http.Error(w, "encode response", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}
