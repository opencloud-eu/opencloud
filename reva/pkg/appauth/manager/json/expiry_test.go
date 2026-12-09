// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package json

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"bou.ke/monkey"
	apppb "github.com/cs3org/go-cs3apis/cs3/auth/applications/v1beta1"
	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	typespb "github.com/cs3org/go-cs3apis/cs3/types/v1beta1"
	ctxpkg "github.com/opencloud-eu/reva/v3/pkg/ctx"
	"github.com/opencloud-eu/reva/v3/pkg/errtypes"
	"golang.org/x/crypto/bcrypt"
)

// appPasswordForTest returns an app password of user for the plain text
// password, stored as its hash, expiring at expiration.
func appPasswordForTest(t *testing.T, user *userpb.UserId, password string, expiration *typespb.Timestamp) (string, *apppb.AppPassword) {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	return string(hash), &apppb.AppPassword{
		Password:   string(hash),
		Label:      password,
		User:       user,
		Expiration: expiration,
		Ctime:      &typespb.Timestamp{Seconds: 1},
		Utime:      &typespb.Timestamp{Seconds: 1},
	}
}

// stateFileForTest writes state to a new file and returns its path.
func stateFileForTest(t *testing.T, state map[string]map[string]*apppb.AppPassword) string {
	t.Helper()
	data, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "appauth.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func readStateFileForTest(t *testing.T, path string) map[string]map[string]*apppb.AppPassword {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	state := map[string]map[string]*apppb.AppPassword{}
	if err := json.Unmarshal(data, &state); err != nil {
		t.Fatal(err)
	}
	return state
}

func newManagerForTest(t *testing.T, path string) *jsonManager {
	t.Helper()
	mgr, err := New(map[string]interface{}{"file": path, "password_hash_cost": bcrypt.MinCost})
	if err != nil {
		t.Fatal(err)
	}
	return mgr.(*jsonManager)
}

func TestExpiredAppPasswordsAreRemovedOnLoad(t *testing.T) {
	alice := &userpb.UserId{OpaqueId: "alice", Idp: "test"}
	bob := &userpb.UserId{OpaqueId: "bob", Idp: "test"}
	nowSec := uint64(time.Now().Unix())

	aliceExpired, aliceExpiredPw := appPasswordForTest(t, alice, "alice-expired", &typespb.Timestamp{Seconds: nowSec - 3600})
	aliceValid, aliceValidPw := appPasswordForTest(t, alice, "alice-valid", &typespb.Timestamp{Seconds: nowSec + 3600})
	aliceNoExpiry, aliceNoExpiryPw := appPasswordForTest(t, alice, "alice-no-expiry", nil)
	aliceZero, aliceZeroPw := appPasswordForTest(t, alice, "alice-zero", &typespb.Timestamp{Seconds: 0})
	bobExpired, bobExpiredPw := appPasswordForTest(t, bob, "bob-expired", &typespb.Timestamp{Seconds: nowSec - 3600})

	path := stateFileForTest(t, map[string]map[string]*apppb.AppPassword{
		alice.String(): {aliceExpired: aliceExpiredPw, aliceValid: aliceValidPw, aliceNoExpiry: aliceNoExpiryPw, aliceZero: aliceZeroPw},
		bob.String():   {bobExpired: bobExpiredPw},
	})

	mgr := newManagerForTest(t, path)

	for _, state := range []map[string]map[string]*apppb.AppPassword{mgr.passwords, readStateFileForTest(t, path)} {
		if _, ok := state[bob.String()]; ok {
			t.Error("a user with only expired app passwords is still there")
		}
		if len(state[alice.String()]) != 3 {
			t.Errorf("expected the 3 app passwords of alice that haven't expired, got %v", state[alice.String()])
		}
		if _, ok := state[alice.String()][aliceExpired]; ok {
			t.Error("the expired app password of alice is still there")
		}
	}
}

func TestLoadingWithoutExpiredAppPasswordsLeavesTheFileAlone(t *testing.T) {
	alice := &userpb.UserId{OpaqueId: "alice", Idp: "test"}
	hash, pw := appPasswordForTest(t, alice, "alice-valid", nil)
	path := stateFileForTest(t, map[string]map[string]*apppb.AppPassword{alice.String(): {hash: pw}})
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, past, past); err != nil {
		t.Fatal(err)
	}

	newManagerForTest(t, path)

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(past) {
		t.Error("the file was written although no app password had expired")
	}
}

func TestLoadingFailsWhenExpiredAppPasswordsCantBeRemoved(t *testing.T) {
	alice := &userpb.UserId{OpaqueId: "alice", Idp: "test"}
	hash, pw := appPasswordForTest(t, alice, "alice-expired", &typespb.Timestamp{Seconds: uint64(time.Now().Add(-time.Hour).Unix())})
	path := stateFileForTest(t, map[string]map[string]*apppb.AppPassword{alice.String(): {hash: pw}})
	if err := os.Chmod(path, 0400); err != nil {
		t.Fatal(err)
	}
	if f, err := os.OpenFile(path, os.O_WRONLY, 0); err == nil {
		f.Close()
		t.Skip("the file can be written despite its permissions, e.g. when running as root")
	}

	if _, err := New(map[string]interface{}{"file": path}); err == nil {
		t.Error("expected an error when the expired app passwords can't be removed from the file")
	}
}

func TestGetAppPasswordDoesNotCompareExpiredAppPasswords(t *testing.T) {
	alice := &userpb.UserId{OpaqueId: "alice", Idp: "test"}
	nowSec := uint64(time.Now().Unix())
	expired, expiredPw := appPasswordForTest(t, alice, "expired", &typespb.Timestamp{Seconds: nowSec - 3600})
	valid, validPw := appPasswordForTest(t, alice, "valid", &typespb.Timestamp{Seconds: nowSec + 3600})

	// Expired app passwords are removed on load, so add them afterwards: they
	// expire while the manager is running.
	mgr := newManagerForTest(t, stateFileForTest(t, map[string]map[string]*apppb.AppPassword{}))
	mgr.passwords[alice.String()] = map[string]*apppb.AppPassword{expired: expiredPw, valid: validPw}

	compared := map[string]int{}
	compare := monkey.Patch(bcrypt.CompareHashAndPassword, func(hash, password []byte) error {
		compared[string(hash)]++
		if string(password) == validPw.Label && string(hash) == valid {
			return nil
		}
		if string(password) == expiredPw.Label && string(hash) == expired {
			return nil
		}
		return bcrypt.ErrMismatchedHashAndPassword
	})
	defer compare.Unpatch()

	if _, err := mgr.GetAppPassword(context.Background(), alice, "expired"); err == nil {
		t.Error("an expired app password was accepted")
	} else if _, ok := err.(errtypes.IsNotFound); !ok {
		t.Errorf("expected a not found error, got %v", err)
	}
	pw, err := mgr.GetAppPassword(context.Background(), alice, "valid")
	if err != nil {
		t.Fatalf("the valid app password was refused: %v", err)
	}
	if pw.GetLabel() != "valid" {
		t.Errorf("expected the valid app password, got %v", pw)
	}
	if compared[expired] != 0 {
		t.Errorf("the expired app password was compared %d times", compared[expired])
	}
}

func TestListAppPasswordsLeavesOutExpiredAppPasswords(t *testing.T) {
	alice := &userpb.User{Id: &userpb.UserId{OpaqueId: "alice", Idp: "test"}}
	ctx := ctxpkg.ContextSetUser(context.Background(), alice)
	nowSec := uint64(time.Now().Unix())
	expired, expiredPw := appPasswordForTest(t, alice.GetId(), "expired", &typespb.Timestamp{Seconds: nowSec - 3600})
	valid, validPw := appPasswordForTest(t, alice.GetId(), "valid", &typespb.Timestamp{Seconds: nowSec + 3600})

	// Expired app passwords are removed on load, so add them afterwards: they
	// expire while the manager is running.
	mgr := newManagerForTest(t, stateFileForTest(t, map[string]map[string]*apppb.AppPassword{}))
	mgr.passwords[alice.GetId().String()] = map[string]*apppb.AppPassword{expired: expiredPw, valid: validPw}

	pws, err := mgr.ListAppPasswords(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(pws) != 1 || pws[0].GetLabel() != "valid" {
		t.Errorf("expected only the valid app password, got %v", pws)
	}
}

func TestGenerateAppPasswordRefusesAnExpirationInThePast(t *testing.T) {
	alice := &userpb.User{Id: &userpb.UserId{OpaqueId: "alice", Idp: "test"}}
	ctx := ctxpkg.ContextSetUser(context.Background(), alice)
	mgr := newManagerForTest(t, stateFileForTest(t, map[string]map[string]*apppb.AppPassword{}))

	past := &typespb.Timestamp{Seconds: uint64(time.Now().Add(-time.Minute).Unix())}
	if _, err := mgr.GenerateAppPassword(ctx, nil, "label", past); err == nil {
		t.Fatal("an app password that has already expired was created")
	} else if _, ok := err.(errtypes.IsBadRequest); !ok {
		t.Errorf("expected a bad request error, got %v", err)
	}
	if len(mgr.passwords) != 0 {
		t.Errorf("expected no app passwords, got %v", mgr.passwords)
	}
}

func TestGenerateAppPasswordRemovesTheExpiredAppPasswordsOfTheUser(t *testing.T) {
	alice := &userpb.User{Id: &userpb.UserId{OpaqueId: "alice", Idp: "test"}}
	bob := &userpb.UserId{OpaqueId: "bob", Idp: "test"}
	ctx := ctxpkg.ContextSetUser(context.Background(), alice)
	nowSec := uint64(time.Now().Unix())
	aliceExpired, aliceExpiredPw := appPasswordForTest(t, alice.GetId(), "alice-expired", &typespb.Timestamp{Seconds: nowSec - 3600})
	bobExpired, bobExpiredPw := appPasswordForTest(t, bob, "bob-expired", &typespb.Timestamp{Seconds: nowSec - 3600})

	path := stateFileForTest(t, map[string]map[string]*apppb.AppPassword{})
	mgr := newManagerForTest(t, path)
	mgr.passwords[alice.GetId().String()] = map[string]*apppb.AppPassword{aliceExpired: aliceExpiredPw}
	mgr.passwords[bob.String()] = map[string]*apppb.AppPassword{bobExpired: bobExpiredPw}

	if _, err := mgr.GenerateAppPassword(ctx, nil, "new", &typespb.Timestamp{Seconds: nowSec + 3600}); err != nil {
		t.Fatal(err)
	}

	state := readStateFileForTest(t, path)
	if _, ok := state[alice.GetId().String()][aliceExpired]; ok {
		t.Error("the expired app password of the user is still there")
	}
	if len(state[alice.GetId().String()]) != 1 {
		t.Errorf("expected only the new app password, got %v", state[alice.GetId().String()])
	}
	// Only the app passwords of the user are cleaned up here, the others on the
	// next start.
	if _, ok := state[bob.String()][bobExpired]; !ok {
		t.Error("an expired app password of another user was removed")
	}
}
