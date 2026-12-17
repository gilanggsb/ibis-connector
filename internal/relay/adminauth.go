package relay

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"math/big"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

// AdminUser is the name of the single admin account.
const AdminUser = "admin"

const (
	adminPassLen  = 20
	adminPassSet  = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789"
	argonTime     = 3
	argonMemoryKB = 64 * 1024
	argonThreads  = 4
	argonKeyLen   = 32
	argonSaltLen  = 16
)

// adminCred is the stored admin credential. Only the argon2id hash is kept.
type adminCred struct {
	Salt       string    `json:"salt"` // base64
	Hash       string    `json:"hash"` // base64 argon2id output
	Time       uint32    `json:"time"`
	MemoryKB   uint32    `json:"memory_kb"`
	Threads    uint8     `json:"threads"`
	MustChange bool      `json:"must_change"`
	Updated    time.Time `json:"updated"`
}

func deriveKey(password string, salt []byte, t, m uint32, p uint8) []byte {
	return argon2.IDKey([]byte(password), salt, t, m, p, argonKeyLen)
}

// newAdminCred hashes password with a fresh random salt.
func newAdminCred(password string, mustChange bool, now time.Time) (*adminCred, error) {
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	key := deriveKey(password, salt, argonTime, argonMemoryKB, argonThreads)
	return &adminCred{
		Salt:       base64.RawStdEncoding.EncodeToString(salt),
		Hash:       base64.RawStdEncoding.EncodeToString(key),
		Time:       argonTime,
		MemoryKB:   argonMemoryKB,
		Threads:    argonThreads,
		MustChange: mustChange,
		Updated:    now,
	}, nil
}

// verify checks password against the stored hash in constant time.
func (c *adminCred) verify(password string) bool {
	salt, err := base64.RawStdEncoding.DecodeString(c.Salt)
	if err != nil {
		return false
	}
	want, err := base64.RawStdEncoding.DecodeString(c.Hash)
	if err != nil || len(want) == 0 {
		return false
	}
	got := deriveKey(password, salt, c.Time, c.MemoryKB, c.Threads)
	return subtle.ConstantTimeCompare(got, want) == 1
}

// randomPassword returns a 20-char password from crypto/rand, without bias.
func randomPassword() (string, error) {
	max := big.NewInt(int64(len(adminPassSet)))
	b := make([]byte, adminPassLen)
	for i := range b {
		n, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", err
		}
		b[i] = adminPassSet[n.Int64()]
	}
	return string(b), nil
}

// EnsureAdmin creates the admin credential when the store has none. It returns
// the one-time password only when it created one; the caller must log it once.
// The plain password is never stored.
func (p *PairStore) EnsureAdmin() (password string, created bool, err error) {
	err = p.update(func(f *storeFile) error {
		if f.Admin != nil {
			return nil
		}
		pw, err := randomPassword()
		if err != nil {
			return err
		}
		c, err := newAdminCred(pw, true, p.now())
		if err != nil {
			return err
		}
		f.Admin = c
		password, created = pw, true
		return nil
	})
	if err != nil {
		return "", false, err
	}
	return password, created, nil
}

// ResetAdminPassword sets a new one-time password and marks must_change.
func (p *PairStore) ResetAdminPassword() (string, error) {
	pw, err := randomPassword()
	if err != nil {
		return "", err
	}
	c, err := newAdminCred(pw, true, p.now())
	if err != nil {
		return "", err
	}
	if err := p.update(func(f *storeFile) error {
		f.Admin = c
		return nil
	}); err != nil {
		return "", err
	}
	return pw, nil
}

// VerifyAdmin checks the admin login. mustChange is valid only when ok is true.
func (p *PairStore) VerifyAdmin(user, password string) (ok, mustChange bool, err error) {
	f, err := p.load()
	if err != nil {
		return false, false, err
	}
	if f.Admin == nil {
		return false, false, errors.New("no admin credential")
	}
	// Always run the hash so a wrong user takes as long as a wrong password.
	passOK := f.Admin.verify(password)
	userOK := subtle.ConstantTimeCompare([]byte(user), []byte(AdminUser)) == 1
	if !passOK || !userOK {
		return false, false, nil
	}
	return true, f.Admin.MustChange, nil
}

// MinAdminPassword is the minimum length (in characters) of a new password.
const MinAdminPassword = 12

var (
	// ErrBadPassword means the current password is wrong.
	ErrBadPassword = errors.New("current password is wrong")
	// ErrWeakPassword means the new password is shorter than MinAdminPassword.
	ErrWeakPassword = errors.New("new password must be at least 12 characters")
	// ErrSamePassword means the new password equals the current one.
	ErrSamePassword = errors.New("new password must differ from the current one")
)

// SetAdminPassword checks the current password, then stores newPassword with
// must_change=false.
func (p *PairStore) SetAdminPassword(current, newPassword string) error {
	return p.update(func(f *storeFile) error {
		if f.Admin == nil {
			return errors.New("no admin credential")
		}
		if !f.Admin.verify(current) {
			return ErrBadPassword
		}
		if utf8.RuneCountInString(newPassword) < MinAdminPassword {
			return ErrWeakPassword
		}
		if subtle.ConstantTimeCompare([]byte(current), []byte(newPassword)) == 1 {
			return ErrSamePassword
		}
		c, err := newAdminCred(newPassword, false, p.now())
		if err != nil {
			return err
		}
		f.Admin = c
		return nil
	})
}
