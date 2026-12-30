package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/varrovox/varrovox/server/internal/auth"
	"github.com/varrovox/varrovox/server/internal/config"
	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/model"
)

func TestBootstrapInitialLocalAdmin(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "varrovox.db")
	pwFile := filepath.Join(dir, "admin.pw")
	if err := os.WriteFile(pwFile, []byte("initial-secret-pw\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	database, err := db.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	// Seed legacy default progress to verify migration on first-boot seeding.
	if err := database.UpsertProgress(db.ProgressRow{
		UserID:      model.DefaultUserID,
		BookSlug:    "demo",
		ChapterFile: "01.md",
		PositionMS:  5000,
	}); err != nil {
		t.Fatal(err)
	}

	cfg := config.Config{
		AuthMode:                 "local",
		InitialAdminUser:         "owner",
		InitialAdminPasswordFile: pwFile,
		InitialAdminName:         "Home Owner",
	}
	if err := bootstrapInitialLocalAdmin(cfg, database); err != nil {
		t.Fatalf("bootstrapInitialLocalAdmin: %v", err)
	}

	u, err := database.GetUser("owner")
	if err != nil || u == nil || u.Role != "admin" || !u.HasPassword || u.DisplayName != "Home Owner" {
		t.Fatalf("unexpected seeded admin: %+v err=%v", u, err)
	}
	if ok, err := auth.VerifyPassword("initial-secret-pw", u.PasswordHash); err != nil || !ok {
		t.Fatalf("seeded password verification failed: ok=%v err=%v", ok, err)
	}
	if prog, err := database.GetProgress("owner", "demo"); err != nil || prog == nil || prog.PositionMS != 5000 {
		t.Fatalf("expected default progress migrated to owner, got %+v err=%v", prog, err)
	}

	// Removing the one-time secret file must NOT crash restarts once accounts exist.
	if err := os.Remove(pwFile); err != nil {
		t.Fatal(err)
	}
	if err := bootstrapInitialLocalAdmin(cfg, database); err != nil {
		t.Fatalf("second bootstrap after deleting password file should skip cleanly, got: %v", err)
	}
}

func TestRunAccountCLIResetPasswordAndCreateAdmin(t *testing.T) {
	dir := t.TempDir()
	missingDB := filepath.Join(dir, "missing", "varrovox.db")

	// --reset-password on a missing DB must fail without creating a stray file.
	var out, errBuf bytes.Buffer
	if code := runAccountCLIWithIO(missingDB, "alice", "", strings.NewReader("new-password-123\n"), &out, &errBuf); code == 0 {
		t.Fatalf("expected non-zero exit for missing DB")
	}
	if _, err := os.Stat(missingDB); !os.IsNotExist(err) {
		t.Fatalf("missing DB file should not have been created by --reset-password")
	}

	dbPath := filepath.Join(dir, "varrovox.db")
	// --create-admin creates a brand-new admin account.
	out.Reset()
	errBuf.Reset()
	if code := runAccountCLIWithIO(dbPath, "", "alice", strings.NewReader("first-admin-pass\n"), &out, &errBuf); code != 0 {
		t.Fatalf("--create-admin exit %d: %s", code, errBuf.String())
	}

	database, err := db.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := database.CreateSession("alice", "test-agent", db.DefaultSessionTTL); err != nil {
		t.Fatal(err)
	}
	sessRow, rawSess, err := database.CreateSession("alice", "test-agent-2", db.DefaultSessionTTL)
	if err != nil {
		t.Fatal(err)
	}
	// Add a reader without a password to test --create-admin promotion as well.
	if err := database.UpsertUser(db.UserRow{ID: "bob", DisplayName: "Bob", Role: "reader", AllowedTags: []string{"kids"}}); err != nil {
		t.Fatal(err)
	}
	database.Close()

	// --reset-password updates alice's password and revokes existing sessions.
	out.Reset()
	errBuf.Reset()
	if code := runAccountCLIWithIO(dbPath, "alice", "", strings.NewReader("rotated-admin-pass\n"), &out, &errBuf); code != 0 {
		t.Fatalf("--reset-password exit %d: %s", code, errBuf.String())
	}

	// --create-admin on existing reader bob promotes to admin and sets password.
	out.Reset()
	errBuf.Reset()
	if code := runAccountCLIWithIO(dbPath, "", "bob", strings.NewReader("bob-admin-pass\n"), &out, &errBuf); code != 0 {
		t.Fatalf("--create-admin promote exit %d: %s", code, errBuf.String())
	}

	database, err = db.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	alice, err := database.GetUser("alice")
	if err != nil || alice == nil {
		t.Fatalf("get alice: %v", err)
	}
	if ok, _ := auth.VerifyPassword("rotated-admin-pass", alice.PasswordHash); !ok {
		t.Fatal("alice new password did not verify")
	}
	if active, _ := database.IsSessionActive(sessRow.ID); active {
		t.Fatal("expected alice's old session to be revoked on --reset-password")
	}
	if s, _, _ := database.LookupActiveSession(rawSess); s != nil {
		t.Fatal("expected raw session token revoked")
	}

	bob, err := database.GetUser("bob")
	if err != nil || bob == nil || bob.Role != "admin" || len(bob.AllowedTags) != 0 {
		t.Fatalf("expected bob promoted to unrestricted admin, got %+v err=%v", bob, err)
	}
	if ok, _ := auth.VerifyPassword("bob-admin-pass", bob.PasswordHash); !ok {
		t.Fatal("bob new password did not verify")
	}

	// Existing external/SSO user IDs (e.g. apostrophe or OAuth sub) must still work with --reset-password / --create-admin.
	extID := "google-oauth2|12345"
	if err := database.UpsertUser(db.UserRow{ID: extID, DisplayName: "OAuth User", Role: "reader"}); err != nil {
		t.Fatal(err)
	}
	database.Close()

	out.Reset()
	errBuf.Reset()
	if code := runAccountCLIWithIO(dbPath, extID, "", strings.NewReader("oauth-reset-pass\n"), &out, &errBuf); code != 0 {
		t.Fatalf("--reset-password on external SSO user exit %d: %s", code, errBuf.String())
	}
	out.Reset()
	errBuf.Reset()
	if code := runAccountCLIWithIO(dbPath, "", extID, strings.NewReader("oauth-admin-pass\n"), &out, &errBuf); code != 0 {
		t.Fatalf("--create-admin promote external SSO user exit %d: %s", code, errBuf.String())
	}

	database, err = db.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	extUser, err := database.GetUser(extID)
	if err != nil || extUser == nil || extUser.Role != "admin" {
		t.Fatalf("expected external user promoted to admin, got %+v err=%v", extUser, err)
	}
	if ok, _ := auth.VerifyPassword("oauth-admin-pass", extUser.PasswordHash); !ok {
		t.Fatal("external user admin password did not verify")
	}
}
