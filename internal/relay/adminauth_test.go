package relay

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newAdminStore(t *testing.T) *PairStore {
	t.Helper()
	return NewPairStore(filepath.Join(t.TempDir(), "store.json"))
}

func TestAdminCredHashVerify(t *testing.T) {
	c, err := newAdminCred("correct horse battery", false, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if !c.verify("correct horse battery") {
		t.Fatal("right password rejected")
	}
	if c.verify("wrong") || c.verify("") {
		t.Fatal("wrong password accepted")
	}
	c2, _ := newAdminCred("correct horse battery", false, time.Now())
	if c.Salt == c2.Salt || c.Hash == c2.Hash {
		t.Fatal("salt must be random per hash")
	}
}

func TestRandomPassword(t *testing.T) {
	a, err := randomPassword()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := randomPassword()
	if len(a) != 20 || a == b {
		t.Fatalf("bad passwords %q %q", a, b)
	}
}

func TestEnsureAdminOnce(t *testing.T) {
	s := newAdminStore(t)
	pw, created, err := s.EnsureAdmin()
	if err != nil || !created || len(pw) != 20 {
		t.Fatalf("first: %q %v %v", pw, created, err)
	}
	ok, must, err := s.VerifyAdmin("admin", pw)
	if err != nil || !ok || !must {
		t.Fatalf("verify: ok=%v must=%v err=%v", ok, must, err)
	}
	if ok, _, _ := s.VerifyAdmin("root", pw); ok {
		t.Fatal("wrong user accepted")
	}
	if ok, _, _ := s.VerifyAdmin("admin", "nope"); ok {
		t.Fatal("wrong password accepted")
	}

	pw2, created, err := s.EnsureAdmin()
	if err != nil || created || pw2 != "" {
		t.Fatalf("second start must not create: %q %v %v", pw2, created, err)
	}
	if ok, _, _ := s.VerifyAdmin("admin", pw); !ok {
		t.Fatal("original password lost after second start")
	}

	raw, _ := os.ReadFile(s.path)
	if strings.Contains(string(raw), pw) {
		t.Fatal("plain password found in the store file")
	}
}

func TestResetAdminPassword(t *testing.T) {
	s := newAdminStore(t)
	old, _, _ := s.EnsureAdmin()
	// Clear must_change to prove reset sets it again.
	if err := s.update(func(f *storeFile) error { f.Admin.MustChange = false; return nil }); err != nil {
		t.Fatal(err)
	}
	pw, err := s.ResetAdminPassword()
	if err != nil || len(pw) != 20 || pw == old {
		t.Fatalf("reset: %q %v", pw, err)
	}
	if ok, _, _ := s.VerifyAdmin("admin", old); ok {
		t.Fatal("old password still valid")
	}
	ok, must, _ := s.VerifyAdmin("admin", pw)
	if !ok || !must {
		t.Fatalf("new password: ok=%v must=%v", ok, must)
	}
}
