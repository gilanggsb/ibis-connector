package relay

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"
)

// AccessVerifier checks Cloudflare Access JWTs (Cf-Access-Jwt-Assertion).
// Only RS256 is accepted. Keys come from https://<team>/cdn-cgi/access/certs
// and are cached; an unknown kid triggers a rate-limited refresh.
type AccessVerifier struct {
	Team string // team domain, e.g. "myteam.cloudflareaccess.com"
	Aud  string // application AUD tag

	// CertsURL overrides the certs endpoint (tests). Client overrides the HTTP client.
	CertsURL string
	Client   *http.Client

	now     func() time.Time
	leeway  time.Duration
	ttl     time.Duration // max age of the key cache
	minGap  time.Duration // min time between refreshes for an unknown kid
	failGap time.Duration // no new fetch for this long after a failed fetch

	mu        sync.Mutex
	keys      map[string]*rsa.PublicKey
	fetched   time.Time
	nextFetch time.Time
	inflight  chan struct{}
}

// NewAccessVerifier returns a verifier for a team domain (host name only, or
// with an https:// prefix) and an AUD tag.
func NewAccessVerifier(team, aud string) *AccessVerifier {
	team = strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(team, "https://"), "http://"), "/")
	return &AccessVerifier{
		Team: team, Aud: aud,
		CertsURL: "https://" + team + "/cdn-cgi/access/certs",
		Client:   &http.Client{Timeout: 5 * time.Second},
		now:      time.Now, leeway: 30 * time.Second,
		ttl: time.Hour, minGap: time.Minute, failGap: 30 * time.Second,
	}
}

// SetKeys injects keys by kid (tests). They count as freshly fetched.
func (v *AccessVerifier) SetKeys(keys map[string]*rsa.PublicKey) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.keys = keys
	v.fetched = v.now()
}

type jwk struct {
	Kid string `json:"kid"`
	Kty string `json:"kty"`
	N   string `json:"n"`
	E   string `json:"e"`
}

// fetch downloads the keys. It must be called without v.mu held.
func (v *AccessVerifier) fetch() (map[string]*rsa.PublicKey, error) {
	resp, err := v.Client.Get(v.CertsURL)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("certs endpoint status %d", resp.StatusCode)
	}
	var doc struct {
		Keys []jwk `json:"keys"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&doc); err != nil {
		return nil, err
	}
	keys := make(map[string]*rsa.PublicKey)
	for _, k := range doc.Keys {
		if k.Kty != "RSA" || k.Kid == "" {
			continue
		}
		nb, err1 := base64.RawURLEncoding.DecodeString(k.N)
		eb, err2 := base64.RawURLEncoding.DecodeString(k.E)
		if err1 != nil || err2 != nil || len(nb) == 0 || len(eb) == 0 || len(eb) > 4 {
			continue
		}
		e := 0
		for _, b := range eb {
			e = e<<8 | int(b)
		}
		keys[k.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(nb), E: e}
	}
	if len(keys) == 0 {
		return nil, errors.New("no usable keys in certs response")
	}
	return keys, nil
}

// key returns the key for kid. The lock is not held during the network fetch.
// One fetch runs at a time; other callers wait for it. After a failed fetch no
// new fetch starts for failGap. An unknown kid refreshes at most once per minGap.
func (v *AccessVerifier) key(kid string) (*rsa.PublicKey, error) {
	v.mu.Lock()
	for tries := 0; ; tries++ {
		now := v.now()
		stale := v.keys == nil || now.Sub(v.fetched) > v.ttl
		if k, ok := v.keys[kid]; ok && !stale {
			v.mu.Unlock()
			return k, nil
		}
		want := stale || now.Sub(v.fetched) >= v.minGap
		if v.inflight != nil && want {
			ch := v.inflight
			v.mu.Unlock()
			<-ch
			v.mu.Lock()
			if tries >= 1 {
				break
			}
			continue
		}
		if !want || now.Before(v.nextFetch) {
			break
		}
		ch := make(chan struct{})
		v.inflight = ch
		v.mu.Unlock()
		keys, err := v.fetch()
		v.mu.Lock()
		v.inflight = nil
		if err != nil {
			v.nextFetch = v.now().Add(v.failGap)
		} else {
			v.keys, v.fetched = keys, v.now()
		}
		close(ch)
		break
	}
	defer v.mu.Unlock()
	if k, ok := v.keys[kid]; ok {
		return k, nil
	}
	return nil, errors.New("unknown signing key")
}

// audList decodes the aud claim, a string or an array of strings.
type audList []string

func (a *audList) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil {
		*a = audList{s}
		return nil
	}
	var l []string
	if err := json.Unmarshal(b, &l); err != nil {
		return err
	}
	*a = l
	return nil
}

// Verify checks the token and returns the email claim (may be empty).
func (v *AccessVerifier) Verify(token string) (string, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return "", errors.New("malformed token")
	}
	var hdr struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	hb, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil || json.Unmarshal(hb, &hdr) != nil {
		return "", errors.New("bad header")
	}
	if hdr.Alg != "RS256" || hdr.Kid == "" {
		return "", errors.New("unsupported alg")
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return "", errors.New("bad signature encoding")
	}
	pub, err := v.key(hdr.Kid)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, sum[:], sig); err != nil {
		return "", errors.New("bad signature")
	}
	pb, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", errors.New("bad payload")
	}
	var c struct {
		Aud   audList  `json:"aud"`
		Iss   string   `json:"iss"`
		Exp   *float64 `json:"exp"`
		Nbf   *float64 `json:"nbf"`
		Email string   `json:"email"`
	}
	if err := json.Unmarshal(pb, &c); err != nil {
		return "", errors.New("bad claims")
	}
	if v.Aud == "" {
		return "", errors.New("no audience configured")
	}
	okAud := false
	for _, a := range c.Aud {
		if a == v.Aud {
			okAud = true
		}
	}
	if !okAud {
		return "", errors.New("wrong audience")
	}
	if c.Iss != "https://"+v.Team {
		return "", errors.New("wrong issuer")
	}
	now := v.now()
	if c.Exp == nil || now.After(time.Unix(int64(*c.Exp), 0).Add(v.leeway)) {
		return "", errors.New("token expired")
	}
	if c.Nbf != nil && now.Add(v.leeway).Before(time.Unix(int64(*c.Nbf), 0)) {
		return "", errors.New("token not yet valid")
	}
	return strings.ToLower(c.Email), nil
}
