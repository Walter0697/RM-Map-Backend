package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"mapmarker/backend/config"
)

func TestSecretResolverPrefersInfisicalValue(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/auth/universal-auth/login":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"accessToken":"access-token"}`))
		case r.URL.Path == "/api/v3/secrets/raw":
			if r.Header.Get("Authorization") != "Bearer access-token" {
				t.Fatalf("expected bearer token, got %q", r.Header.Get("Authorization"))
			}
			if got := r.URL.Query().Get("workspaceId"); got != "project" {
				t.Fatalf("expected Infisical project ID, got %q", got)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"secrets":[{"secretKey":"APIFY_TOKEN","secretValue":"infisical-token"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	resolver := NewSecretResolver(config.InfisicalSetting{
		Enable:        true,
		SiteURL:       server.URL,
		ProjectID:     "project",
		Environment:   "dev",
		SecretPath:    "/roroadmap",
		ClientID:      "client",
		ClientSecret:  "client-secret",
		ApifyToken:    "toml-token",
		ApifyTokenEnv: "APIFY_TEST_TOKEN",
	}, http.DefaultClient)

	t.Setenv("APIFY_TEST_TOKEN", "environment-token")
	value, err := resolver.Resolve(context.Background(), "APIFY_TOKEN")
	if err != nil {
		t.Fatalf("Resolve returned error: %v", err)
	}
	if value != "infisical-token" {
		t.Fatalf("expected Infisical value, got %q", value)
	}
}

func TestSecretResolverFallsBackToEnvironmentThenToml(t *testing.T) {
	t.Run("environment", func(t *testing.T) {
		t.Setenv("APIFY_TEST_TOKEN", "environment-token")
		resolver := NewSecretResolver(config.InfisicalSetting{
			ApifyToken:    "toml-token",
			ApifyTokenEnv: "APIFY_TEST_TOKEN",
		}, http.DefaultClient)
		value, err := resolver.Resolve(context.Background(), "APIFY_TOKEN")
		if err != nil || value != "environment-token" {
			t.Fatalf("expected environment fallback, got %q, %v", value, err)
		}
	})

	t.Run("toml", func(t *testing.T) {
		resolver := NewSecretResolver(config.InfisicalSetting{ApifyToken: "toml-token"}, http.DefaultClient)
		value, err := resolver.Resolve(context.Background(), "APIFY_TOKEN")
		if err != nil || value != "toml-token" {
			t.Fatalf("expected TOML fallback, got %q, %v", value, err)
		}
	})

	t.Run("google maps environment and toml fallback", func(t *testing.T) {
		t.Setenv("GOOGLE_MAPS_TEST_KEY", "environment-key")
		resolver := NewSecretResolver(config.InfisicalSetting{
			GoogleMapsAPIKey:    "toml-key",
			GoogleMapsAPIKeyEnv: "GOOGLE_MAPS_TEST_KEY",
		}, http.DefaultClient)
		value, err := resolver.Resolve(context.Background(), "GOOGLE_MAPS_API_KEY")
		if err != nil || value != "environment-key" {
			t.Fatalf("expected Google Maps environment fallback, got %q, %v", value, err)
		}

		resolver = NewSecretResolver(config.InfisicalSetting{GoogleMapsAPIKey: "toml-key"}, http.DefaultClient)
		value, err = resolver.Resolve(context.Background(), "GOOGLE_MAPS_API_KEY")
		if err != nil || value != "toml-key" {
			t.Fatalf("expected Google Maps TOML fallback, got %q, %v", value, err)
		}
	})

	t.Run("Phoenix and MinIO environment and toml fallback", func(t *testing.T) {
		t.Setenv("PHOENIX_TEST_KEY", "phoenix-environment-key")
		t.Setenv("MINIO_TEST_ACCESS", "minio-environment-access")
		t.Setenv("MINIO_TEST_SECRET", "minio-environment-secret")
		resolver := NewSecretResolver(config.InfisicalSetting{
			PhoenixAPIKey:     "phoenix-toml-key",
			PhoenixAPIKeyEnv:  "PHOENIX_TEST_KEY",
			MinIOAccessKey:    "minio-toml-access",
			MinIOAccessKeyEnv: "MINIO_TEST_ACCESS",
			MinIOSecretKey:    "minio-toml-secret",
			MinIOSecretKeyEnv: "MINIO_TEST_SECRET",
		}, http.DefaultClient)
		value, err := resolver.Resolve(context.Background(), "PHOENIX_API_KEY")
		if err != nil || value != "phoenix-environment-key" {
			t.Fatalf("expected Phoenix environment fallback, got %q, %v", value, err)
		}
		value, err = resolver.Resolve(context.Background(), "MINIO_ACCESS_KEY")
		if err != nil || value != "minio-environment-access" {
			t.Fatalf("expected MinIO access environment fallback, got %q, %v", value, err)
		}
		value, err = resolver.Resolve(context.Background(), "MINIO_SECRET_KEY")
		if err != nil || value != "minio-environment-secret" {
			t.Fatalf("expected MinIO secret environment fallback, got %q, %v", value, err)
		}
	})
}

func TestSecretResolverRedactsProviderFailure(t *testing.T) {
	secret := "do-not-leak"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "provider failed", http.StatusBadGateway)
	}))
	defer server.Close()

	resolver := NewSecretResolver(config.InfisicalSetting{
		Enable:       true,
		SiteURL:      server.URL,
		ClientID:     "client",
		ClientSecret: secret,
	}, http.DefaultClient)
	_, err := resolver.Resolve(context.Background(), "APIFY_TOKEN")
	if err == nil {
		t.Fatalf("expected provider error")
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("error exposed secret: %v", err)
	}
}

func TestSecretResolverRequiresValue(t *testing.T) {
	resolver := NewSecretResolver(config.InfisicalSetting{}, http.DefaultClient)
	_, err := resolver.Resolve(context.Background(), "APIFY_TOKEN")
	if err == nil || !strings.Contains(err.Error(), "APIFY_TOKEN") {
		t.Fatalf("expected missing secret error, got %v", err)
	}
}

func TestInfisicalOAuthSnapshotRefreshRemovesOldValues(t *testing.T) {
	const key = "MCP_OAUTH_CONFIDENTIAL_REDIRECT_URIS"
	const first = "https://client.example/first"
	const both = "https://client.example/first,https://client.example/second"
	var version atomic.Int32
	var reads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/auth/universal-auth/login":
			_, _ = w.Write([]byte(`{"accessToken":"test-token","expiresIn":3600}`))
		case "/api/v3/secrets/raw":
			reads.Add(1)
			switch version.Load() {
			case 0:
				_, _ = w.Write([]byte(`{"secrets":[{"secretKey":"` + key + `","secretValue":"` + first + `"}]}`))
			case 1:
				_, _ = w.Write([]byte(`{"secrets":[{"secretKey":"` + key + `","secretValue":"` + both + `"}]}`))
			default:
				_, _ = w.Write([]byte(`{"secrets":[]}`))
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	resolver := newInfisicalSecretResolver(config.InfisicalSetting{
		Enable: true, SiteURL: server.URL, ProjectID: "project",
		Environment: "test", SecretPath: "/", ClientID: "client", ClientSecret: "test-only",
	}, server.Client(), time.Minute)
	ctx := context.Background()
	assertValue := func(expected string, expectedReads int32) {
		t.Helper()
		v, err := resolver.Resolve(ctx, key)
		if v != expected || (err != nil) != (expected == "") || reads.Load() != expectedReads {
			t.Fatalf("value=%q error=%v reads=%d; wanted %q with %d reads", v, err, reads.Load(), expected, expectedReads)
		}
	}
	assertValue(first, 1)
	version.Store(1)
	assertValue(first, 1)
	resolver.snapshotUntil = time.Time{}
	assertValue(both, 2)
	version.Store(2)
	resolver.snapshotUntil = time.Time{}
	assertValue("", 3)
	assertValue("", 3) // Missing values share the refreshed snapshot.
}
