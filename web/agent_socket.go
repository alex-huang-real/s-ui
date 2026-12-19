package web

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/alireza0/s-ui/api"
	"github.com/alireza0/s-ui/config"
	"github.com/alireza0/s-ui/logger"
	"github.com/alireza0/s-ui/util/common"
	"github.com/gin-gonic/gin"
)

func newAgentSocketEngine(baseURL string) *gin.Engine {
	if config.IsDebug() {
		gin.SetMode(gin.DebugMode)
	} else {
		gin.DefaultWriter = io.Discard
		gin.DefaultErrorWriter = io.Discard
		gin.SetMode(gin.ReleaseMode)
	}
	engine := gin.New()
	engine.Use(gin.Recovery())
	engine.POST("/agent/sync", api.AgentSync)
	if baseURL != "" && baseURL != "/" {
		engine.POST(baseURL+"agent/sync", api.AgentSync)
	}
	return engine
}

func listenAgentSocket(sockPath string) (net.Listener, error) {
	if !filepath.IsAbs(sockPath) {
		return nil, common.NewError("SUI_AGENT_SOCKET must be an absolute path: ", sockPath)
	}
	dir := filepath.Dir(sockPath)
	if err := os.MkdirAll(dir, 0750); err != nil {
		return nil, err
	}
	if fi, err := os.Lstat(sockPath); err == nil {
		if fi.Mode()&os.ModeSocket == 0 {
			return nil, common.NewError("SUI_AGENT_SOCKET exists and is not a socket: ", sockPath)
		}
		conn, dialErr := net.DialTimeout("unix", sockPath, time.Second)
		if dialErr == nil {
			_ = conn.Close()
			return nil, common.NewError("SUI_AGENT_SOCKET is already in use: ", sockPath)
		}
		if err := os.Remove(sockPath); err != nil {
			return nil, err
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(sockPath, 0660); err != nil {
		_ = ln.Close()
		_ = os.Remove(sockPath)
		return nil, err
	}
	return ln, nil
}

func (s *Server) startAgentSocket(baseURL, sockPath string) error {
	ln, err := listenAgentSocket(sockPath)
	if err != nil {
		return err
	}
	s.agentSocketListener = ln
	s.agentSocketPath = sockPath
	s.agentSocketServer = &http.Server{
		Handler:           newAgentSocketEngine(baseURL),
		ReadHeaderTimeout: 20 * time.Second,
		ReadTimeout:       5 * time.Minute,
		WriteTimeout:      5 * time.Minute,
		IdleTimeout:       2 * time.Minute,
	}
	logger.Info("agent sync server run unix on", ln.Addr())
	go func() {
		if err := s.agentSocketServer.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Warning("agent sync unix server err:", err)
		}
	}()
	return nil
}

func (s *Server) stopAgentSocket() error {
	var err error
	if s.agentSocketServer != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		err = s.agentSocketServer.Shutdown(ctx)
		cancel()
		if err != nil && s.agentSocketListener != nil {
			_ = s.agentSocketListener.Close()
		}
	} else if s.agentSocketListener != nil {
		err = s.agentSocketListener.Close()
	}
	if s.agentSocketPath != "" {
		if rmErr := os.Remove(s.agentSocketPath); rmErr != nil && !os.IsNotExist(rmErr) && err == nil {
			err = rmErr
		}
		s.agentSocketPath = ""
	}
	s.agentSocketServer = nil
	s.agentSocketListener = nil
	return err
}
