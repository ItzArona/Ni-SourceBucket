package security

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"sync"
	"testing"

	"ni-sourcebucket/internal/config"
	"ni-sourcebucket/internal/database"
	"ni-sourcebucket/internal/domain"
)

func TestGitHubOmittedModeRotationConcurrentSaveAndRestart(t *testing.T) {
	for _, mode := range []string{"pat", "app"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			path := filepath.Join(t.TempDir(), "vault.db")
			db, err := database.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = db.Close() })
			cfg := &config.Config{SetupToken: "vault-setup-secret-1234567890", MasterKey: bytes.Repeat([]byte{1}, 32), SigningSecret: bytes.Repeat([]byte{2}, 32)}
			s, err := New(db, cfg)
			if err != nil {
				t.Fatal(err)
			}
			admin, session := adminActor(t, s)
			initial := domain.GitHubConfig{AuthMode: mode, Repo: "owner/repo", Branch: "main"}
			rotatedSecret := "ghp_ROTATED_SECRET_NOT_FOR_JSON"
			if mode == "pat" {
				initial.Token = "ghp_INITIAL_SECRET_NOT_FOR_JSON"
			} else {
				initial.AppID, initial.InstallationID = "123", "456"
				initial.PrivateKey = "-----BEGIN PRIVATE KEY-----\nINITIAL_PRIVATE_KEY\n-----END PRIVATE KEY-----"
				rotatedSecret = "-----BEGIN PRIVATE KEY-----\nROTATED_PRIVATE_KEY\n-----END PRIVATE KEY-----"
			}
			if err := s.SetGitHub(ctx, admin, initial); err != nil {
				t.Fatal(err)
			}
			metadata := domain.GitHubConfig{Repo: "owner/updated", Branch: "next", AppID: initial.AppID, InstallationID: initial.InstallationID}
			if err := s.SetGitHub(ctx, admin, metadata); err != nil {
				t.Fatal(err)
			}
			kept, err := s.GitHubCredentials(ctx)
			if err != nil || kept.AuthMode != mode || kept.Token != initial.Token || kept.PrivateKey != initial.PrivateKey {
				t.Fatal("omitted mode/secret erased credentials", err)
			}
			rotation := metadata
			rotation.AuthMode = mode
			if mode == "pat" {
				rotation.Token = rotatedSecret
			} else {
				rotation.PrivateKey = rotatedSecret
			}
			start := make(chan struct{})
			var wg sync.WaitGroup
			for i := 0; i < 12; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					if err := s.SetGitHub(ctx, admin, metadata); err != nil {
						t.Error(err)
					}
				}()
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				if err := s.SetGitHub(ctx, admin, rotation); err != nil {
					t.Error(err)
				}
			}()
			close(start)
			wg.Wait()
			credentials, err := s.GitHubCredentials(ctx)
			if err != nil || mode == "pat" && credentials.Token != rotatedSecret || mode == "app" && credentials.PrivateKey != rotatedSecret {
				t.Fatal("concurrent omitted-secret save lost rotation", err)
			}
			status, err := s.GitHubStatus(ctx, admin)
			if err != nil {
				t.Fatal(err)
			}
			response, err := json.Marshal(status)
			if err != nil || bytes.Contains(response, []byte("\"token\":")) || bytes.Contains(response, []byte("\"private_key\":")) || bytes.Contains(response, []byte(rotatedSecret)) {
				t.Fatal("credential leaked in status JSON", err)
			}
			var ciphertext []byte
			if err := db.DB().QueryRowContext(ctx, "SELECT value FROM settings WHERE key='github'").Scan(&ciphertext); err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(ciphertext, []byte(rotatedSecret)) || bytes.Contains(ciphertext, []byte(initial.Token+initial.PrivateKey)) {
				t.Fatal("vault persisted plaintext")
			}
			if _, err := Open(s.master, ciphertext, []byte("nsb:runtime:v1")); err == nil {
				t.Fatal("vault ciphertext accepted in another domain")
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			db, err = database.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			staleCfg := &config.Config{MasterKey: bytes.Clone(cfg.MasterKey), SigningSecret: bytes.Clone(cfg.SigningSecret), GitHubAuthMode: "pat", GitHubToken: "ghp_STALE_ENVIRONMENT_SECRET"}
			restarted, err := New(db, staleCfg)
			if err != nil {
				t.Fatal(err)
			}
			restored, err := restarted.GitHubCredentials(ctx)
			if err != nil || restored != credentials {
				t.Fatal("restart restored stale environment credentials", err)
			}
			restoredAdmin, err := restarted.Authenticate(ctx, session, AuthSession, "127.0.0.1")
			if err != nil {
				t.Fatal(err)
			}
			if err := restarted.SetGitHub(ctx, restoredAdmin, domain.GitHubConfig{AuthMode: "none"}); err != nil {
				t.Fatal(err)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			db, err = database.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			restarted, err = New(db, staleCfg)
			if err != nil {
				t.Fatal(err)
			}
			cleared, err := restarted.GitHubCredentials(ctx)
			if err != nil || cleared != (domain.GitHubConfig{AuthMode: "none"}) {
				t.Fatal("explicit disconnect was not durable", err)
			}
		})
	}
}

func TestRuntimeCanonicalSnapshotAndConcurrentRestart(t *testing.T) {
	s, db := testService(t)
	admin, session := adminActor(t, s)
	ctx := context.Background()
	input := config.Runtime{PublicURL: "https://bucket.example/", TrustedProxies: []string{"127.0.0.1/32"}, DefaultStorage: "local"}
	if err := s.UpdateRuntime(ctx, admin, input); err != nil {
		t.Fatal(err)
	}
	persisted, err := s.GetRuntime(ctx, admin)
	if err != nil || !reflect.DeepEqual(persisted, s.cfg.Runtime()) {
		t.Fatal("runtime DB and active snapshot disagree after normalization", err)
	}
	for round := 0; round < 12; round++ {
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := 0; i < 24; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				<-start
				value := config.Runtime{PublicURL: fmt.Sprintf("https://bucket-%d-%d.example", round, i), TrustedProxies: []string{"127.0.0.1/32"}, DefaultStorage: "local", CFRequireTunnel: i%2 == 0}
				if err := s.UpdateRuntime(ctx, admin, value); err != nil {
					t.Error(err)
				}
			}(i)
		}
		close(start)
		wg.Wait()
		persisted, err = s.GetRuntime(ctx, admin)
		if err != nil || !reflect.DeepEqual(persisted, s.cfg.Runtime()) {
			t.Fatal("concurrent commits reordered active runtime", err)
		}
	}
	var seq int
	var name, path string
	if err := db.DB().QueryRowContext(ctx, "PRAGMA database_list").Scan(&seq, &name, &path); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := database.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	fresh := &config.Config{MasterKey: bytes.Clone(s.master), SigningSecret: bytes.Clone(s.signing)}
	restarted, err := New(reopened, fresh)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(fresh.Runtime(), persisted) {
		t.Fatal("restart changed latest committed runtime")
	}
	restoredActor, err := restarted.Authenticate(ctx, session, AuthSession, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := restarted.GetRuntime(ctx, restoredActor)
	if err != nil || !reflect.DeepEqual(loaded, persisted) {
		t.Fatal("restart DB snapshot differs", err)
	}
}
