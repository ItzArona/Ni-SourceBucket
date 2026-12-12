package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"ni-sourcebucket/internal/cloudflare"
	"ni-sourcebucket/internal/config"
	"ni-sourcebucket/internal/database"
	"ni-sourcebucket/internal/domain"
	"ni-sourcebucket/internal/security"
	"ni-sourcebucket/internal/server"
	"ni-sourcebucket/internal/storage"
	"ni-sourcebucket/web"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "sourcebucket:", err)
		os.Exit(1)
	}
}

func loadConfig(args []string, output io.Writer) (*config.Config, error) {
	path := os.Getenv("NSB_CONFIG")
	if path == "" {
		path = ".env"
	}
	flags := flag.NewFlagSet("sourcebucket", flag.ContinueOnError)
	flags.SetOutput(output)
	flags.StringVar(&path, "config", path, "configuration .env file (defaults to NSB_CONFIG or .env)")
	if err := flags.Parse(args); err != nil {
		return nil, err
	}
	if flags.NArg() != 0 {
		return nil, errors.New("unexpected positional arguments")
	}
	return config.Load(path)
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) (err error) {
	cfg, err := loadConfig(args, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("load configuration: %w", err)
	}
	app, err := newApplication(ctx, cfg, web.Handler())
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, app.db.Close()) }()

	address := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	defer listener.Close()
	app.announce(log.New(stdout, "sourcebucket: ", log.LstdFlags), listener.Addr().String())
	return server.Run(ctx, listener, app.handler, server.DefaultHTTPConfig())
}

type application struct {
	cfg           *config.Config
	db            *database.Store
	security      *security.Service
	storage       *storage.Manager
	boundary      *cloudflare.Boundary
	handler       http.Handler
	setupRequired bool
}

func newApplication(ctx context.Context, cfg *config.Config, ui http.Handler) (_ *application, err error) {
	if ctx == nil || cfg == nil || ui == nil {
		return nil, errors.New("startup context, configuration and UI handler are required")
	}
	db, err := database.Open(cfg.DBPath)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, db.Close())
		}
	}()

	service, err := security.New(db, cfg)
	if err != nil {
		return nil, fmt.Errorf("initialize security: %w", err)
	}
	// New imports boot credentials only once and restores the persisted runtime.
	// Always restore the encrypted DB credentials, including rotations/disconnects,
	// rather than silently reverting to stale PAT or App credentials from the env.
	github, err := service.GitHubCredentials(ctx)
	if err != nil {
		return nil, fmt.Errorf("restore GitHub credentials: %w", err)
	}
	blobs := storage.New(cfg.StorageDir, cfg.MasterKey)
	if err := blobs.SetGitHub(github); err != nil {
		return nil, fmt.Errorf("configure GitHub storage: %w", err)
	}
	cnb, err := service.CNBCredentials(ctx)
	if err != nil {
		return nil, fmt.Errorf("restore CNB credentials: %w", err)
	}
	if err := blobs.SetCNB(cnb); err != nil {
		return nil, fmt.Errorf("configure CNB storage: %w", err)
	}
	boundary, err := cloudflare.NewBoundary(cfg.Runtime())
	if err != nil {
		return nil, fmt.Errorf("configure request boundary: %w", err)
	}
	status, err := service.BootstrapStatus(ctx)
	if err != nil {
		return nil, fmt.Errorf("read setup status: %w", err)
	}
	adapter := server.NewSecurityAdapter(service, db, cfg)
	settings := settingsBridge{service: service}
	api := server.New(cfg, adapter,
		server.WithRepository(adapter),
		server.WithCurseForgeIDStore(db),
		server.WithStorage(blobs),
		server.WithCapabilities(adapter),
		server.WithManagement(settings, blobs, boundary),
	)
	return &application{
		cfg: cfg, db: db, security: service, storage: blobs, boundary: boundary,
		handler:       boundary.Middleware(settingsSessionMiddleware(routeHandler(api, ui))),
		setupRequired: status.SetupRequired,
	}, nil
}

func (a *application) announce(logger *log.Logger, address string) {
	logger.Printf("listening on %s", address)
	if a.security != nil && a.security.AdminRecovered() {
		logger.Print("WARNING: admin credentials were reset from NSB_RESET_ADMIN_*; clear those variables from .env and restart")
	}
	if !a.setupRequired {
		return
	}
	if a.cfg.GeneratedBoot {
		logger.Printf("first-time setup token: %s", a.cfg.SetupToken)
	} else {
		logger.Print("first-time setup required; use the configured NSB_SETUP_TOKEN")
	}
}

func routeHandler(api, ui http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Dispatch by path, never Host, and do not use ServeMux's cleaning redirects.
		// Reserved namespaces never enter SPA fallback, even for HTML navigation.
		first, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
		lower := strings.ToLower(first)
		switch lower {
		case "api", "healthz", "bootstrap", "mcp":
			if first != lower || (lower != "api" && r.URL.Path != "/"+lower) {
				http.NotFound(w, r)
				return
			}
			api.ServeHTTP(w, r)
		case "v1", "v2":
			if first != lower {
				http.NotFound(w, r)
				return
			}
			api.ServeHTTP(w, r)
		case "readyz", "metrics":
			http.NotFound(w, r)
		default:
			ui.ServeHTTP(w, r)
		}
	})
}

// The server keeps its opaque security actor private. Carry only the request's
// session credential across this cmd-local seam, then authenticate it again in
// the service. No display-name actor is forged, and API-key rate slots are not
// charged twice: administrative settings require an actual browser session.
type settingsSessionKey struct{}
type settingsSession struct{ credential, ip string }

func settingsSessionMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if cookie, err := r.Cookie("nsb_session"); err == nil {
			value := settingsSession{credential: cookie.Value, ip: cloudflare.ClientIP(r)}
			r = r.WithContext(context.WithValue(r.Context(), settingsSessionKey{}, value))
		}
		next.ServeHTTP(w, r)
	})
}

type settingsBridge struct{ service *security.Service }

func (b settingsBridge) actor(ctx context.Context) (security.Actor, error) {
	value, ok := ctx.Value(settingsSessionKey{}).(settingsSession)
	if !ok || value.credential == "" {
		return security.Actor{}, server.ErrUnauthorized
	}
	actor, err := b.service.Authenticate(ctx, value.credential, security.AuthSession, value.ip)
	return actor, serviceError(err)
}

func (b settingsBridge) Runtime(ctx context.Context) (config.Runtime, error) {
	actor, err := b.actor(ctx)
	if err != nil {
		return config.Runtime{}, err
	}
	value, err := b.service.GetRuntime(ctx, actor)
	return value, serviceError(err)
}

func (b settingsBridge) SaveRuntime(ctx context.Context, value config.Runtime) error {
	actor, err := b.actor(ctx)
	if err != nil {
		return err
	}
	return serviceError(b.service.UpdateRuntime(ctx, actor, value))
}

func (b settingsBridge) GitHub(ctx context.Context) (domain.GitHubConfig, error) {
	actor, err := b.actor(ctx)
	if err != nil {
		return domain.GitHubConfig{}, err
	}
	value := ctx.Value(settingsSessionKey{}).(settingsSession)
	if err := b.service.Authorize(ctx, actor, security.ActionSettingsManage, "", value.ip); err != nil {
		return domain.GitHubConfig{}, serviceError(err)
	}
	// Only this trusted bridge receives secrets; server management redacts every
	// HTTP response and needs the real values to preserve omitted secret fields.
	github, err := b.service.GitHubCredentials(ctx)
	return github, serviceError(err)
}

func (b settingsBridge) SaveGitHub(ctx context.Context, value domain.GitHubConfig) error {
	actor, err := b.actor(ctx)
	if err != nil {
		return err
	}
	return serviceError(b.service.SetGitHub(ctx, actor, value))
}

func serviceError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, security.ErrUnauthorized):
		return server.ErrUnauthorized
	case errors.Is(err, security.ErrForbidden):
		return server.ErrForbidden
	case errors.Is(err, security.ErrInvalid):
		return server.ErrInvalid
	case errors.Is(err, security.ErrConflict):
		return server.ErrConflict
	case errors.Is(err, security.ErrNotFound):
		return server.ErrNotFound
	case errors.Is(err, security.ErrRateLimited):
		return server.ErrRateLimited
	default:
		return errors.New("settings service unavailable")
	}
}

var _ server.SettingsStore = settingsBridge{}
