package relay

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"os"
	"sync"
	"time"
)

const (
	// CodeTTL is how long a pairing code stays valid.
	CodeTTL = 10 * time.Minute
	// MaxWrongPerMinute is the number of wrong tries allowed per minute.
	MaxWrongPerMinute = 5
)

var (
	ErrInvalidCode = errors.New("invalid or expired pairing code")
	ErrRateLimited = errors.New("too many wrong attempts, try again later")
)

type codeEntry struct {
	Hash    string    `json:"hash"`
	Expires time.Time `json:"expires"`
}

// Device is one paired device. Only hashes of its tokens are stored.
type Device struct {
	ID              string    `json:"id"`
	User            string    `json:"user"`
	Device          string    `json:"device"`
	DeviceTokenHash string    `json:"device_token_hash"`
	MiraTokenHash   string    `json:"mira_token_hash"`
	Created         time.Time `json:"created"`
	LastSeen        time.Time `json:"last_seen"`
}

type storeFile struct {
	Devices []Device    `json:"devices,omitempty"`
	Tokens  []string    `json:"tokens"` // sha256 hex of device tokens (raw tokens are never stored)
	Codes   []codeEntry `json:"codes"`  // sha256 hex of pending pairing codes
}

// PairStore keeps hashed device tokens and pending pairing codes in a JSON
// file. It re-reads the file on each call, so `relay pair` and `relay revoke`
// (separate processes) take effect in a running server at once.
type PairStore struct {
	path string
	now  func() time.Time

	mu    sync.Mutex
	wrong []time.Time // times of recent wrong attempts
}

// NewPairStore returns a store that uses the JSON file at path.
func NewPairStore(path string) *PairStore {
	return &PairStore{path: path, now: time.Now}
}

func hashHex(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func (p *PairStore) load() (storeFile, error) {
	var f storeFile
	b, err := os.ReadFile(p.path)
	if errors.Is(err, os.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return f, err
	}
	if len(b) == 0 {
		return f, nil
	}
	err = json.Unmarshal(b, &f)
	return f, err
}

func (p *PairStore) save(f storeFile) error {
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	tmp := p.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p.path)
}

// NewCode creates a single-use 6-digit code that is valid for CodeTTL.
func (p *PairStore) NewCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", err
	}
	code := fmt.Sprintf("%06d", n.Int64())

	p.mu.Lock()
	defer p.mu.Unlock()
	f, err := p.load()
	if err != nil {
		return "", err
	}
	now := p.now()
	f.Codes = pruneCodes(f.Codes, now)
	f.Codes = append(f.Codes, codeEntry{Hash: hashHex(code), Expires: now.Add(CodeTTL)})
	return code, p.save(f)
}

func pruneCodes(in []codeEntry, now time.Time) []codeEntry {
	out := in[:0:0]
	for _, c := range in {
		if now.Before(c.Expires) {
			out = append(out, c)
		}
	}
	return out
}

// Redeem exchanges a valid code for a new device token. The code is consumed.
// Only the hash of the token is stored.
func (p *PairStore) Redeem(code string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()

	// Drop wrong-attempt records older than a minute, then check the limit.
	recent := p.wrong[:0]
	for _, t := range p.wrong {
		if now.Sub(t) < time.Minute {
			recent = append(recent, t)
		}
	}
	p.wrong = recent
	if len(p.wrong) >= MaxWrongPerMinute {
		return "", ErrRateLimited
	}

	f, err := p.load()
	if err != nil {
		return "", err
	}
	f.Codes = pruneCodes(f.Codes, now)

	want := hashHex(code)
	idx := -1
	for i, c := range f.Codes {
		if subtle.ConstantTimeCompare([]byte(c.Hash), []byte(want)) == 1 {
			idx = i
		}
	}
	if idx < 0 {
		p.wrong = append(p.wrong, now)
		_ = p.save(f) // persist the pruning; ignore error, the code is wrong anyway
		return "", ErrInvalidCode
	}
	f.Codes = append(f.Codes[:idx], f.Codes[idx+1:]...)

	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	token := hex.EncodeToString(raw)
	f.Tokens = append(f.Tokens, hashHex(token))
	if err := p.save(f); err != nil {
		return "", err
	}
	return token, nil
}

// Verify reports whether token is a known device token. It compares hashes in
// constant time and checks every stored hash.
func (p *PairStore) Verify(token string) bool {
	if token == "" {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	f, err := p.load()
	if err != nil {
		return false
	}
	want := []byte(hashHex(token))
	ok := 0
	for _, h := range f.Tokens {
		ok |= subtle.ConstantTimeCompare([]byte(h), want)
	}
	return ok == 1
}

// lookupDevice finds the device whose chosen token hash matches token. It
// compares every stored hash in constant time. It returns the key "user/device".
func (p *PairStore) lookupDevice(token string, pick func(Device) string) (string, bool) {
	if token == "" {
		return "", false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	f, err := p.load()
	if err != nil {
		return "", false
	}
	want := []byte(hashHex(token))
	key, found := "", false
	for _, d := range f.Devices {
		if subtle.ConstantTimeCompare([]byte(pick(d)), want) == 1 {
			key, found = d.User+"/"+d.Device, true
		}
	}
	return key, found
}

// LookupDeviceToken maps a Connector device token to its device key.
func (p *PairStore) LookupDeviceToken(token string) (string, bool) {
	return p.lookupDevice(token, func(d Device) string { return d.DeviceTokenHash })
}

// LookupMiraToken maps a MIRA token to its device key.
func (p *PairStore) LookupMiraToken(token string) (string, bool) {
	return p.lookupDevice(token, func(d Device) string { return d.MiraTokenHash })
}

// Revoke removes all device tokens and pending codes.
func (p *PairStore) Revoke() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.save(storeFile{})
}

// PairHandler serves POST /pair with body {"code":"123456"} and answers
// {"token":"..."}.
func (p *PairStore) PairHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			Code string `json:"code"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&req); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		token, err := p.Redeem(req.Code)
		switch {
		case errors.Is(err, ErrRateLimited):
			http.Error(w, err.Error(), http.StatusTooManyRequests)
		case errors.Is(err, ErrInvalidCode):
			http.Error(w, err.Error(), http.StatusUnauthorized)
		case err != nil:
			http.Error(w, "internal error", http.StatusInternalServerError)
		default:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"token": token})
		}
	})
}
