package githubapp

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"strings"
	"testing"
)

func TestNewAndSignatures(t *testing.T) {
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	pemKey := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
	cfg := Config{AppID: 1, Slug: "usie", PrivateKeyPEM: pemKey, WebhookSecret: "s", ClientID: "c", ClientSecret: "cs"}
	c, err := New(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Environment variables often carry the PEM with literal \n.
	cfg.PrivateKeyPEM = strings.ReplaceAll(pemKey, "\n", `\n`)
	if _, err := New(cfg, nil); err != nil {
		t.Errorf("escaped newlines: %v", err)
	}
	cfg.ClientSecret = ""
	if _, err := New(cfg, nil); err == nil {
		t.Error("incomplete configuration accepted")
	}
	body := []byte(`{"zen":"x"}`)
	m := hmac.New(sha256.New, []byte("s"))
	m.Write(body)
	good := "sha256=" + hex.EncodeToString(m.Sum(nil))
	if !c.VerifySignature(body, good) || c.VerifySignature(body, strings.Replace(good, "sha256=", "sha1=", 1)) ||
		c.VerifySignature([]byte(`{"zen":"y"}`), good) || c.VerifySignature(body, "") {
		t.Error("signature verification")
	}
	if !strings.HasPrefix(c.InstallURL("st"), "https://github.com/apps/usie/installations/new?state=st") {
		t.Error(c.InstallURL("st"))
	}
}
