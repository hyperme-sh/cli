package config

import (
	"bytes"
	"os"
	"runtime"
	"testing"
	"time"
)

func TestOperatorSessionIsPrivateAndScoped(t *testing.T) {
	cfg := Config{APIBase: "https://plane.invalid", TenantID: "tenant-a", Dir: t.TempDir()}
	if err := cfg.WriteOperatorSession("operator-secret", time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(CredentialsPath(cfg.Dir), []byte("org key stays"), 0o600); err != nil {
		t.Fatal(err)
	}
	token, err := cfg.OperatorSession()
	if err != nil || token != "operator-secret" {
		t.Fatal("operator session did not round trip")
	}
	other := cfg
	other.TenantID = "tenant-b"
	if _, err := other.OperatorSession(); err == nil {
		t.Fatal("operator session crossed a tenant boundary")
	}
	other = cfg
	other.APIBase = "https://other-plane.invalid"
	if _, err := other.OperatorSession(); err == nil {
		t.Fatal("operator session crossed a Plane origin")
	}
	if runtime.GOOS == "windows" {
		if body, err := os.ReadFile(cfg.operatorPath()); err != nil || bytes.Contains(body, []byte("operator-secret")) {
			t.Fatal("Windows operator session was stored without encryption")
		}
	} else {
		if err := os.Chmod(cfg.operatorPath(), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := cfg.OperatorSession(); err == nil {
			t.Fatal("read a publicly accessible session file")
		}
	}
	if err := cfg.WriteOperatorSession("operator-secret", time.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.OperatorSession(); err == nil {
		t.Fatal("loaded an expired operator session")
	}
	if body, err := os.ReadFile(CredentialsPath(cfg.Dir)); err != nil || string(body) != "org key stays" {
		t.Fatal("operator sign-in changed the existing org login")
	}
}
