package grpc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"zoikonex/identity-tenancy/internal/delivery/grpc/pb"
)

func TestNewAPIKeyIsRandomAndHashedForTheSchema(t *testing.T) {
	plain, prefix, hash, err := newAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	if len(prefix) > 8 || !strings.HasPrefix(plain, prefix+".") {
		t.Fatalf("prefix %q must fit VARCHAR(8) and start the key %q", prefix, plain)
	}
	sum := sha256.Sum256([]byte(plain))
	if hash != hex.EncodeToString(sum[:]) || len(hash) != 64 {
		t.Fatalf("hash must be SHA-256 hex of the key (VARCHAR(64)), got %q", hash)
	}
	if strings.Contains(hash, plain) || len(plain) < 40 {
		t.Fatalf("key too short or stored in clear: %q", plain)
	}
	plain2, _, _, _ := newAPIKey()
	if plain2 == plain {
		t.Fatal("two keys are identical")
	}
}

func TestNewClientSecretVerifiesWithBcrypt(t *testing.T) {
	plain, hash, err := newClientSecret()
	if err != nil {
		t.Fatal(err)
	}
	// The token endpoint checks client secrets exactly like this.
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(plain)) != nil {
		t.Fatal("the stored hash does not verify the returned secret")
	}
	for _, constant := range []string{"plaintext-secret", "new-secret", "secret-hash"} {
		if plain == constant || hash == constant {
			t.Fatalf("constant credential %q returned", constant)
		}
	}
}

// fakeCredentials records what SetPassword stores.
type fakeCredentials struct {
	storedHash string
	updated    string
}

func (f *fakeCredentials) BindCredential(context.Context, string, string, string, string) error {
	return nil
}
func (f *fakeCredentials) VerifyPassword(_ context.Context, _, password string, verifyFn func(string, string) bool) (bool, error) {
	return verifyFn(f.storedHash, password), nil
}
func (f *fakeCredentials) UpdatePassword(_ context.Context, _, newHash string) error {
	f.updated = newHash
	return nil
}
func (f *fakeCredentials) CheckReuse(context.Context, string, string) error { return nil }
func (f *fakeCredentials) EndSessions(context.Context, string) error { return nil }
func (f *fakeCredentials) SessionValid(context.Context, string, time.Time) (bool, error) {
	return true, nil
}
func (f *fakeCredentials) AddWebAuthn(context.Context, string, string, string, string) error {
	return nil
}

func TestSetPasswordUsesBcryptAndStoresAHash(t *testing.T) {
	old, _ := bcrypt.GenerateFromPassword([]byte("old-password-123"), bcrypt.MinCost)
	creds := &fakeCredentials{storedHash: string(old)}
	srv := NewCredentialServer(creds)

	// The stored value is a hash; the old code compared it to the raw password
	// and so refused every real user.
	resp, err := srv.SetPassword(context.Background(), &pb.SetPasswordRequest{
		UserId: "u", OldPassword: "old-password-123", NewPassword: "new-password-456",
	})
	if err != nil || !resp.Success {
		t.Fatalf("correct old password refused: %v, %v", resp, err)
	}
	if creds.updated == "new-password-456" {
		t.Fatal("new password stored in clear")
	}
	if bcrypt.CompareHashAndPassword([]byte(creds.updated), []byte("new-password-456")) != nil {
		t.Fatal("stored value is not a bcrypt hash of the new password")
	}

	// Wrong old password: refused, nothing stored.
	creds.updated = ""
	resp, err = srv.SetPassword(context.Background(), &pb.SetPasswordRequest{
		UserId: "u", OldPassword: "wrong", NewPassword: "another-password-1",
	})
	if err != nil || resp.Success || creds.updated != "" {
		t.Fatalf("wrong old password accepted: %v, %v, stored %q", resp, err, creds.updated)
	}

	// Too short: refused before anything is checked or stored.
	if _, err := srv.SetPassword(context.Background(), &pb.SetPasswordRequest{
		UserId: "u", OldPassword: "old-password-123", NewPassword: "short",
	}); err == nil {
		t.Fatal("short password accepted")
	}
}
