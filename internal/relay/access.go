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

	now    func() time.Time
	leeway time.Duration
	ttl    time.Duration // max age of the key cache
	minGap time.Duration // min time between refreshes

	mu      sync.Mutex
	keys    map[string]*rsa.PublicKey
	fetched time.Time
}

// NewAccessVerifier returns a verifier for a team domain (host name only, or
// with an https:// prefix) and an AUD tag.
func NewAccessVerifier(team, aud string) *AccessVerifier {
	team = strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(team, "https://"), "http://"), "/")
	return &AccessVerifier{
		Team: team, Aud: aud,
		CertsURL: "https://" + team + "/cdn-cgi/access/certs",
		Client:   &http.Client{Timeout: 10 * time.Second},
		now:      time.Now, leeway: 30 * time.Second,
		ttl: time.Hour, minGap: 30 * time.Second,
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

func (v *AccessVerifier) refresh() error {
	resp, err := v.Client.Get(v.CertsURL)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("certs endpoint status %d", resp.StatusCode)
	}
	var doc struct {
		Keys []jwk `json:"keys"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&doc); err != nil {
		return err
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
		return errors.New("no usable keys in certs response")
	}
	v.keys, v.fetched = keys, v.now()
	return nil
}

func (v *AccessVerifier) key(kid string) (*rsa.PublicKey, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	age := v.now().Sub(v.fetched)
	if v.keys == nil || age > v.ttl {
		if err := v.refresh(); err != nil && v.keys == nil {
			return nil, err
		}
	}
	if k, ok := v.keys[kid]; ok {
		return k, nil
	}
	// Unknown kid: keys may have rotated. Refresh at most once per minGap.
	if v.now().Sub(v.fetched) >= v.minGap {
		_ = v.refresh()
		if k, ok := v.keys[kid]; ok {
			return k, nil
		}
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
