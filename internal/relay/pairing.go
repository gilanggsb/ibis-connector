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
	"path/filepath"
	"regexp"
	"sort"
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
	ErrBadName     = errors.New("name must match ^[a-z0-9][a-z0-9_-]{0,31}$")
)

var nameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// ValidName reports whether s is a valid user or device name.
func ValidName(s string) bool { return nameRE.MatchString(s) }

// Paired is the result of redeeming a pairing code.
type Paired struct {
	Token     string `json:"token"`                // Connector device token
	MiraToken string `json:"mira_token,omitempty"` // bearer token for MIRA (per-device mode)
	User      string `json:"user,omitempty"`
	Device    string `json:"device,omitempty"`
}

type codeEntry struct {
	Hash    string    `json:"hash"`
	Expires time.Time `json:"expires"`
	// User and Device are set for per-device codes. Both empty = legacy code.
	User   string `json:"user,omitempty"`
	Device string `json:"device,omitempty"`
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
	Online          bool      `json:"online,omitempty"` // set by the running server
}

type storeFile struct {
	Devices []Device    `json:"devices,omitempty"`
	Tokens  []string    `json:"tokens"` // legacy single-user device token hashes (raw tokens are never stored)
	Codes   []codeEntry `json:"codes"`  // sha256 hex of pending pairing codes
}

// PairStore keeps hashed device tokens and pending pairing codes in a JSON
// file. It re-reads the file on each call, so `relay pair` and `relay revoke`
// (separate processes) take effect in a running server at once.
type PairStore struct {
	path string
	now  func() time.Time

	// OnPaired, if set, is called after a per-device code is redeemed, with the
	// device key "user/device". The server uses it to drop the old Connector.
	OnPaired func(key string)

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
	tf, err := os.CreateTemp(filepath.Dir(p.path), filepath.Base(p.path)+".*.tmp")
	if err != nil {
		return err
	}
	tmp := tf.Name()
	_, werr := tf.Write(b)
	cerr := tf.Close()
	if werr != nil || cerr != nil {
		_ = os.Remove(tmp)
		return errors.Join(werr, cerr)
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, p.path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// update runs a read-modify-write cycle under the in-process mutex and the
// cross-process file lock. save is atomic (rename), so plain reads need no
// lock. The CLI and the server share the file, so every write goes through here.
func (p *PairStore) update(fn func(f *storeFile) error) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.updateLocked(fn)
}

func (p *PairStore) updateLocked(fn func(f *storeFile) error) error {
	unlock, err := lockFile(p.path)
	if err != nil {
		return err
	}
	defer unlock()
	f, err := p.load()
	if err != nil {
		return err
	}
	if err := fn(&f); err != nil {
		return err
	}
	return p.save(f)
}

// NewCode creates a single-use 6-digit legacy code (no user, single-token mode).
func (p *PairStore) NewCode() (string, error) { return p.newCode("", "") }

// NewCodeFor creates a single-use 6-digit code that pairs one device of a user.
func (p *PairStore) NewCodeFor(user, device string) (string, error) {
	if !ValidName(user) || !ValidName(device) {
		return "", ErrBadName
	}
	return p.newCode(user, device)
}

func (p *PairStore) newCode(user, device string) (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", err
	}
	code := fmt.Sprintf("%06d", n.Int64())
	now := p.now()
	err = p.update(func(f *storeFile) error {
		f.Codes = pruneCodes(f.Codes, now)
		f.Codes = append(f.Codes, codeEntry{Hash: hashHex(code), Expires: now.Add(CodeTTL), User: user, Device: device})
		return nil
	})
	if err != nil {
		return "", err
	}
	return code, nil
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

func randToken() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

// Redeem exchanges a valid code for a new device token. The code is consumed.
func (p *PairStore) Redeem(code string) (string, error) {
	r, err := p.RedeemPair(code)
	return r.Token, err
}

// RedeemPair exchanges a valid code. A per-device code returns a device token
// and a MIRA token (the device is replaced if it was paired before). A legacy
// code returns only a device token. Only hashes are stored.
func (p *PairStore) RedeemPair(code string) (Paired, error) {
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
		return Paired{}, ErrRateLimited
	}

	want := hashHex(code)
	var res Paired
	err := p.updateLocked(func(f *storeFile) error {
		f.Codes = pruneCodes(f.Codes, now)
		idx := -1
		for i, c := range f.Codes {
			if subtle.ConstantTimeCompare([]byte(c.Hash), []byte(want)) == 1 {
				idx = i
			}
		}
		if idx < 0 {
			p.wrong = append(p.wrong, now)
			// Persist the pruning; the error return below skips the save,
			// so do it here.
			_ = p.save(*f)
			return ErrInvalidCode
		}
		ce := f.Codes[idx]
		f.Codes = append(f.Codes[:idx], f.Codes[idx+1:]...)

		token, err := randToken()
		if err != nil {
			return err
		}
		res = Paired{Token: token, User: ce.User, Device: ce.Device}
		if ce.User == "" {
			f.Tokens = append(f.Tokens, hashHex(token))
			return nil
		}
		mira, err := randToken()
		if err != nil {
			return err
		}
		res.MiraToken = mira
		id, err := randToken()
		if err != nil {
			return err
		}
		d := Device{
			ID: id[:12], User: ce.User, Device: ce.Device,
			DeviceTokenHash: hashHex(token), MiraTokenHash: hashHex(mira), Created: now,
		}
		for i := range f.Devices {
			if f.Devices[i].User == ce.User && f.Devices[i].Device == ce.Device {
				d.ID = f.Devices[i].ID
				f.Devices[i] = d
				return nil
			}
		}
		f.Devices = append(f.Devices, d)
		return nil
	})
	if err != nil {
		return Paired{}, err
	}
	if res.User != "" && p.OnPaired != nil {
		p.OnPaired(res.User + "/" + res.Device)
	}
	return res, nil
}

// Verify reports whether token is a known legacy device token. It compares
// hashes in constant time and checks every stored hash.
func (p *PairStore) Verify(token string) bool {
	if token == "" {
		return false
	}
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

// Devices returns all paired devices sorted by user, then device.
func (p *PairStore) Devices() ([]Device, error) {
	f, err := p.load()
	if err != nil {
		return nil, err
	}
	out := append([]Device(nil), f.Devices...)
	sort.Slice(out, func(i, j int) bool {
		if out[i].User != out[j].User {
			return out[i].User < out[j].User
		}
		return out[i].Device < out[j].Device
	})
	return out, nil
}

// KnownDevices returns the set of device keys ("user/device") in the store.
func (p *PairStore) KnownDevices() (map[string]bool, error) {
	f, err := p.load()
	if err != nil {
		return nil, err
	}
	m := make(map[string]bool, len(f.Devices))
	for _, d := range f.Devices {
		m[d.User+"/"+d.Device] = true
	}
	return m, nil
}

// SetPresence records that a device Connector attached or detached. It sets
// LastSeen to now in both cases. An unknown (revoked) device is ignored.
func (p *PairStore) SetPresence(key string, online bool) error {
	now := p.now()
	return p.update(func(f *storeFile) error {
		for i := range f.Devices {
			if f.Devices[i].User+"/"+f.Devices[i].Device == key {
				f.Devices[i].Online = online
				f.Devices[i].LastSeen = now
			}
		}
		return nil
	})
}

// ResetPresence clears all online flags. The server calls it on start, because
// a crash can leave stale flags.
func (p *PairStore) ResetPresence() error {
	return p.update(func(f *storeFile) error {
		for i := range f.Devices {
			f.Devices[i].Online = false
		}
		return nil
	})
}

// Revoke removes the legacy device tokens and pending legacy codes. Per-device
// entries are not touched (see RevokeDevices).
func (p *PairStore) Revoke() error {
	return p.update(func(f *storeFile) error {
		f.Tokens = nil
		keep := f.Codes[:0:0]
		for _, c := range f.Codes {
			if c.User != "" {
				keep = append(keep, c)
			}
		}
		f.Codes = keep
		return nil
	})
}

// RevokeDevices removes the devices of user (all of them when device is empty)
// and their pending codes. It returns the number of devices removed.
func (p *PairStore) RevokeDevices(user, device string) (int, error) {
	if !ValidName(user) || (device != "" && !ValidName(device)) {
		return 0, ErrBadName
	}
	n := 0
	err := p.update(func(f *storeFile) error {
		match := func(u, d string) bool { return u == user && (device == "" || d == device) }
		keep := f.Devices[:0:0]
		for _, d := range f.Devices {
			if match(d.User, d.Device) {
				n++
			} else {
				keep = append(keep, d)
			}
		}
		f.Devices = keep
		codes := f.Codes[:0:0]
		for _, c := range f.Codes {
			if !(c.User != "" && match(c.User, c.Device)) {
				codes = append(codes, c)
			}
		}
		f.Codes = codes
		return nil
	})
	return n, err
}

// PairHandler serves POST /pair with body {"code":"123456"}. It answers
// {"token":"...","mira_token":"...","user":"...","device":"..."}; the last
// three are absent for a legacy code.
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
		res, err := p.RedeemPair(req.Code)
		switch {
		case errors.Is(err, ErrRateLimited):
			http.Error(w, err.Error(), http.StatusTooManyRequests)
		case errors.Is(err, ErrInvalidCode):
			http.Error(w, err.Error(), http.StatusUnauthorized)
		case err != nil:
			http.Error(w, "internal error", http.StatusInternalServerError)
		default:
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			_ = json.NewEncoder(w).Encode(res)
		}
	})
}
