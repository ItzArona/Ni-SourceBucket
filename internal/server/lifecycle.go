package server

import (
	"context"
	"errors"
	"net"
	"net/http"
	"time"
)

// HTTPConfig bounds slow clients without buffering or interrupting large streams
// with http.TimeoutHandler. The listener is supplied so startup failures are fatal.
type HTTPConfig struct {
	ReadHeaderTimeout time.Duration
	ReadTimeout       time.Duration
	WriteTimeout      time.Duration
	IdleTimeout       time.Duration
	ShutdownTimeout   time.Duration
	MaxHeaderBytes    int
}

func DefaultHTTPConfig() HTTPConfig {
	return HTTPConfig{ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 10 * time.Minute, WriteTimeout: 10 * time.Minute, IdleTimeout: 60 * time.Second, ShutdownTimeout: 30 * time.Second, MaxHeaderBytes: 32 << 10}
}

func Run(ctx context.Context, listener net.Listener, handler http.Handler, settings HTTPConfig) error {
	if ctx == nil || listener == nil || handler == nil {
		return errors.New("HTTP context, listener and handler are required")
	}
	defaults := DefaultHTTPConfig()
	if settings.ReadHeaderTimeout <= 0 {
		settings.ReadHeaderTimeout = defaults.ReadHeaderTimeout
	}
	if settings.ReadTimeout <= 0 {
		settings.ReadTimeout = defaults.ReadTimeout
	}
	if settings.WriteTimeout <= 0 {
		settings.WriteTimeout = defaults.WriteTimeout
	}
	if settings.IdleTimeout <= 0 {
		settings.IdleTimeout = defaults.IdleTimeout
	}
	if settings.ShutdownTimeout <= 0 {
		settings.ShutdownTimeout = defaults.ShutdownTimeout
	}
	if settings.MaxHeaderBytes <= 0 {
		settings.MaxHeaderBytes = defaults.MaxHeaderBytes
	}
	httpServer := &http.Server{Handler: handler, ReadHeaderTimeout: settings.ReadHeaderTimeout, ReadTimeout: settings.ReadTimeout, WriteTimeout: settings.WriteTimeout, IdleTimeout: settings.IdleTimeout, MaxHeaderBytes: settings.MaxHeaderBytes}
	finished := make(chan error, 1)
	go func() { finished <- httpServer.Serve(listener) }()
	select {
	case err := <-finished:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		// A fresh context grants active downloads time to finish after SIGTERM.
		shutdownCtx, cancel := context.WithTimeout(context.Background(), settings.ShutdownTimeout)
		defer cancel()
		err := httpServer.Shutdown(shutdownCtx)
		if err != nil {
			_ = httpServer.Close()
		}
		serveErr := <-finished
		if err != nil {
			return err
		}
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			return serveErr
		}
		return nil
	}
}
